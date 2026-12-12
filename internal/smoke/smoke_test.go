//go:build smoke

// Package smoke is the scaffold smoke test (ADR-0025): it copies a fixture
// Backend into a temp dir, runs the `ts add` scaffolders on it, then
// `ts gen`, `go build`, `go vet` and `go test`. Everything a scaffolder
// writes must pass them the moment it is written.
//
// It is slow and needs sqlc on PATH and the Go module cache (or the
// network), so it sits behind a build tag: `just ts-smoke`.
//
// Debugging: -v logs every command with its output, and TS_SMOKE_KEEP=1
// keeps the work folder (its path is logged) to poke at after a failure.
package smoke

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"
)

func TestScaffold(t *testing.T) {
	_, err := exec.LookPath("sqlc")
	if err != nil {
		t.Fatal("the smoke test needs sqlc on PATH")
	}
	work := t.TempDir()
	if os.Getenv("TS_SMOKE_KEEP") != "" {
		work, err = os.MkdirTemp("", "ts-smoke-") //nolint:usetesting // kept on purpose, unlike t.TempDir
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("work folder (kept): %s", work)
	}
	tsBin := filepath.Join(work, "bin", "ts")
	run(t, ".", "go", "build", "-o", tsBin, "../../cmd/ts")

	copyDir(t, "testdata", filepath.Join(work, "api"))
	backend := filepath.Join(work, "api", "shopd")
	writeGoMod(t, backend)

	ts := func(args ...string) string { return run(t, backend, tsBin, args...) }
	migration := strings.TrimPrefix(ts("add", "migration", "widgets"), "wrote ")
	write(t, filepath.Join(backend, strings.TrimSpace(migration)), `-- +goose Up
CREATE TABLE widgets (
    id   bigserial PRIMARY KEY,
    name text NOT NULL,
    CONSTRAINT uniq_widget_name UNIQUE (name)
);

-- +goose Down
DROP TABLE widgets;
`)
	ts("add", "problem", "widget-name-taken", "--status", "409", "--constraint", "uniq_widget_name",
		"--detail", "a widget with this name already exists; choose a different name")
	ts("add", "problem", "gadget-sold-out", "--feature", "gadgets", "--status", "409",
		"--detail", "this gadget is sold out")
	ts("add", "problem", "not-found", "--shared", "--error", "ErrWidgetNotFound", "--detail", "widget not found")

	run(t, backend, "go", "mod", "tidy", "-e")
	ts("add", "route", "gadgets", "POST", "/gadgets", "--body", "Gadget", "--response", "Gadget")
	ts("add", "route", "gadgets", "DELETE", "/gadgets/{gadget_id}")
	ts("add", "feature", "widgets")
	ts("add", "route", "widgets", "POST", "/widgets", "--response", "Widget")
	ts("add", "route", "widgets", "GET", "/widgets/{widget_id}", "--response", "Widget")
	ts("gen")
	// A stub answers 501 through the generated mapper.
	write(t, filepath.Join(backend, "internal", "app", "stub_test.go"), `package app

import (
	"testing"

	"Shopd/internal/features/widgets"
	"Shopd/internal/problems"
)

func TestStubAnswers501(t *testing.T) {
	_, err := widgets.New(widgets.Deps{}).GetWidget(t.Context(), "1")
	if p := problems.Mapper(nil)(err); p == nil || p.Status != 501 {
		t.Fatalf("a stub's error maps to %+v, want a 501", p)
	}
}
`)
	run(t, backend, "go", "mod", "tidy")
	run(t, backend, "go", "build", "./...")
	run(t, backend, "go", "vet", "./...")
	run(t, backend, "go", "test", "./...")

	ops := read(t, filepath.Join(backend, "internal", "features", "gadgets", "operations.go"))
	for _, want := range []string{
		"func (o *Operations) CreateGadget(ctx context.Context, body models.Gadget) (*models.Gadget, error) {",
		"func (o *Operations) DeleteGadget(ctx context.Context, gadgetId string) error {",
	} {
		if !strings.Contains(ops, want) {
			t.Errorf("operations.go lacks %q:\n%s", want, ops)
		}
	}
	widgetOps := read(t, filepath.Join(backend, "internal", "features", "widgets", "operations.go"))
	if want := "func (o *Operations) CreateWidget(ctx context.Context) (*models.Widget, error) {"; !strings.Contains(widgetOps, want) {
		t.Errorf("widgets/operations.go lacks %q:\n%s", want, widgetOps)
	}
	handlers := read(t, filepath.Join(backend, "internal", "features", "gadgets", "handlers.gen.go"))
	for _, want := range []string{"func (h *Handlers) CreateGadget(", "func (h *Handlers) DeleteGadget("} {
		if !strings.Contains(handlers, want) {
			t.Errorf("handlers.gen.go lacks %s", want)
		}
	}

	build := read(t, filepath.Join(backend, "internal", "app", "build.go"))
	wired := "\t\tgadgets.NewHandlers(gadgets.New(gadgets.Deps{Gadgets: gadgetsRepo})),\n\t\twidgets.NewHandlers(widgets.New(widgets.Deps{Widgets: widgets.NewRepo(q)})),\n\t)"
	if !strings.Contains(build, wired) || !strings.Contains(build, `"Shopd/internal/features/widgets"`) {
		t.Errorf("build.go doesn't pass widgets to newServer after gadgets:\n%s", build)
	}

	gen := read(t, filepath.Join(backend, "errs", "errs.gen.go"))
	for _, want := range []string{"ErrWidgetNameTaken", "ErrGadgetSoldOut", "ErrWidgetNotFound"} {
		if !strings.Contains(gen, want) {
			t.Errorf("errs.gen.go lacks %s", want)
		}
	}
}

