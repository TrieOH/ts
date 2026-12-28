package sqlcplugin

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TrieOH/ts/internal/layout"
)

const config = `version: "2"
overrides:
  go:
    overrides:
      - { db_type: "uuid", nullable: false, go_type: { import: "uuid", type: "UUID" } }
      - { db_type: "uuid", nullable: true, go_type: { import: "uuid", type: "UUID", pointer: true } }
      - { db_type: "pg_catalog.int4", nullable: false, go_type: { type: "int" } }
      - { db_type: "pg_catalog.int4", nullable: true, go_type: { type: "int", pointer: true } }
      - { db_type: "timestamptz", nullable: false, go_type: { import: "time", type: "Time" } }
      - { db_type: "timestamptz", nullable: true, go_type: { import: "time", type: "Time", pointer: true } }
      - { db_type: "jsonb", nullable: false, go_type: { import: "encoding/json", type: "RawMessage" } }
      - { db_type: "jsonb", nullable: true, go_type: { import: "encoding/json", type: "RawMessage", pointer: true } }
      - { column: "todos.status", go_type: { import: "todo/models", type: "Status" } }
sql:
  - engine: "postgresql"
    schema: "db/migrations"
    queries: "db/queries/*.sql"
    gen:
      go: { package: "db", sql_package: "pgx/v5", emit_json_tags: true, emit_pointers_for_null_types: true, out: "gen/db" }
    codegen:
      - { plugin: "ts-db", out: "gen/db" }
plugins:
  - { name: "ts-db", process: { cmd: "ts" }, env: ["PATH"] }
`

const migration = `-- +goose Up
CREATE TABLE owners (id UUID PRIMARY KEY, name TEXT NOT NULL);
CREATE TABLE todos (
    id       UUID PRIMARY KEY,
    owner_id UUID REFERENCES owners (id),
    title    TEXT NOT NULL,
    status   TEXT NOT NULL,
    CONSTRAINT todos_title_key UNIQUE (title)
);
-- +goose Down
DROP TABLE todos;
`

//nolint:dupword // a type's name after the last line's
const model = `package models

import "uuid"

type Status string

type Owner struct {
	ID       uuid.UUID
	FullName string ` + "`db:\"name\"`" + `
}

type Todo struct {
	ID      uuid.UUID
	OwnerID *uuid.UUID
	Title   string
	Status  Status
	Open    bool ` + "`db:\",optional\"`" + `
}

func (t *Todo) Derive() { t.Open = t.Status == "open" }

type TodoWithOwner struct {
	Todo  Todo
	Owner Owner
}

type Label struct {
	ID    uuid.UUID
	Title string
}

type LabeledTodo struct {
	Label  Label
	Status Status
}
`

const problems = `components:
  schemas:
    TodoTitleTaken:
      x-problem: { slug: todo-title-taken, status: 409, title: Title Taken, description: "Taken.", error: ErrTodoTitleTaken, detail: "another todo has this title; pick a different one", constraints: [todos_title_key] }
    Busy:
      x-problem: { slug: busy, status: 409, title: Busy, description: "Busy.", error: ErrBusy, detail: "someone else is changing this todo; try again" }
    TodoNotFound:
      x-problem: { slug: todo-not-found, status: 404, title: Not Found, description: "Not found.", error: ErrTodoNotFound, detail: "no todo has this id; list them again" }
`

