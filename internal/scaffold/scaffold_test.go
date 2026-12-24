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

func TestCheckFeatureNameAndSingular(t *testing.T) {
	for _, valid := range []string{"auth", "billing", "people", "checkin", "search", "health", "widgets", "api_keys", "status", "v2"} {
		err := CheckFeatureName(valid)
		if err != nil {
			t.Errorf("CheckFeatureName(%q) = %v, want nil", valid, err)
		}
	}
	for _, bad := range []string{"", "Widgets", "01auth", "api-keys", "_auth", "type", "func", "map", "select", "package"} {
		err := CheckFeatureName(bad)
		if err == nil {
			t.Errorf("CheckFeatureName(%q) = nil, want error", bad)
		}
	}
	for _, tc := range []struct {
		in, singular, model string
	}{
		{"widgets", "widget", "Widget"},
		{"api_keys", "api_key", "ApiKey"},
		{"people", "person", "Person"},
		{"auth", "auth", "Auth"},
		{"billing", "billing", "Billing"},
		{"checkin", "checkin", "Checkin"},
		{"search", "search", "Search"},
		{"health", "health", "Health"},
		{"status", "status", "Status"},
		{"address", "address", "Address"},
		{"categories", "category", "Category"},
		{"s", "s", "S"},
	} {
		if got := Singular(tc.in); got != tc.singular {
			t.Errorf("Singular(%q) = %q, want %q", tc.in, got, tc.singular)
		}
		if got := ModelType(tc.in); got != tc.model {
			t.Errorf("ModelType(%q) = %q, want %q", tc.in, got, tc.model)
		}
	}
}

func TestAddFeatureNonPlural(t *testing.T) {
	root := t.TempDir()
	err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/shop\n\ngo 1.25\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(filepath.Join(root, layout.SpecFile), []byte("openapi: 3.1.0\npaths: {}\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, wantType, wantSchema string
	}{
		{"auth", "// @ An auth.\ntype Auth struct{}", "    Auth: { x-go-type: models.Auth }\n"},
		{"people", "// @ A person.\ntype Person struct{}", "    Person: { x-go-type: models.Person }\n"},
		{"billing", "// @ A billing.\ntype Billing struct{}", "    Billing: { x-go-type: models.Billing }\n"},
	} {
		files, err := AddFeature(root, tc.name)
		if err != nil {
			t.Fatalf("AddFeature(%q): %v", tc.name, err)
		}
		if len(files) == 0 {
			t.Fatalf("AddFeature(%q) wrote no files", tc.name)
		}
		model, err := os.ReadFile(filepath.Join(root, "models", tc.name+".go")) //nolint:gosec // test file
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(model), tc.wantType) {
			t.Errorf("models/%s.go:\n%s\nwant %q", tc.name, model, tc.wantType)
		}
		spec, err := os.ReadFile(filepath.Join(root, layout.FeaturesDir, tc.name, layout.FeatureSpec)) //nolint:gosec // test file
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(spec), tc.wantSchema) {
			t.Errorf("spec.yml for %s:\n%s\nwant %q", tc.name, spec, tc.wantSchema)
		}
	}
}

func TestAddProblemValidatesDetailUpfront(t *testing.T) {
	root := t.TempDir()
	for _, detail := range []string{
		"This widget cannot be modified.",
		"widget cannot be modified.",
		"widget archived",
	} {
		_, err := AddProblem(root, Problem{Slug: "widget-archived", Status: 409, Detail: detail})
		if err == nil || !strings.Contains(err.Error(), "--detail") {
			t.Errorf("AddProblem(detail=%q) = %v, want upfront --detail error", detail, err)
		}
	}
}

func TestAddFeatureDBEmptySkeleton(t *testing.T) {
	for _, tc := range []struct {
		name         string
		withProblems bool
		wantHeader   []string
	}{
		{"no-problems", false, nil},
		{"with-problems", true, []string{"\n-- @not_found ErrWidgetNotFound\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkFeatureDBEmptySkeleton(t, tc.withProblems, tc.wantHeader)
		})
	}
}

func checkFeatureDBEmptySkeleton(t *testing.T, withProblems bool, wantHeader []string) {
	t.Helper()
	root := t.TempDir()
	mustWrite := func(rel, content string) {
		p := filepath.Join(root, rel)
		err := os.MkdirAll(filepath.Dir(p), 0o750)
		if err != nil {
			t.Fatal(err)
		}
		err = os.WriteFile(p, []byte(content), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("go.mod", "module example.com/shop\n\ngo 1.27\n")
	mustWrite(layout.SpecFile, "openapi: 3.1.0\npaths: {}\n")
	mustWrite(filepath.Join(layout.MigrationsDir, ".gitkeep"), "")
	mustWrite(filepath.Join(layout.QueriesDir, ".gitkeep"), "")
	if withProblems {
		mustWrite(layout.ProblemsFile, "components:\n  schemas:\n    NotFound:\n      x-problem:\n        slug: not-found\n        status: 404\n        title: Not Found\n        description: Resource not found.\n")
	}

	_, err := AddFeature(root, "widgets")
	if err != nil {
		t.Fatalf("AddFeature(widgets): %v", err)
	}

	read := func(rel string) string {
		b, err := os.ReadFile(filepath.Join(root, rel)) //nolint:gosec // test file
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(b)
	}

	assertContains(t, "models/widgets.go", read("models/widgets.go"), []string{"type Widget struct{}"}, []string{"int64"})
	assertContains(t, "operations.go", read(filepath.Join(layout.FeaturesDir, "widgets", "operations.go")),
		[]string{"type Deps struct {\n\tDB *sqlc.DB\n}", `"example.com/shop/internal/sqlc"`}, []string{"ports", "Repo"})
	assertContains(t, "operations_test.go", read(filepath.Join(layout.FeaturesDir, "widgets", "operations_test.go")),
		[]string{"package widgets_test", "widgets.New(widgets.Deps{DB: db})", "testdb.Postgres(t"}, []string{"fake", "ports"})
	assertContains(t, "001_create_widgets.sql", read(filepath.Join(layout.MigrationsDir, "001_create_widgets.sql")),
		[]string{"-- +goose Up", "-- +goose Down"},
		[]string{"bigserial", "CREATE TABLE"})
	// An example at column 1, commented out: no query is declared yet.
	assertContains(t, "queries/widgets.sql", read(filepath.Join(layout.QueriesDir, "widgets.sql")),
		append([]string{"-- -- name: GetWidget :one", "WHERE id = @id;", "column 1"}, wantHeader...),
		[]string{"\n-- name:"})
}

func assertContains(t *testing.T, name, body string, want, forbid []string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("%s lacks %q:\n%s", name, w, body)
		}
	}
	for _, f := range forbid {
		if strings.Contains(body, f) {
			t.Errorf("%s should not contain %q:\n%s", name, f, body)
		}
	}
}
