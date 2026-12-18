package gluegen

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/TrieOH/ts/internal/layout"
)

const operationsSrc = `package todos

// CreateTodo is a stub written by ts add route: it answers 501 until you write it.
func (o *Operations) CreateTodo(ctx context.Context) error { //nolint:revive // a stub until written
	return fmt.Errorf("operations.CreateTodo: %w", httpserver.ErrNotImplemented)
}

// ListTodos is a stub written by ts add route: it answers 501 until you write it.
func (o *Operations) ListTodos(ctx context.Context) ([]models.Todo, error) { //nolint:revive // a stub until written
	return o.Todos.ListTodos(ctx)
}

// GetTodo gets one.
func (o *Operations) GetTodo(ctx context.Context) error {
	return nil
}

func helper() error { return httpserver.ErrNotImplemented }
`

func TestFindStubs(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, layout.FeaturesDir, "todos")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "operations.go"), []byte(operationsSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	stubs, marked, err := FindStubs(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(stubs) != 1 || stubs[0].Name() != "todos.CreateTodo" || stubs[0].Line != 4 {
		t.Errorf("stubs = %+v, want todos.CreateTodo on line 4", stubs)
	}
	if len(marked) != 1 || marked[0].Name() != "todos.ListTodos" || !marked[0].Written {
		t.Errorf("marked = %+v, want todos.ListTodos", marked)
	}
}
