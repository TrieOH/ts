package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TrieOH/ts/internal/edits"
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

func TestBindEnumsReusesExistingTypesAndCreatesNewFiles(t *testing.T) {
	root := t.TempDir()
	at := func(rel string) string { return filepath.Join(root, rel) }
	for rel, s := range map[string]string{
		"go.mod": "module app\n",
		filepath.Join(layout.FeaturesDir, "email_templates", layout.FeatureSpec): `paths: {}

components:
  schemas:
    EmailTemplateKind:
      type: string
      enum: [verify, reset, tos]
    AlreadyComplete:
      type: string
      enum: [a, b]
`,
		filepath.Join(layout.FeaturesDir, "checkouts", layout.FeatureSpec): `paths: {}

components:
  schemas:
    CheckoutPaymentMethod:
      type: string
      enum: [pix, card]
`,
		// Declared in a file whose name doesn't match the feature (like identityx's models/emails.go).
		"models/emails.go": `package models

type EmailTemplateKind string

const (
	VerifyEmailTemplateKind EmailTemplateKind = "verify"
	ResetEmailTemplateKind  EmailTemplateKind = "reset"
	TosEmailTemplateKind    EmailTemplateKind = "tos"
)

type AlreadyComplete string

func (a AlreadyComplete) Valid() bool      { return a == "a" || a == "b" }
func (AlreadyComplete) Values() []string   { return []string{"a", "b"} }
`,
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
	files, err := BindEnums(root, enums, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = edits.Apply(files)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}

	// Must not create a duplicate models/email_templates.go file.
	_, err = os.Stat(at("models/email_templates.go"))
	if !os.IsNotExist(err) {
		t.Fatalf("unexpected models/email_templates.go created (err=%v)", err)
	}

	// models/emails.go should have Valid/Values added for EmailTemplateKind, with no duplicate type declarations.
	emailsGo, err := os.ReadFile(at("models/emails.go"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(emailsGo)
	if strings.Count(src, "type EmailTemplateKind string") != 1 {
		t.Errorf("expected exactly 1 EmailTemplateKind declaration:\n%s", src)
	}
	if strings.Count(src, "func (e EmailTemplateKind) Valid() bool") != 1 {
		t.Errorf("expected Valid() added for EmailTemplateKind:\n%s", src)
	}
	if strings.Count(src, "func (EmailTemplateKind) Values() []string") != 1 {
		t.Errorf("expected Values() added for EmailTemplateKind:\n%s", src)
	}
	if strings.Count(src, "func (a AlreadyComplete) Valid() bool") != 1 {
		t.Errorf("expected AlreadyComplete Valid() untouched:\n%s", src)
	}

	// Brand-new models/checkouts.go should be created cleanly by edits.Apply.
	checkoutsGo, err := os.ReadFile(at("models/checkouts.go"))
	if err != nil {
		t.Fatalf("models/checkouts.go not created: %v", err)
	}
	if !strings.Contains(string(checkoutsGo), "type CheckoutPaymentMethod string") {
		t.Errorf("models/checkouts.go missing type:\n%s", checkoutsGo)
	}
}