// backend is a Backend with these queries; the rest of its files are always
// the same, but for the ones changed.
func backend(t *testing.T, sql string, changed map[string]string) string {
	t.Helper()
	_, err := exec.LookPath("sqlc")
	if err != nil {
		t.Skip("needs sqlc on PATH")
	}
	root := t.TempDir()
	files := map[string]string{
		"go.mod":                       "module todo\n",
		layout.SpecFile:                "openapi: 3.1.0\npaths: {}\n",
		layout.ProblemsFile:            problems,
		layout.SQLCFile:                config,
		"db/migrations/001_create.sql": migration,
		"db/queries/todos.sql":         sql,
		"models/models.go":             model,
	}
	maps.Copy(files, changed)
	for name, src := range files {
		path := filepath.Join(root, name)
		err := os.MkdirAll(filepath.Dir(path), 0o750)
		if err != nil {
			t.Fatal(err)
		}
		err = os.WriteFile(path, []byte(src), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestGenerate(t *testing.T) {
	src, err := Generate(t.Context(), backend(t, `-- @not_found ErrTodoNotFound

-- name: GetTodo :one
SELECT * FROM todos WHERE id = @id;

-- name: ClaimTodo :one
-- @optional
UPDATE todos SET owner_id = @owner_id WHERE id = @id AND owner_id IS NULL RETURNING *;

-- name: ListTodosWithOwner :many
-- @returns models.TodoWithOwner
SELECT sqlc.embed(t), sqlc.embed(o) FROM todos t JOIN owners o ON o.id = t.owner_id;

-- name: TodoExists :one
SELECT EXISTS (SELECT 1 FROM todos WHERE id = @id);

-- name: CountTodos :one
SELECT count(*) FROM todos;

-- name: RenameTodo :exec
-- @conflict todos_title_key=ErrBusy
UPDATE todos SET title = @title WHERE id = @id;

-- name: DeleteTodo :execrows
-- @not_found ErrTodoNotFound
DELETE FROM todos WHERE id = @id;

-- name: PurgeTodos :execrows
DELETE FROM todos WHERE owner_id IS NULL;

-- name: GetLabeledTodo :one
-- @returns models.LabeledTodo
SELECT * FROM todos WHERE id = @id;

-- name: ListTitles :many
SELECT title FROM todos;
`, nil))
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(strings.Fields(string(src)), " ")
	for name, want := range map[string]string{
		"a row is its model, a miss the file's error": `func (d *DB) GetTodo(ctx context.Context, id uuid.UUID) (*models.Todo, error) { row, err := d.q.GetTodo(ctx, id) if err != nil { return nil, database.NamedError(err, errs.ErrTodoNotFound) } return new(todoToTodo(row)), nil }`,
		"@optional: a miss is nil":                    `if errors.Is(err, pgx.ErrNoRows) { return nil, nil }`,
		"a model of embedded tables":                  `return models.TodoWithOwner{ Todo: todoToTodo(row.Todo), Owner: ownerToOwner(row.Owner), }`,
		"a model of some of the row's columns":        `return models.LabeledTodo{ Label: models.Label{ ID: row.ID, Title: row.Title, }, Status: row.Status, }`,
		"a field whose column has another name":       `FullName: row.Name,`,
		"Derive runs on each row":                     `m.Derive() return m`,
		"EXISTS is never a miss":                      `func (d *DB) TodoExists(ctx context.Context, id uuid.UUID) (bool, error) { row, err := d.q.TodoExists(ctx, id) if err != nil { return row, database.NamedError(err, database.ErrNotFound) }`,
		"@conflict names the constraint's error":      `func (d *DB) RenameTodo(ctx context.Context, arg RenameTodoParams) error { return database.NamedError(d.q.RenameTodo(ctx, arg), database.ErrNotFound, database.ConstraintErrors{"todos_title_key": errs.ErrBusy}) }`,
		"none affected is a miss when it says so":     `func (d *DB) DeleteTodo(ctx context.Context, id uuid.UUID) error { n, err := d.q.DeleteTodo(ctx, id) return database.NoneAffected(n, err, errs.ErrTodoNotFound) }`,
		"and a count when it doesn't":                 `func (d *DB) PurgeTodos(ctx context.Context) (int64, error)`,
		"the DB opens transactions":                   `func (d *DB) WithTx(ctx context.Context, fn func(ctx context.Context) error) error { return d.tx.WithTx(ctx, fn) }`,
		"and gives back what they make":               `func (d *DB) InTx[T any](ctx context.Context, fn func(ctx context.Context) (T, error)) (T, error) { return d.tx.InTx(ctx, fn) }`,
		"a list is never nil":                         `return append([]string{}, rows...), nil`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("%s: the DB lacks\n%s", name, want)
		}
	}
	if t.Failed() {
		t.Logf("%s", src)
	}
}

func TestGenerateRefuses(t *testing.T) {
	const get = "-- name: GetTodo :one\n"
	for name, tc := range map[string]struct {
		sql     string
		changed map[string]string
		want    string
	}{
		"an error no problem declares": {
			get + "-- @not_found ErrNope\nSELECT * FROM todos WHERE id = @id;\n", nil,
			"db/queries/todos.sql:1 (GetTodo): @not_found ErrNope: no problem declares it",
		},
		"a constraint no migration does": {
			get + "-- @conflict nope_key=ErrBusy\nSELECT * FROM todos WHERE id = @id;\n", nil,
			"@conflict nope_key: no migration declares that constraint",
		},
		"a model that isn't there": {
			get + "-- @returns models.Nope\nSELECT * FROM todos WHERE id = @id;\n", nil,
			"models has no struct of that name",
		},
		"a row without what the model needs": {
			get + "-- @returns models.Todo\nSELECT id, title FROM todos WHERE id = @id;\n", nil,
			"has nothing for models.Todo.Status",
		},
		"a cache name about something else": {
			get + "-- @cache 60s Todo(owner)\nSELECT * FROM todos WHERE id = @id;\n", nil,
			"@cache Todo(owner): GetTodo has no owner",
		},
		"a cache that never ends": {
			get + "-- @cache 48h Todo(id)\nSELECT * FROM todos WHERE id = @id;\n", nil,
			"@cache 48h: between 1s and 24h",
		},
		"a sqlc.yaml without the plain types": {
			get + "SELECT * FROM todos WHERE id = @id;\n",
			map[string]string{layout.SQLCFile: strings.Replace(config, `db_type: "jsonb", nullable: true`, `db_type: "json", nullable: true`, 1)},
			"no override for jsonb with nullable: true",
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Generate(t.Context(), backend(t, tc.sql, tc.changed))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// A query keeps its result, and another one drops it. The edge is told only of
// the names it knows, the ones in a spec.
func TestGenerateCaches(t *testing.T) {
	src, err := Generate(t.Context(), backend(t, `-- name: GetTodo :one
-- @cache 60s Todo(id)
SELECT * FROM todos WHERE id = @id;

-- name: ListTitles :many
-- @cache 2h
SELECT title FROM todos;

-- name: RenameTodo :exec
-- @purge Todo(id)
UPDATE todos SET title = @title WHERE id = @id;

-- name: ClaimTodo :one
-- @optional
-- @purge Todo(id)
-- @purge Owner(res.owner_id)
UPDATE todos SET owner_id = @owner_id WHERE id = @id AND owner_id IS NULL RETURNING *;
`, map[string]string{"internal/features/todos/spec.yml": "paths:\n  /owners:\n    get:\n      operationId: getOwner\n      x-cache-tags: [Owner(owner_id)]\n"}))
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(strings.Fields(string(src)), " ")
	for name, want := range map[string]string{
		"the DB keeps results":              `return &DB{q: New(tx), tx: tx, results: cache.NewResults(10000)}`,
		"a kept row, copied for the caller": `func (d *DB) GetTodo(ctx context.Context, id uuid.UUID) (*models.Todo, error) { out, err := cache.Read(ctx, d.results, cache.Key("GetTodo", id), 1*time.Minute, []string{cachetags.Todo(id)}, func(ctx context.Context) (*models.Todo, error) { return d.runGetTodo(ctx, id) }) if err != nil { return out, err } return cache.Copy(out), nil }`,
		"a list that only expires":          `cache.Read(ctx, d.results, cache.Key("ListTitles"), 2*time.Hour, nil,`,
		"a list is the caller's own":        `return append([]string{}, out...), nil`,
		"a write drops it":                  `func (d *DB) RenameTodo(ctx context.Context, arg RenameTodoParams) error { err := d.runRenameTodo(ctx, arg) if err != nil { return err } cache.Forget(ctx, cachetags.Todo(arg.ID)) return nil }`,
		"and tells the edge what it knows":  `if out != nil { cache.Forget(ctx, cachetags.Todo(arg.ID)) httpcache.Purge(ctx, cachetags.Owner(out.OwnerID)) } return out, nil }`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("%s: the DB lacks\n%s", name, want)
		}
	}
	if t.Failed() {
		t.Logf("%s", src)
	}
}

// TestFixOverrides pins that a column the model has a type for is bound in
// sqlc.yaml, so the query's params have the type too.
func TestFixOverrides(t *testing.T) {
	line := `      - { column: "todos.status", go_type: { import: "todo/models", type: "Status" } }` + "\n"
	root := backend(t, "-- name: GetTodo :one\nSELECT * FROM todos WHERE id = @id;\n",
		map[string]string{layout.SQLCFile: strings.Replace(config, line, "", 1)})

	_, err := Generate(t.Context(), root)
	if err == nil || !strings.Contains(err.Error(), "ts gen --fix") {
		t.Fatalf("err = %v, want it to point at ts gen --fix", err)
	}
	files, err := FixOverrides(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || string(files[0].New) != config {
		t.Fatalf("edits = %s, want the column bound:\n%s", files, line)
	}
	err = os.WriteFile(files[0].Path, files[0].New, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	files, err = FixOverrides(t.Context(), root)
	if err != nil || len(files) != 0 {
		t.Fatalf("a second fix = %v (%v), want nothing", files, err)
	}
}
