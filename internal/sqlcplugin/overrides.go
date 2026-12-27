package sqlcplugin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/TrieOH/ts/internal/edits"
	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/scaffold"
)

// UnboundError is a column that sqlc reads as a plain string while the model
// has a type of its own for it. FixOverrides binds the two in sqlc.yaml.
type UnboundError struct {
	Column  string // table.column
	Model   string // models.Todo.Status
	Type    string // models.TodoStatus
	Pointer bool   // the column is nullable
}

func (e *UnboundError) Error() string {
	return fmt.Sprintf("%s is a %s, and %s a string: bind the column in %s (ts gen --fix does):\n    - %s",
		e.Model, e.Type, e.Column, layout.SQLCFile, e.override("<module>"))
}

func (e *UnboundError) override(module string) string {
	pointer := ""
	if e.Pointer {
		pointer = ", pointer: true"
	}
	return fmt.Sprintf(`{ column: %q, go_type: { import: "%s/models", type: %q%s } }`, e.Column, module, strings.TrimPrefix(e.Type, "models."), pointer)
}

// tableOf is the table whose row sqlc calls row: the singular of its name.
func tableOf(row string, tables []string) string {
	for _, t := range tables {
		for _, name := range []string{scaffold.Singular(t), t} {
			if same(strings.ReplaceAll(name, "_", ""), row) {
				return t
			}
		}
	}
	return ""
}

var overrideLine = regexp.MustCompile(`(?m)^( *)- \{ (?:db_type|column):.*$`)

// FixOverrides is the edit that binds, in sqlc.yaml, every column of the
// Backend at root that a model has a type for. It writes nothing.
func FixOverrides(ctx context.Context, root string) ([]edits.File, error) {
	_, err := Generate(ctx, root)
	var missing []string
	module, modErr := layout.Module(root)
	if modErr != nil {
		return nil, modErr
	}
	for _, u := range unbound(err) {
		line := "- " + u.override(module)
		if !slices.Contains(missing, line) {
			missing = append(missing, line)
		}
	}
	if len(missing) == 0 {
		return nil, nil // any other mistake is ts gen's to report
	}
	slices.Sort(missing)
	path := filepath.Join(root, layout.SQLCFile)
	old, err := os.ReadFile(path) //nolint:gosec // the backend's own config
	if err != nil {
		return nil, err
	}
	at := overrideLine.FindAllSubmatchIndex(old, -1)
	if at == nil {
		return nil, fmt.Errorf("%s has no overrides to add these to:\n%s", layout.SQLCFile, strings.Join(missing, "\n"))
	}
	last := at[len(at)-1]
	indent := "\n" + string(old[last[2]:last[3]])
	added := indent + strings.Join(missing, indent)
	return []edits.File{{Path: path, Old: old, New: slices.Concat(old[:last[1]], []byte(added), old[last[1]:])}}, nil
}

// unbound are the UnboundErrors in err's tree.
func unbound(err error) []*UnboundError {
	if u, ok := err.(*UnboundError); ok { //nolint:errorlint // this walks the tree itself
		return []*UnboundError{u}
	}
	var out []*UnboundError
	switch x := err.(type) { //nolint:errorlint // as above
	case interface{ Unwrap() []error }:
		for _, e := range x.Unwrap() {
			out = append(out, unbound(e)...)
		}
	case interface{ Unwrap() error }:
		out = unbound(errors.Unwrap(err))
	}
	return out
}

// baseOverrides are the types every Backend maps the same way, so its rows
// hold plain Go types and a repo has nothing to convert.
var baseOverrides = []string{"uuid", "pg_catalog.int4", "timestamptz", "jsonb"}

// checkConfig refuses a sqlc.yaml that maps one of baseOverrides otherwise.
func checkConfig(root string) error {
	raw, err := os.ReadFile(filepath.Join(root, layout.SQLCFile)) //nolint:gosec // the backend's own config
	if err != nil {
		return err
	}
	var problems []error
	if !bytes.Contains(raw, []byte(`package: "db"`)) || bytes.Contains(raw, []byte(`out: "internal/sqlc"`)) {
		problems = append(problems, fmt.Errorf("%s: the generated DB is package db in %s: set package: \"db\", and both out: to %q", layout.SQLCFile, layout.SQLCDir, layout.SQLCDir))
	}
	for _, t := range baseOverrides {
		for _, nullable := range []string{"false", "true"} {
			if !bytes.Contains(raw, []byte(`db_type: "`+t+`", nullable: `+nullable)) {
				problems = append(problems, fmt.Errorf("%s has no override for %s with nullable: %s (a new backend's has them all)", layout.SQLCFile, t, nullable))
			}
		}
	}
	return errors.Join(problems...)
}
