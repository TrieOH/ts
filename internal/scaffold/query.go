package scaffold

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/TrieOH/ts/internal/layout"
)

// The kinds of query, sqlc's annotations.
const (
	QueryOne  = "one"
	QueryMany = "many"
	QueryExec = "exec"
)

// Query is a query ts add query writes the skeleton of.
type Query struct {
	Feature string
	Name    string // GetTodo, ListTodos, CreateTodo…
	Kind    string // one, many or exec; empty: from the name
	Table   string // target table; empty: inferred from Name against migrations, else Feature
}

var queryName = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)

// CheckQueryName says what's wrong with a query name, or nil.
func CheckQueryName(name string) error {
	if !queryName.MatchString(name) {
		return fmt.Errorf("query name %q: a Go name, like GetTodo or ListTodos", name)
	}
	return nil
}

// QueryVerb is what a query's name starts with: get, list, create, update,
// delete, or "" for any other.
func QueryVerb(name string) string {
	for _, v := range []string{"Get", "List", "Create", "Update", "Delete"} {
		if strings.HasPrefix(name, v) && len(name) > len(v) {
			return strings.ToLower(v)
		}
	}
	return ""
}

// DefaultQueryKind is the kind a query's name suggests.
func DefaultQueryKind(name string) string {
	switch QueryVerb(name) {
	case "list":
		return QueryMany
	case "delete", "":
		return QueryExec
	}
	return QueryOne
}

// FeatureTable reports whether the feature's migrations create its table,
// the one a query skeleton reads (sqlc refuses a query on a table it
// doesn't know).
func FeatureTable(root, feature string) bool {
	return HasTable(root, feature)
}

var createTableRe = regexp.MustCompile(`(?i)\bCREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?"?([a-z_][a-z0-9_]*)"?\s*\(`)

var renameTableRe = regexp.MustCompile(`(?i)\bALTER\s+TABLE\s+(?:IF\s+EXISTS\s+)?(?:ONLY\s+)?"?([a-z_][a-z0-9_]*)"?\s+RENAME\s+TO\s+"?([a-z_][a-z0-9_]*)"?`)

// MigrationTables returns all table names created in db/migrations/*.sql,
// under the name later migrations gave them.
func MigrationTables(root string) []string {
	files, _ := filepath.Glob(filepath.Join(root, layout.MigrationsDir, "*.sql"))
	seen := map[string]bool{}
	var out []string
	for _, f := range files {
		src, err := os.ReadFile(f) //nolint:gosec // the backend's own migrations
		if err != nil {
			continue
		}
		up, _, _ := strings.Cut(string(src), "-- +goose Down")
		for _, m := range createTableRe.FindAllStringSubmatch(up, -1) {
			t := strings.ToLower(m[1])
			if !seen[t] {
				seen[t] = true
				out = append(out, t)
			}
		}
		for _, m := range renameTableRe.FindAllStringSubmatch(up, -1) {
			i := slices.Index(out, strings.ToLower(m[1]))
			if i >= 0 {
				out[i] = strings.ToLower(m[2])
				seen[out[i]] = true
			}
		}
	}
	return out
}

// HasTable reports whether db/migrations/*.sql creates table.
func HasTable(root, table string) bool {
	return slices.Contains(MigrationTables(root), strings.ToLower(table))
}

// ResolveQueryTable picks the SQL table for q: q.Table if set, otherwise a
// migration table matching the noun in q.Name (e.g. ListEnvironments ->
// environments), falling back to q.Feature.
func ResolveQueryTable(root string, q Query) string {
	if q.Table != "" {
		return q.Table
	}
	tables := MigrationTables(root)
	if len(tables) == 0 {
		return q.Feature
	}
	noun := q.Name
	if v := QueryVerb(q.Name); v != "" {
		noun = q.Name[len(v):]
	}
	snake := toSnake(noun)
	candidates := []string{snake, snake + "s", snake + "es"}
	if strings.HasSuffix(snake, "y") && len(snake) > 1 {
		candidates = append(candidates, snake[:len(snake)-1]+"ies")
	}
	for _, c := range candidates {
		if slices.Contains(tables, c) {
			return c
		}
	}
	return q.Feature
}

