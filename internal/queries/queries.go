// Package queries reads the annotations ts gives sqlc's queries: what each
// one's errors are called, and the model its rows become. ts sqlc-plugin
// writes the DB from them, and problemgen check follows their errors.
//
// A query's annotations go right under its -- name line. Above a file's first
// query, they are the default for every query of the file that can use them.
//
//	-- @not_found ErrTodoNotFound          no row (:one), or none affected (:execrows)
//	-- @optional                           no row is nil, not an error (:one)
//	-- @conflict todos_title_key=ErrTaken  a constraint's error, when it isn't
//	                                       the one the problem declares
//	-- @returns models.TodoWithOwner       the model its rows become
//	-- @item todo_id                       the param that names a failed item
//	                                       (:batchexec); without it, its index
//	-- @queue                              also write QueueX, which adds the
//	                                       query to a pgx.Batch
//	-- @cache 60s Todo(id)                 keep the result in memory that long,
//	                                       under that name; without a name,
//	                                       until it expires (:one, :many)
//	-- @purge Todo(id)                     drop what is kept under that name
//
// Without @returns, a query that gives a table's whole row gives the model of
// the same name (todos: models.Todo) when there is one, and any other query
// gives the row sqlc made. @returns row asks for sqlc's row.
package queries

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/kit/cache"
)

// Query is one query and its annotations.
type Query struct {
	Name string
	Kind string // one, many, exec, execrows...
	File string // relative to the Backend's root
	Line int    // of its -- name

	NotFound  string            // the error of no row, or ""
	Optional  bool              // no row is nil
	Always    bool              // finds a row whatever the tables hold
	Conflicts map[string]string // constraint -> error
	Returns   string            // the model, like models.Todo, Row, or ""
	Item      string            // the param that names a batch's item, or ""
	Queue     bool              // can join a pgx.Batch
	Cache     time.Duration     // how long its result is kept, 0 for not at all
	About     string            // the name it's kept under, like Todo(id), or ""
	Purges    []string          // the names it drops
}

// Row is @returns' value for sqlc's own row.
const Row = "row"

// Where is the query's place, for an error.
func (q *Query) Where() string { return fmt.Sprintf("%s:%d (%s)", q.File, q.Line, q.Name) }

// CacheNames are the names the query's result is kept under and drops.
func (q *Query) CacheNames() []string {
	if q.About == "" {
		return q.Purges
	}
	return append([]string{q.About}, q.Purges...)
}

var (
	nameLine   = regexp.MustCompile(`^-- name:\s*(\w+)\s+:(\w+)`)
	annotation = regexp.MustCompile(`^\s*--\s*@(\w+)\s*(.*?)\s*$`)
	errName    = regexp.MustCompile(`^Err[A-Z]\w*$`)
	modelName  = regexp.MustCompile(`^models\.[A-Z]\w*$`)
	cacheFor   = regexp.MustCompile(`^(\d+[smh])(?:\s+(\S.*))?$`)
	conflict   = regexp.MustCompile(`^(\w+)\s*=\s*(\w+)$`)
	existsLine = regexp.MustCompile(`(?i)^SELECT\s+EXISTS\b`)
)

// Read reads every query of the Backend at root, in file order.
func Read(root string) ([]Query, error) {
	files, err := filepath.Glob(filepath.Join(root, layout.QueriesDir, "*.sql"))
	if err != nil {
		return nil, err
	}
	slices.Sort(files)
	var out []Query
	var problems []error
	for _, f := range files {
		src, err := os.ReadFile(f) //nolint:gosec // the backend's own queries
		if err != nil {
			return nil, err
		}
		qs, err := parse(filepath.ToSlash(filepath.Join(layout.QueriesDir, filepath.Base(f))), string(src))
		problems = append(problems, err)
		out = append(out, qs...)
	}
	return out, errors.Join(problems...)
}

