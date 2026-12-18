package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TrieOH/ts/internal/layout"
)

const fixSpec = `# Todos.
paths:
  /todos:
    post:
      operationId: createTodo
      x-problems: [not-implemented]   # until written
      responses: {}
    get:
      operationId: listTodos
      x-problems:
        - not-implemented
        - todo-gone
      responses: {}
  /todos/{id}:
    get:
      operationId: getTodo
      responses: {}
`

func TestFixXProblems(t *testing.T) {
	for _, c := range []struct {
		op          string
		add, remove []string
		want        string
	}{
		{"createTodo", nil, []string{"not-implemented"}, `# Todos.
paths:
  /todos:
    post:
      operationId: createTodo
      responses: {}
`},
		{"createTodo", []string{"todo-title-taken"}, []string{"not-implemented"}, `      operationId: createTodo
      x-problems: [todo-title-taken]
      responses: {}
`},
		{"listTodos", []string{"bad-page"}, []string{"not-implemented"}, `      operationId: listTodos
      x-problems:
        - todo-gone
        - bad-page
      responses: {}
`},
		{"getTodo", []string{"todo-gone"}, nil, `      operationId: getTodo
      x-problems: [todo-gone]
      responses: {}
`},
	} {
		root := t.TempDir()
		path := filepath.Join(root, layout.FeaturesDir, "todos", layout.FeatureSpec)
		err := os.MkdirAll(filepath.Dir(path), 0o750)
		if err != nil {
			t.Fatal(err)
		}
		err = os.WriteFile(path, []byte(fixSpec), 0o600)
		if err != nil {
			t.Fatal(err)
		}
		err = os.WriteFile(filepath.Join(root, layout.SpecFile), []byte("paths: {}\n"), 0o600)
		if err != nil {
			t.Fatal(err)
		}
		fs, err := FixXProblems(root, []XProblemsFix{{OpID: c.op, Add: c.add, Remove: c.remove}})
		if err != nil || len(fs) != 1 {
			t.Fatalf("%s: %d edits, %v", c.op, len(fs), err)
		}
		f := fs[0]
		if f.Path != path {
			t.Errorf("%s: edits %s, want %s", c.op, f.Path, path)
		}
		got := string(f.New)
		if !strings.Contains(got, c.want) {
			t.Errorf("%s +%v -%v:\n%s\nwant it to contain:\n%s", c.op, c.add, c.remove, got, c.want)
		}
	}
}

func TestFixXProblemsTwiceInOneFile(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, layout.FeaturesDir, "todos", layout.FeatureSpec)
	err := os.MkdirAll(filepath.Dir(path), 0o750)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(path, []byte(fixSpec), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(filepath.Join(root, layout.SpecFile), []byte("paths: {}\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	fs, err := FixXProblems(root, []XProblemsFix{{OpID: "createTodo", Remove: []string{"not-implemented"}}, {OpID: "getTodo", Add: []string{"todo-gone"}}})
	if err != nil || len(fs) != 1 {
		t.Fatalf("%d edits, %v; want one edit of the file", len(fs), err)
	}
	got := string(fs[0].New)
	if strings.Contains(got, "[not-implemented]") || !strings.Contains(got, "x-problems: [todo-gone]") {
		t.Errorf("both fixes should land:\n%s", got)
	}
}
