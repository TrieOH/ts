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
		"ports/todos.go":                     "package ports\n\n// TodoRepo is what the todos feature needs from storage.\ntype TodoRepo interface{}\n",
		"models/todos.go":                    "package models\n\nimport \"uuid\"\n\ntype Todo struct {\n\tID    uuid.UUID `json:\"id\"`\n\tTitle string    `json:\"title\"`\n\tDone  bool      `json:\"done\"`\n}\n",
		"internal/features/todos/repo.go":    "package todos\n\nimport (\n\t\"todo/internal/sqlc\"\n\n\t\"github.com/TrieOH/ts/kit/database\"\n)\n\ntype Repo struct {\n\tq   *sqlc.Queries\n\tdbe database.ErrorHandler\n}\n",
		"internal/features/todos/operations.go": `package todos

import (
	"context"
	"fmt"
	"uuid"

	"todo/models"
	"todo/ports"

	"github.com/TrieOH/ts/kit/httpserver"
)

type Deps struct {
	Todos ports.TodoRepo
}

type Operations struct{ Deps }

func (o *Operations) GetTodo(ctx context.Context, todoID uuid.UUID) (*models.Todo, error) { //nolint:revive // a stub until written
	return nil, fmt.Errorf("operations.GetTodo: %w", httpserver.ErrNotImplemented)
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
	ports := read("ports/todos.go")
	if !strings.Contains(ports, "\tGetTodo(ctx context.Context, id uuid.UUID) (*models.Todo, error)\n\tCreateTodo(ctx context.Context, in models.Todo) (*models.Todo, error)\n}") {
		t.Errorf("ports:\n%s", ports)
	}
	repo := read("internal/features/todos/repo.go")
	if strings.Count(repo, layout.WireMarker) != 2 {
		t.Errorf("repo stubs:\n%s", repo)
	}

	wireAfterSQLC(t, root)
}

func TestWireExistingQuery(t *testing.T) {
	root := queryBackend(t)
	sqlPath := filepath.Join(root, "db/queries/todos.sql")
	err := os.WriteFile(sqlPath, []byte("-- name: GetTodo :one\nSELECT * FROM todos WHERE id = @id;\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if !HasQuery(root, "todos", "GetTodo") || HasQuery(root, "todos", "ListTodos") {
		t.Error("HasQuery should find GetTodo only")
	}
	if HasPortMethod(root, "todos", "GetTodo") {
		t.Error("HasPortMethod should be false before wiring")
	}
	changed, err := WireExistingQuery(root, Query{Feature: "todos", Name: "GetTodo", Kind: QueryOne})
	if err != nil {
		t.Fatal(err)
	}
	if len(changed) != 2 {
		t.Errorf("changed = %v, want ports and repo", changed)
	}
	if !HasPortMethod(root, "todos", "GetTodo") {
		t.Error("HasPortMethod should be true after wiring")
	}
	// Idempotent: a second call should not duplicate methods.
	changed2, err := WireExistingQuery(root, Query{Feature: "todos", Name: "GetTodo", Kind: QueryOne})
	if err != nil {
		t.Fatal(err)
	}
	if len(changed2) != 0 {
		t.Errorf("second WireExistingQuery changed %v, want none", changed2)
	}
}

// wireAfterSQLC writes what sqlc writes once the SQL is filled in, and
// checks what WireQueries proposes.
func wireAfterSQLC(t *testing.T, root string) {
	t.Helper()
	gen := `package sqlc

import (
	"context"
	"uuid"
)

type Todo struct {
	ID    uuid.UUID ` + "`json:\"id\"`" + `
	Title string    ` + "`json:\"title\"`" + `
}

type CreateTodoParams struct {
	Title string
	Extra int
}

func (q *Queries) GetTodo(ctx context.Context, id uuid.UUID) (Todo, error) { return Todo{}, nil }

func (q *Queries) CreateTodo(ctx context.Context, arg CreateTodoParams) (Todo, error) { return Todo{}, nil }
`
	err := os.MkdirAll(filepath.Join(root, layout.SQLCDir), 0o750)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(filepath.Join(root, layout.SQLCDir, "todos.sql.go"), []byte(gen), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	files, err := WireQueries(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("%d edits, want the repo and the operations", len(files))
	}
	repo, ops := string(files[0].New), string(files[1].New)
	for _, want := range []string{
		"row, err := database.Queries(ctx, r.q).GetTodo(ctx, id)\n\treturn database.One(row, err, r.dbe, mapTodo)",
		"sqlc.CreateTodoParams{\n\t\tTitle: in.Title,\n\t\t// TODO: Extra (int)\n\t})",
		"func mapTodo(row sqlc.Todo) models.Todo {",
		"\t\tID:    row.ID,\n",
		"// TODO: Done: the row has no column for it",
	} {
		if !strings.Contains(repo, want) {
			t.Errorf("repo lacks %q:\n%s", want, repo)
		}
	}
	if strings.Contains(repo, "httpserver") || strings.Contains(repo, layout.WireMarker) {
		t.Errorf("repo kept its stub:\n%s", repo)
	}
	if !strings.Contains(ops, "return o.Todos.GetTodo(ctx, todoID)") {
		t.Errorf("GetTodo should call the port, by the only uuid param:\n%s", ops)
	}
	if !strings.Contains(ops, `fmt.Errorf("operations.ListTodos: %w", httpserver.ErrNotImplemented)`) {
		t.Errorf("ListTodos has no port method: it stays a stub:\n%s", ops)
	}
}
