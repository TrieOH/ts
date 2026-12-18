package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TrieOH/ts/internal/layout"
)

func TestBindEnums(t *testing.T) {
	root := t.TempDir()
	at := func(rel string) string { return filepath.Join(root, rel) }
	for rel, s := range map[string]string{
		"go.mod": "module todo\n",
		filepath.Join(layout.FeaturesDir, "todos", layout.FeatureSpec): `paths: {}

components:
  schemas:
    Todo:
      x-go-type: models.Todo
      type: object
    TodoPriority:
      type: string
      enum: [low, medium, high]
      default: medium
    TodoState:
      type: string
      enum: [in_progress, done]
      x-go-type: models.TodoState
`,
		"models/todos.go": "package models\n\ntype Todo struct {\n\tPriority string `json:\"priority\"`\n}\n",
	} {
		err := os.MkdirAll(filepath.Dir(at(rel)), 0o750)
		if err != nil {
			t.Fatal(err)
		}
		err = os.WriteFile(at(rel), []byte(s), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}
	enums, err := UnboundEnums(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(enums) != 1 || enums[0].Name != "TodoPriority" || strings.Join(enums[0].Values, ",") != "low,medium,high" {
		t.Fatalf("UnboundEnums = %+v, want TodoPriority only", enums)
	}
	files, err := BindEnums(root, enums, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("%d files, want the spec and the models", len(files))
	}
	spec, models := string(files[0].New), string(files[1].New)
	if !strings.Contains(spec, "    TodoPriority:\n      x-go-type: models.TodoPriority\n      x-go-type-import:\n        path: todo/models\n      type: string\n") {
		t.Errorf("spec:\n%s", spec)
	}
	for _, want := range []string{"type TodoPriority string", `TodoPriorityLow    TodoPriority = "low"`, "func (t TodoPriority) Valid() bool", `case "low", "medium", "high":`, "func (TodoPriority) Values() []string", "Priority string"} {
		if !strings.Contains(models, want) {
			t.Errorf("models lack %q:\n%s", want, models)
		}
	}
}