// parse reads one file. Every mistake is reported, each at its line.
func parse(file, src string) ([]Query, error) {
	var out []Query
	defaults := Query{Conflicts: map[string]string{}}
	var problems []error
	// ended is whether the current query's SQL has begun: an annotation below
	// it would read as the next query's, which is a mistake either way.
	ended := false
	n := 0
	for line := range strings.Lines(src) {
		n++
		fail := func(format string, args ...any) {
			problems = append(problems, fmt.Errorf("%s:%d: "+format, append([]any{file, n}, args...)...))
		}
		if m := nameLine.FindStringSubmatch(line); m != nil {
			out = append(out, Query{Name: m[1], Kind: m[2], File: file, Line: n, Conflicts: map[string]string{}})
			ended = false
			continue
		}
		m := annotation.FindStringSubmatch(line)
		if m == nil {
			text := strings.TrimSpace(line)
			if ended || text == "" || strings.HasPrefix(text, "--") {
				continue
			}
			ended = true
			if len(out) > 0 && existsLine.MatchString(text) {
				q := &out[len(out)-1]
				q.Always = true
				if q.NotFound != "" || q.Optional {
					fail("%s gives true or false, never no row: it takes no @not_found or @optional", q.Name)
				}
			}
			continue
		}
		into := &defaults
		if len(out) > 0 {
			into = &out[len(out)-1]
			if ended {
				fail("@%s goes right under its query's -- name line", m[1])
				continue
			}
		}
		read, ok := annotations[m[1]]
		if !ok {
			fail("unknown annotation @%s (ts help queries)", m[1])
			continue
		}
		err := read(into, m[2], len(out) == 0)
		if err != nil {
			fail("%w", err)
		}
	}
	for i := range out {
		out[i].inherit(defaults)
	}
	return out, errors.Join(problems...)
}

// annotations read one annotation each into q. file is whether it's a file's
// default rather than a query's own.
var annotations = map[string]func(q *Query, value string, file bool) error{
	"not_found": func(q *Query, value string, file bool) error {
		if !errName.MatchString(value) {
			return fmt.Errorf("@not_found takes a named error, like ErrTodoNotFound, not %q", value)
		}
		if q.Optional {
			return errOptionalNotFound
		}
		if !file && q.Kind != "one" && q.Kind != "execrows" {
			return fmt.Errorf("@not_found needs a :one or :execrows query, and this one is :%s", q.Kind)
		}
		q.NotFound = value
		return nil
	},
	"optional": func(q *Query, _ string, file bool) error {
		if file || q.Kind != "one" {
			return errors.New("@optional is for one :one query")
		}
		if q.NotFound != "" {
			return errOptionalNotFound
		}
		q.Optional = true
		return nil
	},
	"conflict": func(q *Query, value string, _ bool) error {
		m := conflict.FindStringSubmatch(value)
		if m == nil || !errName.MatchString(m[2]) {
			return fmt.Errorf("@conflict takes constraint=ErrName, not %q", value)
		}
		q.Conflicts[m[1]] = m[2]
		return nil
	},
	"returns": func(q *Query, value string, file bool) error {
		if file || q.Kind != "one" && q.Kind != "many" {
			return errors.New("@returns is for one :one or :many query")
		}
		if value != Row && !modelName.MatchString(value) {
			return fmt.Errorf("@returns takes a model, like models.Todo, or row, not %q", value)
		}
		q.Returns = value
		return nil
	},
	"queue": func(q *Query, _ string, file bool) error {
		if file || !slices.Contains([]string{"one", "many", "exec", "execrows"}, q.Kind) {
			return errors.New("@queue is for one :one, :many, :exec or :execrows query")
		}
		q.Queue = true
		return nil
	},
	"cache": func(q *Query, value string, file bool) error {
		if file || q.Kind != "one" && q.Kind != "many" {
			return errors.New("@cache is for one :one or :many query")
		}
		m := cacheFor.FindStringSubmatch(value)
		if m == nil {
			return fmt.Errorf("@cache takes how long and a name, like 60s Todo(id), not %q", value)
		}
		keep, err := time.ParseDuration(m[1])
		if err != nil || keep <= 0 || keep > cache.Longest {
			return fmt.Errorf("@cache %s: between 1s and %s", m[1], cache.Longest)
		}
		q.Cache, q.About = keep, m[2]
		return nil
	},
	"purge": func(q *Query, value string, file bool) error {
		if file || value == "" {
			return errors.New("@purge takes a name, like Todo(id), under one query")
		}
		q.Purges = append(q.Purges, value)
		return nil
	},
	"item": func(q *Query, value string, file bool) error {
		if file || q.Kind != "batchexec" || value == "" {
			return errors.New("@item names a param of one :batchexec query")
		}
		q.Item = value
		return nil
	},
}

var errOptionalNotFound = errors.New("@not_found and @optional don't go together")

// inherit takes the file's defaults q doesn't set itself. Whether no
// affected row is a miss is each :execrows query's own to say.
func (q *Query) inherit(file Query) {
	if q.Kind == "one" && q.NotFound == "" && !q.Optional && !q.Always {
		q.NotFound = file.NotFound
	}
	for constraint, named := range file.Conflicts {
		if _, ok := q.Conflicts[constraint]; !ok {
			q.Conflicts[constraint] = named
		}
	}
}
