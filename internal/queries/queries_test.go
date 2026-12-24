package queries

import (
	"reflect"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	t.Parallel()
	got, err := parse("db/queries/todos.sql", `-- Todos and who wrote them.
-- @not_found ErrTodoNotFound
-- @conflict todos_title_key=ErrTitleTaken

-- name: GetTodo :one
SELECT * FROM todos WHERE id = $1;

-- name: FindTodo :one
-- FindTodo is nil when there is none.
-- @optional
SELECT * FROM todos WHERE title = $1;

-- name: CreateTodo :one
-- @not_found ErrOwnerNotFound
-- @conflict todos_title_key=ErrOwnTitleTaken
-- @returns models.TodoWithOwner
-- @queue
INSERT INTO todos (title) VALUES ($1) RETURNING *;

-- name: DeleteTodo :execrows
DELETE FROM todos WHERE id = $1;

-- name: CloseTodo :execrows
-- @not_found ErrTodoNotFound
UPDATE todos SET closed = true WHERE id = $1;

-- name: HasTodos :one
SELECT EXISTS (SELECT 1 FROM todos);

-- name: MoveTodos :batchexec
-- @item id
UPDATE todos SET position = $2 WHERE id = $1;
`)
	if err != nil {
		t.Fatal(err)
	}
	file := "db/queries/todos.sql"
	shared := map[string]string{"todos_title_key": "ErrTitleTaken"}
	want := []Query{
		{Name: "GetTodo", Kind: "one", File: file, Line: 5, NotFound: "ErrTodoNotFound", Conflicts: shared},
		{Name: "FindTodo", Kind: "one", File: file, Line: 8, Optional: true, Conflicts: shared},
		{
			Name: "CreateTodo", Kind: "one", File: file, Line: 13, NotFound: "ErrOwnerNotFound",
			Conflicts: map[string]string{"todos_title_key": "ErrOwnTitleTaken"},
			Returns:   "models.TodoWithOwner", Queue: true,
		},
		// Whether no affected row is a miss is the query's own to say.
		{Name: "DeleteTodo", Kind: "execrows", File: file, Line: 20, Conflicts: shared},
		{Name: "CloseTodo", Kind: "execrows", File: file, Line: 23, NotFound: "ErrTodoNotFound", Conflicts: shared},
		{Name: "HasTodos", Kind: "one", File: file, Line: 27, Always: true, Conflicts: shared},
		{Name: "MoveTodos", Kind: "batchexec", File: file, Line: 30, Item: "id", Conflicts: shared},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d queries, want %d", len(got), len(want))
	}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Errorf("got  %+v\nwant %+v", got[i], want[i])
		}
	}
}

func TestParseRejects(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ src, want string }{
		"not an error":         {"-- name: A :one\n-- @not_found todo\nSELECT 1;", `f.sql:2: @not_found takes a named error, like ErrTodoNotFound, not "todo"`},
		"not found on many":    {"-- name: A :many\n-- @not_found ErrA\nSELECT 1;", "f.sql:2: @not_found needs a :one or :execrows query, and this one is :many"},
		"optional file":        {"-- @optional\n-- name: A :one\nSELECT 1;", "f.sql:1: @optional is for one :one query"},
		"optional not found":   {"-- name: A :one\n-- @optional\n-- @not_found ErrA\nSELECT 1;", "f.sql:3: @not_found and @optional don't go together"},
		"conflict":             {"-- name: A :one\n-- @conflict ErrA\nSELECT 1;", `f.sql:2: @conflict takes constraint=ErrName, not "ErrA"`},
		"returns":              {"-- name: A :one\n-- @returns Todo\nSELECT 1;", `f.sql:2: @returns takes a model, like models.Todo, or row, not "Todo"`},
		"queue":                {"-- name: A :batchexec\n-- @queue\nSELECT 1;", "f.sql:2: @queue is for one :one, :many, :exec or :execrows query"},
		"item":                 {"-- name: A :one\n-- @item id\nSELECT 1;", "f.sql:2: @item names a param of one :batchexec query"},
		"unknown":              {"-- name: A :one\n-- @notfound ErrA\nSELECT 1;", "f.sql:2: unknown annotation @notfound (ts help queries)"},
		"below the SQL":        {"-- name: A :one\nSELECT 1;\n-- @optional\n-- name: B :one\nSELECT 1;", "f.sql:3: @optional goes right under its query's -- name line"},
		"not found of a check": {"-- name: A :one\n-- @not_found ErrA\nSELECT EXISTS (SELECT 1);", "f.sql:3: A gives true or false, never no row: it takes no @not_found or @optional"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := parse("f.sql", tc.src)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want %s", err, tc.want)
			}
		})
	}
}
