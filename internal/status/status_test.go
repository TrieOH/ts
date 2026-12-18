package status

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TrieOH/ts/internal/layout"
)

func write(t *testing.T, path, s string) {
	t.Helper()
	err := os.MkdirAll(filepath.Dir(path), 0o750)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(path, []byte(s), 0o600)
	if err != nil {
		t.Fatal(err)
	}
}

func TestBackendFindings(t *testing.T) {
	root := filepath.Join(t.TempDir(), "todo")
	at := func(rel string) string { return filepath.Join(root, rel) }
	write(t, at(layout.SpecFile), "paths: {}\n")
	write(t, at(layout.ProblemsFile), "components:\n  schemas:\n    TodoGone:\n      x-problem:\n        constraints: [todos_owner_fk]\n")
	write(t, at("db/migrations/001_create_todos.sql"), `-- +goose Up
CREATE TABLE todos (
    id UUID PRIMARY KEY,
    CONSTRAINT todos_title_unique UNIQUE (title),
    CONSTRAINT todos_owner_fk FOREIGN KEY (owner) REFERENCES owners (id)
);
-- +goose Down
ALTER TABLE todos DROP CONSTRAINT todos_gone;
`)
	write(t, at("db/migrations/002_empty.sql"), "-- +goose Up\n-- nothing yet\n\n-- +goose Down\n")
	write(t, at("db/queries/todos.sql"), "-- name: GetTodo :one\nSELECT 1;\n\n-- name: CountTodos :one\nSELECT count(*) FROM todos;\n")
	write(t, at("db/queries/owners.sql"), "-- The owners queries.\n")
	write(t, at("internal/sqlc/todos.sql.go"), "package sqlc\n\nfunc (q *Queries) GetTodo(ctx context.Context) error { return nil }\n\nfunc (q *Queries) ListTodos(ctx context.Context) error { return nil }\n")
	write(t, at("internal/features/todos/repo.go"), "package todos\n\nfunc (r *Repo) List() { r.q.ListTodos(nil) }\n")
	write(t, at("internal/features/todos/spec.yml"), "paths:\n  /todos/{id}:\n    get:\n      operationId: getTodo\n      x-problems: [not-implemented]\n")
	write(t, at("internal/features/todos/operations.go"), "package todos\n\nfunc (o *Operations) GetTodo() error { //nolint:revive // a stub until written\n\treturn nil\n}\n")
	write(t, at("models/todos.go"), "package models\n\ntype Todo struct{}\n\ntype Owner struct{ ID string }\n")
	write(t, at(".example.env"), "APP_NAME=Todo # [required]\nAPI_URL=x\n")
	write(t, at(".env"), "APP_NAME=Todo\n")

	b := backend(t.Context(), root, Options{})
	got := make([]string, 0, len(b.Findings))
	for _, f := range b.Findings {
		got = append(got, f.Check+": "+f.What)
	}
	for _, want := range []string{
		"stub markers: 1 written operation carries stub markers",
		"problems: getTodo lists not-implemented in x-problems, but the operation is written",
		"queries: CountTodos isn't generated yet",
		"queries: GetTodo is never called",
		"constraints: todos_title_unique has no problem: a violation answers 500",
		"migrations: db/migrations/002_empty.sql has no SQL yet",
		"queries: db/queries/owners.sql declares no query yet",
		"models: models.Todo has no fields",
		"env: .env is missing API_URL",
	} {
		if !slices.Contains(got, want) {
			t.Errorf("findings lack %q:\n  %s", want, strings.Join(got, "\n  "))
		}
	}
	for _, f := range got {
		if strings.Contains(f, "todos_owner_fk") || strings.Contains(f, "todos_gone") || strings.Contains(f, "ListTodos") || strings.Contains(f, "Owner ") {
			t.Errorf("a false finding: %s", f)
		}
	}
}