func toSnake(s string) string {
	var b strings.Builder
	for i, r := range s {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				b.WriteByte('_')
			}
			b.WriteRune(r + ('a' - 'A'))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// HasQuery reports whether db/queries/<feature>.sql already declares name.
func HasQuery(root, feature, name string) bool {
	if root == "" || feature == "" || name == "" {
		return false
	}
	src, err := os.ReadFile(filepath.Join(root, layout.QueriesDir, feature+".sql")) //nolint:gosec // the backend's own queries
	if err != nil {
		return false
	}
	return regexp.MustCompile(`(?m)^-- name:\s+` + regexp.QuoteMeta(name) + `\b`).Match(src)
}

// AddQuery writes q's skeleton at the end of db/queries/<feature>.sql, at
// column 1 and with @name params. ts gen makes it a method of internal/sqlc's
// DB, which the operations call. It returns the file it changed.
func AddQuery(root string, q Query) (string, error) {
	err := CheckQueryName(q.Name)
	if err != nil {
		return "", err
	}
	db, err := layout.HasDB(root)
	if err != nil {
		return "", err
	}
	if !db {
		return "", errors.New("the db part is off: this backend has no " + layout.DBDir + "/ (ts add db)")
	}
	if q.Kind == "" {
		q.Kind = DefaultQueryKind(q.Name)
	}
	if !slices.Contains([]string{QueryOne, QueryMany, QueryExec}, q.Kind) {
		return "", fmt.Errorf("query kind %q: one, many or exec", q.Kind)
	}
	path := filepath.Join(root, layout.QueriesDir, q.Feature+".sql")
	src, err := os.ReadFile(path) //nolint:gosec // the backend's own queries
	if errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("%s doesn't exist: is %s a feature with the db part?", relTo(root, path), q.Feature)
	}
	if err != nil {
		return "", err
	}
	if HasQuery(root, q.Feature, q.Name) {
		return "", fmt.Errorf("%w: %s already declares %s", ErrExists, relTo(root, path), q.Name)
	}
	src = append(bytes.TrimRight(src, "\n"), []byte("\n\n"+querySkeleton(q, ResolveQueryTable(root, q)))...)
	return relTo(root, path), os.WriteFile(path, src, 0o644) //nolint:gosec // source, readable like the rest of the tree
}

// querySkeleton is q's annotated query: SQL that sqlc accepts as is, with
// a TODO where the columns go.
func querySkeleton(q Query, table string) string {
	head := "-- name: " + q.Name + " :" + q.Kind + "\n"
	switch QueryVerb(q.Name) {
	case "get":
		return head + "SELECT * FROM " + table + " WHERE id = @id;\n"
	case "list":
		return head + "SELECT * FROM " + table + " ORDER BY id;\n"
	case "create":
		return "-- TODO: name the columns and their @params: INSERT INTO " + table + " (title) VALUES (@title)\n" + head + "INSERT INTO " + table + " DEFAULT VALUES\nRETURNING *;\n"
	case "update":
		return "-- TODO: set the columns from their @params: SET title = @title\n" + head + "UPDATE " + table + " SET id = id\nWHERE id = @id\nRETURNING *;\n"
	case "delete":
		return head + "DELETE FROM " + table + " WHERE id = @id;\n"
	}
	if q.Kind == QueryMany {
		return head + "SELECT * FROM " + table + ";\n"
	}
	if q.Kind == QueryOne {
		return head + "SELECT * FROM " + table + " LIMIT 1;\n"
	}
	return "-- TODO: the statement\n" + head + "SELECT 1;\n"
}

// relTo is path relative to root, or path when it isn't below it.
func relTo(root, path string) string {
	r, err := filepath.Rel(root, path)
	if err == nil && !strings.HasPrefix(r, "..") {
		return r
	}
	return path
}

// usesPackage reports whether file refers to name.X anywhere.
func usesPackage(file *ast.File, name string) bool {
	used := false
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if ok {
			id, ok := sel.X.(*ast.Ident)
			if ok && id.Name == name {
				used = true
			}
		}
		return !used
	})
	return used
}
