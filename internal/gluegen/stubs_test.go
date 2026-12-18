package gluegen

import (
	"os"
	"path/filepath"
	"strings"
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
	err := os.MkdirAll(dir, 0o750)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(filepath.Join(dir, "operations.go"), []byte(operationsSrc), 0o600)
	if err != nil {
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

func TestClean(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, layout.FeaturesDir, "todos")
	err := os.MkdirAll(dir, 0o750)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "operations.go")
	src := strings.Replace(operationsSrc, "// GetTodo gets one.", "// GetTodo gets one. //nolint:revive // a stub until written", 1)
	err = os.WriteFile(path, []byte(src), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	files, err := Clean(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("Clean = %d files, want 1", len(files))
	}
	got := string(files[0].New)
	want := `// ListTodos is a stub`
	if strings.Contains(got, want) {
		t.Errorf("the written method kept its stub doc line:\n%s", got)
	}
	if !strings.Contains(got, "func (o *Operations) ListTodos(ctx context.Context) ([]models.Todo, error) {\n") {
		t.Errorf("the written method kept its nolint directive:\n%s", got)
	}
	for _, keep := range []string{"// CreateTodo is a stub written by ts add route", "CreateTodo(ctx context.Context) error { //nolint:revive // a stub until written", "// GetTodo gets one. //nolint:revive // a stub until written"} {
		if !strings.Contains(got, keep) {
			t.Errorf("Clean touched what it shouldn't: lacks %q:\n%s", keep, got)
		}
	}
	if b, _ := os.ReadFile(path); string(b) != src { //nolint:gosec // test file
		t.Error("Clean wrote the file; it should only propose the edit")
	}
}