// writeGoMod turns the fixture's go.mod.tmpl into its go.mod: the kit from
// this checkout, with the kit's own replaces (which a dependency's go.mod
// can't pass on) made absolute.
func writeGoMod(t *testing.T, backend string) {
	t.Helper()
	kit, err := filepath.Abs("../../kit")
	if err != nil {
		t.Fatal(err)
	}
	kitMod, err := modfile.Parse("go.mod", []byte(read(t, filepath.Join(kit, "go.mod"))), nil)
	if err != nil {
		t.Fatal(err)
	}
	var mod strings.Builder
	mod.WriteString(read(t, filepath.Join(backend, "go.mod.tmpl")))
	mod.WriteString("\nreplace github.com/TrieOH/ts/kit => " + kit + "\n")
	for _, r := range kitMod.Replace {
		to := r.New.Path
		if modfile.IsDirectoryPath(to) && !filepath.IsAbs(to) {
			to = filepath.Join(kit, to)
		}
		mod.WriteString("\nreplace " + r.Old.Path + " => " + to + "\n")
	}
	write(t, filepath.Join(backend, "go.mod"), mod.String())
	err = os.Remove(filepath.Join(backend, "go.mod.tmpl"))
	if err != nil {
		t.Fatal(err)
	}
}

// run runs name in dir as the fixture would be built outside any
// workspace, and returns its output; the test fails with it on error.
func run(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), name, args...) //nolint:gosec // the test's own commands
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod")
	out, err := cmd.CombinedOutput()
	line := filepath.Base(name) + " " + strings.Join(args, " ")
	if err != nil {
		t.Fatalf("%s in %s: %v\n%s", line, dir, err, out)
	}
	if testing.Verbose() {
		t.Logf("$ %s\n%s", line, out)
	}
	return string(out)
}

func copyDir(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(to, rel), 0o750)
		}
		data, err := os.ReadFile(path) //nolint:gosec // the fixture under testdata
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(to, rel), data, 0o600) //nolint:gosec // into the test's temp dir
	})
	if err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // the test's own files
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func write(t *testing.T, path, content string) {
	t.Helper()
	err := os.WriteFile(path, []byte(content), 0o600)
	if err != nil {
		t.Fatal(err)
	}
}
