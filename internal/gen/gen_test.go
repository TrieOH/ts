package gen

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TrieOH/ts/internal/layout"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	err := os.MkdirAll(filepath.Dir(path), 0o750)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(path, []byte(content), 0o600)
	if err != nil {
		t.Fatal(err)
	}
}

func TestQueriesSkipsWithoutDB(t *testing.T) {
	err := queries(t.Context(), t.TempDir())
	if err != nil {
		t.Fatalf("no db/: want nothing to do, got %v", err)
	}
}

func TestQueriesNeedsConfig(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "db", "migrations", "001_init.sql"), "")
	err := queries(t.Context(), root)
	if err == nil || !strings.Contains(err.Error(), layout.SQLCFile) {
		t.Fatalf("db/ without %s: want an error naming it, got %v", layout.SQLCFile, err)
	}
}

func TestQueriesWritesStubWithoutQueries(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, layout.SQLCFile), "version: \"2\"\n")
	write(t, filepath.Join(root, layout.QueriesDir, "widgets.sql"), "-- comment only\n")
	err := queries(t.Context(), root)
	if err != nil {
		t.Fatalf("queries() with zero queries: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(root, layout.SQLCDir, "db.go")) //nolint:gosec // test file
	if err != nil {
		t.Fatalf("expected stub %s/db.go: %v", layout.SQLCDir, err)
	}
	for _, want := range []string{"package sqlc", "type Queries struct", "func New(db DBTX) *Queries", "func (q *Queries) WithTx(tx pgx.Tx) *Queries"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("stub db.go lacks %q:\n%s", want, got)
		}
	}
}

func TestRequireRuntimeKeepsTheBackendsVersion(t *testing.T) {
	root := t.TempDir()
	goMod := "module example.com/b\n\ngo 1.27\n\nrequire " + oapiRuntimeModule + " v1.0.0\n"
	write(t, filepath.Join(root, "go.mod"), goMod)
	err := requireRuntime(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(root, "go.mod")) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != goMod {
		t.Errorf("go.mod changed:\n%s", got)
	}
}

func TestNoticesADirectGoogleUUID(t *testing.T) {
	for _, c := range []struct {
		gomod string
		warn  bool
	}{
		{"module m\n\nrequire github.com/google/uuid v1.6.0\n", true},
		{"module m\n\nrequire github.com/google/uuid v1.6.0 // indirect\n", false},
		{"module m\n", false},
	} {
		root := t.TempDir()
		write(t, filepath.Join(root, "go.mod"), c.gomod)
		var got []string
		Notice = func(s string) { got = append(got, s) }
		err := notices(root)
		Notice = func(string) {}
		if err != nil {
			t.Fatal(err)
		}
		warned := len(got) == 1 && strings.Contains(got[0], "standard library uuid")
		if warned != c.warn {
			t.Errorf("%q: notices %q, want a uuid warning: %v", c.gomod, got, c.warn)
		}
	}
}

func TestHasQueriesRefusesIndentedAnnotations(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, layout.QueriesDir, "a.sql"), "  -- name: GetTodo :one\nSELECT 1;\n")
	write(t, filepath.Join(root, layout.QueriesDir, "b.sql"), "-- name: ListTodos :many\nSELECT 1;\n\n\t-- name: CountTodos :one\nSELECT 1;\n")
	_, err := hasQueries(root)
	if err == nil {
		t.Fatal("indented annotations: want an error")
	}
	for _, want := range []string{"column 1", filepath.Join(layout.QueriesDir, "a.sql") + ":1", filepath.Join(layout.QueriesDir, "b.sql") + ":4"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}

func TestHasQueriesAtColumnOne(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, layout.QueriesDir, "a.sql"), "-- comment\n-- name: GetTodo :one\nSELECT 1;\n")
	found, err := hasQueries(root)
	if err != nil || !found {
		t.Fatalf("hasQueries = %v, %v; want true, nil", found, err)
	}
}

func TestQueriesChecksMigrationsWithoutQueries(t *testing.T) {
	_, err := exec.LookPath("sqlc")
	if err != nil {
		t.Skip("needs sqlc on PATH")
	}
	root := t.TempDir()
	write(t, filepath.Join(root, layout.SQLCFile), "version: \"2\"\n")
	write(t, filepath.Join(root, layout.QueriesDir, "todos.sql"), "-- nothing yet\n")
	write(t, filepath.Join(root, layout.MigrationsDir, "001_create_todos.sql"), "-- +goose Up\nCREATE TABLE todos (id UUID PRIMARY KEY,, title TEXT);\n-- +goose Down\nDROP TABLE todos;\n")
	err = queries(t.Context(), root)
	if err == nil || !strings.Contains(err.Error(), filepath.Join(layout.MigrationsDir, "001_create_todos.sql")) {
		t.Fatalf("broken migration and no queries: want an error naming the migration, got %v", err)
	}
	if strings.Contains(err.Error(), root) {
		t.Errorf("error should name the migration relative to the backend: %v", err)
	}

	write(t, filepath.Join(root, layout.MigrationsDir, "001_create_todos.sql"), "-- +goose Up\nCREATE TABLE todos (id UUID PRIMARY KEY, title TEXT);\n-- +goose Down\nDROP TABLE todos;\n")
	err = queries(t.Context(), root)
	if err != nil {
		t.Fatalf("valid migration and no queries: %v", err)
	}
}

func TestNoticesStubs(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "go.mod"), "module m\n")
	write(t, filepath.Join(root, layout.FeaturesDir, "todos", "operations.go"), `package todos

func (o *Operations) CreateTodo() error { return fmt.Errorf("x: %w", httpserver.ErrNotImplemented) }
func (o *Operations) ListTodos() error { return fmt.Errorf("x: %w", httpserver.ErrNotImplemented) }
`)
	var got []string
	Notice = func(s string) { got = append(got, s) }
	defer func() { Notice = func(string) {} }()
	err := notices(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !strings.Contains(got[0], "2 operations still answer 501: todos.CreateTodo, todos.ListTodos") {
		t.Errorf("notices = %q", got)
	}
}

func TestNewMigrationsHint(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	root := filepath.Join(t.TempDir(), "todo")
	write(t, filepath.Join(root, layout.MigrationsDir, "001_create_todos.sql"), "")
	var got []string
	Notice = func(s string) { got = append(got, s) }
	defer func() { Notice = func(string) {} }()
	newMigrationsHint(root)
	if len(got) != 0 {
		t.Fatalf("the first gen only records: %q", got)
	}
	write(t, filepath.Join(root, layout.MigrationsDir, "002_add_todo_details.sql"), "")
	newMigrationsHint(root)
	if len(got) != 1 || got[0] != "new migration 002_add_todo_details.sql — run: just migrate todo" {
		t.Errorf("hint = %q", got)
	}
	newMigrationsHint(root)
	if len(got) != 1 {
		t.Errorf("a migration is new only once: %q", got)
	}
}
