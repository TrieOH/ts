package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TrieOH/ts/internal/layout"
)

// queryBackend is a backend with the db part and a todos feature, as files.
func queryBackend(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for rel, s := range map[string]string{
		"go.mod":                             "module todo\n",
		layout.SQLCFile:                      "version: \"2\"\n",
		"db/migrations/001_create_todos.sql": "-- +goose Up\nCREATE TABLE todos (id UUID PRIMARY KEY, title TEXT NOT NULL);\n-- +goose Down\nDROP TABLE todos;\n",
		"db/queries/todos.sql":               "-- The todos feature's queries.\n",
		"models/todos.go":                    "package models\n\nimport \"uuid\"\n\ntype Todo struct {\n\tID    uuid.UUID `json:\"id\"`\n\tTitle string    `json:\"title\"`\n\tDone  bool      `json:\"done\"`\n}\n\ntype NewTodo struct {\n\tTitle string `json:\"title\"`\n}\n",
		"internal/features/todos/operations.go": `package todos

import (
	"context"
	"fmt"
	"uuid"

	"todo/internal/sqlc"
	"todo/models"

	"github.com/TrieOH/ts/kit/httpserver"
)

type Deps struct {
	DB *sqlc.DB
}

type Operations struct{ Deps }

func (o *Operations) GetTodo(ctx context.Context, todoID uuid.UUID) (*models.Todo, error) { //nolint:revive // a stub until written
	return nil, fmt.Errorf("operations.GetTodo: %w", httpserver.ErrNotImplemented)
}

func (o *Operations) CreateTodo(ctx context.Context, body models.NewTodo) (*models.Todo, error) {
	return nil, fmt.Errorf("operations.CreateTodo: %w", httpserver.ErrNotImplemented)
}

func (o *Operations) DeleteTodo(ctx context.Context, todoID uuid.UUID) (*models.Todo, error) {
	return nil, fmt.Errorf("operations.DeleteTodo: %w", httpserver.ErrNotImplemented)
}

func (o *Operations) ListTodos(ctx context.Context, limit *int) ([]models.Todo, error) {
	return nil, fmt.Errorf("operations.ListTodos: %w", httpserver.ErrNotImplemented)
}
`,
	} {
		p := filepath.Join(root, rel)
		err := os.MkdirAll(filepath.Dir(p), 0o750)
		if err != nil {
			t.Fatal(err)
		}
		err = os.WriteFile(p, []byte(s), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestAddQueryAndWire(t *testing.T) {
	root := queryBackend(t)
	read := func(rel string) string {
		b, err := os.ReadFile(filepath.Join(root, rel)) //nolint:gosec // test file
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if !FeatureTable(root, "todos") || FeatureTable(root, "owners") {
		t.Error("FeatureTable should find todos only")
	}
	for _, q := range []Query{{Feature: "todos", Name: "GetTodo"}, {Feature: "todos", Name: "CreateTodo"}} {
		_, err := AddQuery(root, q)
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := AddQuery(root, Query{Feature: "todos", Name: "GetTodo"})
	if err == nil {
		t.Error("a second GetTodo should be refused")
	}
	qs := read("db/queries/todos.sql")
	for _, want := range []string{"\n-- name: GetTodo :one\nSELECT * FROM todos WHERE id = @id;\n", "\n-- name: CreateTodo :one\nINSERT INTO todos DEFAULT VALUES\nRETURNING *;\n"} {
		if !strings.Contains(qs, want) {
			t.Errorf("queries lack %q:\n%s", want, qs)
		}
	}
	if !HasQuery(root, "todos", "GetTodo") || HasQuery(root, "todos", "ListTodos") {
		t.Error("HasQuery should find GetTodo and not ListTodos")
	}

	wireAfterGen(t, root)
}

// wireAfterGen writes what ts gen writes once the SQL is filled in, and checks
// what WireQueries proposes.
func wireAfterGen(t *testing.T, root string) {
	t.Helper()
	gen := `package sqlc

import (
	"context"
	"uuid"

	"todo/models"
)

type CreateTodoParams struct {
	Title string
	Extra int
}

func (q *Queries) GetTodo(ctx context.Context, id uuid.UUID) (Todo, error) { return Todo{}, nil }

func (d *DB) GetTodo(ctx context.Context, id uuid.UUID) (*models.Todo, error) { return nil, nil }

func (d *DB) CreateTodo(ctx context.Context, arg CreateTodoParams) (*models.Todo, error) { return nil, nil }

func (d *DB) DeleteTodo(ctx context.Context, id uuid.UUID) error { return nil }
`
	err := os.MkdirAll(filepath.Join(root, layout.SQLCDir), 0o750)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(filepath.Join(root, layout.SQLCDir, "db.gen.go"), []byte(gen), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	files, err := WireQueries(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("%d edits, want the operations", len(files))
	}
	ops := string(files[0].New)
	for _, want := range []string{
		"return o.DB.GetTodo(ctx, todoID)", // its only uuid param
		"return o.DB.CreateTodo(ctx, sqlc.CreateTodoParams{\n\t\tTitle: body.Title,\n\t\t// TODO: Extra (int)\n\t})",
		`fmt.Errorf("operations.ListTodos: %w", httpserver.ErrNotImplemented)`,  // no query
		`fmt.Errorf("operations.DeleteTodo: %w", httpserver.ErrNotImplemented)`, // the query gives no todo back
	} {
		if !strings.Contains(ops, want) {
			t.Errorf("operations lack %q:\n%s", want, ops)
		}
	}
}
