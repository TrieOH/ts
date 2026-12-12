package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TrieOH/ts/internal/layout"
)

func TestMigrationNumbersAfterTheLast(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, layout.MigrationsDir)
	err := os.MkdirAll(dir, 0o750)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"001_init.sql", "007_drop_river.sql", "notes.txt"} {
		err = os.WriteFile(filepath.Join(dir, name), nil, 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}
	path, err := Migration(root, "add_widgets")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != "008_add_widgets.sql" {
		t.Errorf("got %s, want 008_add_widgets.sql", filepath.Base(path))
	}
	body, err := os.ReadFile(path) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "-- +goose Up\n\n-- +goose Down\n" {
		t.Errorf("body:\n%s", body)
	}
	_, err = Migration(root, "add_widgets")
	if err == nil {
		t.Error("a second migration with the same name was written")
	}
	_, err = Migration(root, "Add-Widgets")
	if err == nil {
		t.Error("a name that isn't snake_case was accepted")
	}
}

func TestMigrationNeedsTheDBPart(t *testing.T) {
	_, err := Migration(t.TempDir(), "init")
	if err == nil || !strings.Contains(err.Error(), "db part is off") {
		t.Fatalf("got %v", err)
	}
}

const problemsYML = `# The Backend's own problems.
components:
  schemas:

    FormNameTaken:
      x-problem:
        slug: form-name-taken
        status: 409
        title: Form Name Taken
        description: |
          A form with this name
          already exists.
        error: ErrFormNameTaken
        detail: "this name is taken"

    # not found

x-shared-errors:
  not-found:
    ErrFormNotFound: "form not found"
`

func edit(t *testing.T, src string, do func(*yamlFile) error) string {
	t.Helper()
	f, err := parseYAML("problems.yml", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	err = do(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(f.bytes())
}

func TestAddProblemAppendsToSchemasKeepingTheRest(t *testing.T) {
	got := edit(t, problemsYML, func(f *yamlFile) error {
		return f.addProblem(Problem{Slug: "widget-name-taken", Status: 409, Detail: `the "name" is taken`, Constraints: []string{"uniq_widget_name"}})
	})
	want := strings.Replace(problemsYML, `        detail: "this name is taken"
`, `        detail: "this name is taken"

    WidgetNameTaken:
      x-problem:
        slug: widget-name-taken
        status: 409
        title: Widget Name Taken
        description: "Widget name taken."
        error: ErrWidgetNameTaken
        constraints: [uniq_widget_name]
        detail: "the \"name\" is taken"
`, 1)
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestAddProblemMakesComponentsAndSchemas(t *testing.T) {
	for name, src := range map[string]string{
		"no components": "paths: {}\n",
		"no schemas":    "components:\n  parameters:\n    ID:\n      name: id\n",
		"empty schemas": "components:\n  schemas: {}\n",
	} {
		got := edit(t, src, func(f *yamlFile) error {
			return f.addProblem(Problem{Slug: "gone", Status: 410, Detail: "it is gone"})
		})
		if !strings.Contains(got, "  schemas:\n") || !strings.Contains(got, "    Gone:\n      x-problem:\n        slug: gone\n") {
			t.Errorf("%s: got:\n%s", name, got)
		}
		_, err := parseYAML("x.yml", []byte(got))
		if err != nil {
			t.Errorf("%s: the result doesn't parse: %v", name, err)
		}
	}
}

func TestAddProblemRefusesADuplicate(t *testing.T) {
	f, err := parseYAML("problems.yml", []byte(problemsYML))
	if err != nil {
		t.Fatal(err)
	}
	err = f.addProblem(Problem{Slug: "form-name-taken", Status: 409, Detail: "taken"})
	if err == nil {
		t.Error("a second FormNameTaken was written")
	}
}

func TestAddSharedError(t *testing.T) {
	got := edit(t, problemsYML, func(f *yamlFile) error {
		return f.addSharedError(Problem{Slug: "not-found", Shared: true, Error: "ErrWidgetNotFound", Detail: "widget not found"})
	})
	if !strings.HasSuffix(got, "    ErrFormNotFound: \"form not found\"\n    ErrWidgetNotFound: \"widget not found\"\n") {
		t.Errorf("got:\n%s", got)
	}
	got = edit(t, problemsYML, func(f *yamlFile) error {
		return f.addSharedError(Problem{Slug: "validation", Shared: true, Error: "ErrBadWidget", Detail: "bad widget", Constraints: []string{"chk_widget"}})
	})
	if !strings.HasSuffix(got, "  not-found:\n    ErrFormNotFound: \"form not found\"\n  validation:\n    ErrBadWidget:\n      detail: \"bad widget\"\n      constraints: [chk_widget]\n") {
		t.Errorf("got:\n%s", got)
	}
	got = edit(t, "components:\n  schemas: {}\n", func(f *yamlFile) error {
		return f.addSharedError(Problem{Slug: "not-found", Shared: true, Error: "ErrWidgetNotFound", Detail: "widget not found"})
	})
	if !strings.HasSuffix(got, "\nx-shared-errors:\n  not-found:\n    ErrWidgetNotFound: \"widget not found\"\n") {
		t.Errorf("got:\n%s", got)
	}
}
