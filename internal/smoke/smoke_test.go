//go:build smoke

// Package smoke is the scaffold smoke test (ADR-0025): in a temp Go
// workspace that uses this checkout's kit, it makes Backends with
// `ts new backend`, runs the `ts add` scaffolders on them, then `ts gen`,
// `go build`, `go vet` and `go test`; and it makes a repo with
// `ts new app` and works in it through its justfile. Everything a scaffolder writes must
// pass them the moment it is written, for every combination of parts.
//
// It is slow and needs sqlc on PATH and the Go module cache (or the
// network), so it sits behind a build tag: `just ts-smoke`.
//
// Debugging: -v logs every command with its output, and TS_SMOKE_KEEP=1
// keeps the work folders (their paths are logged) to poke at after a
// failure.
package smoke

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/imports"

	"github.com/TrieOH/ts/internal/scaffold"
)

var smokeStateDir string

func TestSmoke(t *testing.T) {
	_, err := exec.LookPath("sqlc")
	if err != nil {
		t.Fatal("the smoke test needs sqlc on PATH")
	}
	smokeStateDir = t.TempDir()
	tsBin := filepath.Join(workDir(t), "ts")
	run(t, ".", "go", "build", "-o", tsBin, "../../cmd/ts")

	t.Run("scaffold", func(t *testing.T) {
		t.Parallel()
		scaffoldAll(t, tsBin)
	})
	t.Run("app", func(t *testing.T) {
		t.Parallel()
		newApp(t, tsBin)
	})
	t.Run("outside-test-run", func(t *testing.T) {
		t.Parallel()
		outsideTestRun(t, tsBin)
	})

	// Every part off, every part on, and each part alone.
	combos := map[string][]string{"none": nil, "all": scaffold.PartNames}
	for _, p := range scaffold.PartNames {
		combos[p] = []string{p}
	}
	for name, parts := range combos {
		t.Run("parts/"+name, func(t *testing.T) {
			t.Parallel()
			newWithParts(t, tsBin, "svc"+name, parts)
		})
	}

	// ts add <part> leaves a Backend as ts new backend would have made it:
	// added alone to a bare one, and added last to one with every other.
	for _, p := range scaffold.PartNames {
		t.Run("add/"+p+"/alone", func(t *testing.T) {
			t.Parallel()
			addPart(t, tsBin, p, nil, []string{p}, nil)
		})
		var others []string
		for _, q := range scaffold.PartNames {
			if q != p {
				others = append(others, q)
			}
		}
		t.Run("add/"+p+"/last", func(t *testing.T) {
			t.Parallel()
			// The Worker's config and .example.env's block order are the
			// known differences: ts prints the Worker's lines instead.
			addPart(t, tsBin, p, others, scaffold.PartNames, []string{".example.env", "cloudflare/wrangler.jsonc", "cloudflare/src/index.ts"})
		})
	}
}

// addPart makes a Backend with parts, adds part, checks it, and compares it
// with one made with want, file by file (skipping the generated ones and
// skip).
func addPart(t *testing.T, tsBin, part string, parts, want []string, skip []string) {
	t.Helper()
	newBackend := func(parts []string) string {
		work := workspace(t)
		args := make([]string, 0, 4+len(parts))
		args = append(args, "new", "backend", "api/shopd", "-y")
		for _, p := range parts {
			args = append(args, "--"+p)
		}
		run(t, work, tsBin, args...)
		return work
	}
	got, ref := newBackend(parts), newBackend(want)
	backend := filepath.Join(got, "api", "shopd")
	run(t, backend, tsBin, "add", part, "-y")
	check(t, backend)
	gotFiles, refFiles := sources(t, got), sources(t, ref)
	for rel, refSrc := range refFiles {
		if slices.Contains(skip, strings.TrimPrefix(rel, "api/shopd/")) {
			continue
		}
		gotSrc, ok := gotFiles[rel]
		switch {
		case !ok:
			t.Errorf("ts add %s didn't write %s", part, rel)
		case gotSrc != refSrc:
			t.Errorf("ts add %s: %s differs from ts new backend's:\n--- add\n%s\n--- new\n%s", part, rel, gotSrc, refSrc)
		}
	}
	for rel := range gotFiles {
		if _, ok := refFiles[rel]; !ok {
			t.Errorf("ts add %s wrote %s, which ts new backend doesn't", part, rel)
		}
	}
}

// sources reads the hand-written files of a workspace's api/ folder (what
// ts writes once), keyed by their path in the workspace.
func sources(t *testing.T, work string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(filepath.Join(work, "api"), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if name == "gen" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if name == "go.sum" || strings.Contains(name, ".gen.") || name == "routes.ts" {
			return nil
		}
		rel, err := filepath.Rel(work, p)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = read(t, p)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// scaffoldAll makes a Backend with problems and db, the parts the
// scaffolders edit, and runs every scaffolder on it.
func scaffoldAll(t *testing.T, tsBin string) {
	t.Helper()
	work := workspace(t)
	run(t, work, tsBin, "new", "backend", "api/shopd", "--problems", "--db", "-y")
	backend := filepath.Join(work, "api", "shopd")
	ts := func(args ...string) { run(t, backend, tsBin, append(args, "-y")...) }

	ts("add", "feature", "widgets")
	// ts gen parses the migrations with sqlc, so the table comes first.
	write(t, filepath.Join(backend, "db", "migrations", "001_create_widgets.sql"), `-- +goose Up
CREATE TABLE widgets (id UUID PRIMARY KEY DEFAULT gen_random_uuid());

-- +goose Down
DROP TABLE widgets;
`)
	ts("add", "migration", "widget_names")
	migrations, err := filepath.Glob(filepath.Join(backend, "db", "migrations", "*_widget_names.sql"))
	if err != nil || len(migrations) != 1 {
		t.Fatalf("ts add migration wrote %v (%v)", migrations, err)
	}
	write(t, migrations[0], `-- +goose Up
ALTER TABLE widgets ADD COLUMN name text NOT NULL;
ALTER TABLE widgets ADD CONSTRAINT uniq_widget_name UNIQUE (name);

-- +goose Down
ALTER TABLE widgets DROP COLUMN name;
`)
	ts("add", "problem", "widget-name-taken", "--status", "409", "--constraint", "uniq_widget_name",
		"--detail", "a widget with this name already exists; choose a different name")
	ts("add", "feature", "gadgets")
	ts("add", "problem", "gadget-sold-out", "--feature", "gadgets", "--status", "409",
		"--detail", "this gadget is sold out")
	ts("add", "route", "gadgets", "POST", "/gadgets", "--body", "Gadget", "--response", "Gadget")
	ts("add", "route", "gadgets", "DELETE", "/gadgets/{gadget_id}")
	ts("add", "route", "widgets", "POST", "/widgets", "--body", "none", "--response", "Widget")
	ts("add", "route", "widgets", "GET", "/widgets/{widget_id}", "--response", "Widget")
	ts("gen")
	// A stub answers 501 through the generated mapper.
	write(t, filepath.Join(backend, "internal", "app", "stub_test.go"), `package app

import (
	"testing"
	"uuid"

	"shopd/gen/problems"
	"shopd/internal/features/widgets"
)

func TestStubAnswers501(t *testing.T) {
	_, err := widgets.New(widgets.Deps{}).GetWidget(t.Context(), uuid.UUID{})
	if p := problems.Mapper(nil)(err); p == nil || p.Status != 501 {
		t.Fatalf("a stub's error maps to %+v, want a 501", p)
	}
}
`)
	check(t, backend)
	// The go.mod builds outside the workspace too.
	runEnv(t, backend, []string{"GOWORK=off", "GOFLAGS=-mod=mod"}, "go", "build", "./...")

	ops := read(t, filepath.Join(backend, "internal", "features", "gadgets", "operations.go"))
	for _, want := range []string{
		"func (o *Operations) CreateGadget(ctx context.Context, body models.Gadget) (*models.Gadget, error) { //nolint:revive // a stub until written",
		"func (o *Operations) DeleteGadget(ctx context.Context, gadgetID uuid.UUID) error { //nolint:revive // a stub until written",
	} {
		if !strings.Contains(ops, want) {
			t.Errorf("operations.go lacks %q:\n%s", want, ops)
		}
	}
	widgetOps := read(t, filepath.Join(backend, "internal", "features", "widgets", "operations.go"))
	if want := "func (o *Operations) CreateWidget(ctx context.Context) (*models.Widget, error) { //nolint:revive // a stub until written"; !strings.Contains(widgetOps, want) {
		t.Errorf("widgets/operations.go lacks %q:\n%s", want, widgetOps)
	}
	handlers := read(t, filepath.Join(backend, "gen", "server", "handlers_gadgets.gen.go"))
	for _, want := range []string{"func (h *gadgetsHandlers) CreateGadget(", "func (h *gadgetsHandlers) DeleteGadget("} {
		if !strings.Contains(handlers, want) {
			t.Errorf("handlers_gadgets.gen.go lacks %s", want)
		}
	}

	build := read(t, filepath.Join(backend, "internal", "app", "build.go"))
	wired := "\tqueries := db.NewDB(d.DB)\n\tsrv := server.New(\n\t\tgadgets.New(gadgets.Deps{DB: queries}),\n\t\twidgets.New(widgets.Deps{DB: queries}),\n\t)"
	if !strings.Contains(build, wired) || !strings.Contains(build, `"shopd/internal/features/widgets"`) {
		t.Errorf("build.go doesn't pass gadgets and widgets to server.New:\n%s", build)
	}

	gen := read(t, filepath.Join(backend, "gen", "errs", "errs.gen.go"))
	for _, want := range []string{"ErrWidgetNameTaken", "ErrGadgetSoldOut", "ErrWidgetNotFound", "ErrGadgetNotFound"} {
		if !strings.Contains(gen, want) {
			t.Errorf("errs.gen.go lacks %s", want)
		}
	}
}

// newApp makes a repo with ts new app, then works in it with ts and its
// justfile, as its README says to.
func newApp(t *testing.T, tsBin string) {
	t.Helper()
	kit, err := filepath.Abs("../../kit")
	if err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(workDir(t), "shop")
	run(t, ".", tsBin, "new", "app", app, "--kit", kit, "--backend", "shopd", "--problems", "--db", "-y")
	backend := filepath.Join(app, "api", "shopd")
	check(t, backend)
	for _, p := range []string{".git", "justfile", "README.md", ".gitignore", "api/problems.yml"} {
		_, err := os.Stat(filepath.Join(app, p))
		if err != nil {
			t.Errorf("ts new app didn't make %s: %v", p, err)
		}
	}
	for _, p := range []string{"compose.yml", "tools.versions"} {
		_, err := os.Stat(filepath.Join(app, p))
		if err != nil {
			t.Errorf("ts new app didn't make %s: %v", p, err)
		}
	}
	// The pinned ts runs from the backend and from the app root.
	run(t, backend, "go", "tool", "ts", "gen", ".")
	_, err = exec.LookPath("just")
	if err != nil {
		t.Log("no just on PATH; skipping the justfile")
		return
	}
	run(t, backend, tsBin, "add", "feature", "widgets", "-y")
	run(t, backend, tsBin, "add", "route", "widgets", "GET", "/widgets/{widget_id}", "--response", "Widget", "-y")
	detail := "this widget is sold out; pick another"
	run(t, backend, tsBin, "add", "problem", "widget-sold-out", "--feature", "widgets", "--status", "409", "--detail", detail, "-y")
	if spec := read(t, filepath.Join(backend, "internal", "features", "widgets", "spec.yml")); !strings.Contains(spec, detail) {
		t.Errorf("the detail didn't reach ts whole:\n%s", spec)
	}
	run(t, app, tsBin, "new", "backend", "billing", "-y")
	run(t, app, "just", "gen")
	run(t, app, "just", "gen", "billing")
	run(t, app, "just", "tidy")
	out := run(t, app, "just", "test")
	if !strings.Contains(out, "shopd/internal/features/widgets") {
		t.Errorf("just test didn't test the widgets feature:\n%s", out)
	}
	run(t, app, "just", "check", "shopd")
	if compose := read(t, filepath.Join(app, "compose.yml")); !strings.Contains(compose, "  shopd-db:") || !strings.Contains(compose, "  billing:") {
		t.Errorf("compose.yml lacks a backend or its database:\n%s", compose)
	}
}

// outsideTestRun replays the first outside test run (TRI-227), a todo API
// built by someone new to ts: from an empty folder to routes that call
// their queries, with ts doing the mechanical parts and saying what's left.
func outsideTestRun(t *testing.T, tsBin string) {
	t.Helper()
	env := []string{"XDG_STATE_HOME=" + t.TempDir()}
	ts := func(dir string, args ...string) string { return runEnv(t, dir, env, tsBin, args...) }
	tsFails := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), tsBin, args...) //nolint:gosec // the test's own binary
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("ts %s in %s: want a failure\n%s", strings.Join(args, " "), dir, out)
		}
		return string(out)
	}
	wants := func(what, out string, subs ...string) {
		t.Helper()
		for _, s := range subs {
			if !strings.Contains(out, s) {
				t.Errorf("%s lacks %q:\n%s", what, s, out)
			}
		}
	}

	// He started with a backend in an empty folder: ts points at new app.
	work := workDir(t)
	wants("ts new backend outside an app", tsFails(work, "new", "backend", ".", "--name", "todo", "-y"), "run ts new app first")
	kit, err := filepath.Abs("../../kit")
	if err != nil {
		t.Fatal(err)
	}
	ts(work, "new", "app", "todooooo", "--backend", "todo", "--problems", "--db", "--kit", kit, "-y")
	app := filepath.Join(work, "todooooo")
	backend := filepath.Join(app, "api", "todo")
	at := func(rel string) string { return filepath.Join(backend, rel) }

	// A broken migration fails ts gen while there are no queries yet.
	ts(backend, "add", "feature", "todos", "-y")
	write(t, at("db/migrations/001_create_todos.sql"), "-- +goose Up\nCREATE TABLE todos (id UUID PRIMARY KEY,, title TEXT);\n-- +goose Down\nDROP TABLE todos;\n")
	wants("ts gen with a broken migration", tsFails(backend, "gen"), "db/migrations/001_create_todos.sql")
	write(t, at("db/migrations/001_create_todos.sql"), `-- +goose Up
CREATE TABLE todos (
    id         UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    title      TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT todos_title_unique UNIQUE (title)
);

-- +goose Down
DROP TABLE todos;
`)
	write(t, at("models/todos.go"), `package models

import (
	"time"
	"uuid"
)

// Todo is one todo.
type Todo struct {
	ID        uuid.UUID `+"`json:\"id\"`"+`
	Title     string    `+"`json:\"title\"`"+`
	CreatedAt time.Time `+"`json:\"created_at\"`"+`
}
`)

	// An indented annotation is named, file and line.
	queries := read(t, at("db/queries/todos.sql"))
	write(t, at("db/queries/todos.sql"), queries+"\n  -- name: GetTodo :one\nSELECT * FROM todos WHERE id = @id;\n")
	wants("ts gen with an indented annotation", tsFails(backend, "gen"), "db/queries/todos.sql:10", "column 1")
	write(t, at("db/queries/todos.sql"), queries)

	// Routes with their queries: ts says they answer 501 until written.
	wants("ts add route", ts(backend, "add", "route", "todos", "GET", "/todos", "--response", "Todo", "--list", "--add-query", "-y"), "GET /todos answers 501 Not Implemented until you write it")
	ts(backend, "add", "route", "todos", "POST", "/todos", "--body", "Todo", "--response", "Todo", "--status", "201", "--add-query", "-y")
	wants("ts gen with a constraint no problem lists", tsFails(backend, "gen"), "todos_title_unique (unique on todos, 001_create_todos.sql)")
	wants("ts status", ts(backend, "status"), "todos_title_unique has no problem")
	ts(backend, "add", "problem", "todo-title-taken", "--feature", "todos", "--status", "409", "--constraint", "todos_title_unique",
		"--detail", "a todo with this title already exists; choose another", "-y")
	wants("ts gen", ts(backend, "gen"), "2 operations still answer 501")
	write(t, at("db/queries/todos.sql"), strings.Replace(read(t, at("db/queries/todos.sql")), "INSERT INTO todos DEFAULT VALUES", "INSERT INTO todos (title) VALUES (@title)", 1))

	// ts gen --fix wires the operations to the queries, and x-problems follows.
	ts(backend, "gen", "--fix", "-y")
	ops := read(t, at("internal/features/todos/operations.go"))
	wants("operations.go", ops, "return o.DB.ListTodos(ctx)", "return o.DB.CreateTodo(ctx, body.Title)")
	wants("db.gen.go", read(t, at("gen/db/db.gen.go")), "func (d *DB) CreateTodo(ctx context.Context, title string) (*models.Todo, error)", "errs.ErrTodoNotFound")
	if spec := read(t, at("internal/features/todos/spec.yml")); strings.Contains(spec, "not-implemented") {
		t.Errorf("x-problems still lists not-implemented:\n%s", spec)
	}
	ts(backend, "clean", "-y")
	if strings.Contains(read(t, at("internal/features/todos/operations.go")), "a stub") {
		t.Error("ts clean left a stub marker")
	}

	// What's left: the .env.
	status := ts(backend, "status")
	wants("ts status", status, ".env is missing")
	if strings.Contains(status, "answers 501") {
		t.Errorf("ts status still lists a stub:\n%s", status)
	}

	// The help he looked for, and the log of what ts asked.
	wants("ts help route", ts(backend, "help", "route"), "Routes")
	wants("ts add help", ts(backend, "add", "help"), "ts add route")
	wants("ts log", ts(backend, "log", "-n", "20"), "rOp = createTodo", "== plan (confirmed)")
	check(t, backend)
}

// newWithParts makes a Backend with the parts named, checks it as made,
// then adds a feature with a route and checks it again.
func newWithParts(t *testing.T, tsBin, name string, parts []string) {
	t.Helper()
	work := workspace(t)
	args := make([]string, 0, 4+len(parts))
	args = append(args, "new", "backend", "api/"+name)
	for _, p := range parts {
		args = append(args, "--"+p)
	}
	run(t, work, tsBin, append(args, "-y")...)
	backend := filepath.Join(work, "api", name)
	check(t, backend)

	run(t, backend, tsBin, "add", "feature", "items", "-y")
	run(t, backend, tsBin, "add", "route", "items", "GET", "/items/{item_id}", "--response", "Item", "-y")
	check(t, backend)
	if slices.Contains(parts, "jobs") {
		run(t, backend, tsBin, "add", "job", "items", "sweep", "--daily")
		run(t, backend, tsBin, "add", "job", "items", "item.tell", "--with", "item_id:uuid", "--give-up", "forget")
		check(t, backend)
		listed := run(t, backend, tsBin, "jobs")
		for _, want := range []string{"items.sweep", "daily", "item.tell", "when queued"} {
			if !strings.Contains(listed, want) {
				t.Errorf("ts jobs lacks %q:\n%s", want, listed)
			}
		}
		if queue := read(t, filepath.Join(backend, "gen", "jobs", "jobs.gen.go")); !strings.Contains(queue, "ItemTell(ctx context.Context, itemID uuid.UUID,") {
			t.Errorf("gen/jobs lacks the call for item.tell:\n%s", queue)
		}
	}

	gomod := read(t, filepath.Join(work, "go.work"))
	if !strings.Contains(gomod, "./api/"+name) {
		t.Errorf("go.work doesn't use the new Backend:\n%s", gomod)
	}
}

// check runs what every Backend must pass. The go.mod must already be
// tidy (CI's tidy drift step) and every hand-owned file goimports-clean
// (lint), as the scaffolders left them.
func check(t *testing.T, backend string) {
	t.Helper()
	run(t, backend, "go", "mod", "tidy", "-diff")
	goimportsClean(t, backend)
	run(t, backend, "go", "build", "./...")
	run(t, backend, "go", "vet", "./...")
	run(t, backend, "go", "test", "./...")
}

// goimportsClean fails for each Go file under dir that goimports would
// change, generated ones aside (lint skips them).
func goimportsClean(t *testing.T, dir string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") {
			return err
		}
		src := read(t, p)
		if strings.Contains(src, "// Code generated ") {
			return nil
		}
		out, err := imports.Process(p, []byte(src), nil)
		if err != nil {
			return err
		}
		if string(out) != src {
			t.Errorf("%s isn't goimports-clean:\n%s", p, src)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// workspace makes a work folder holding a go.work that uses this
// checkout's kit, as a repo made by ts new app would.
func workspace(t *testing.T) string {
	t.Helper()
	work := workDir(t)
	kit, err := filepath.Abs("../../kit")
	if err != nil {
		t.Fatal(err)
	}
	err = os.MkdirAll(filepath.Join(work, "api"), 0o750)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(work, "go.work"), "go 1.27.5\n\nuse "+kit+"\n")
	// A go.work and a justfile make an app, where backends go.
	write(t, filepath.Join(work, "justfile"), "default:\n    @just --list\n")
	return work
}

func workDir(t *testing.T) string {
	t.Helper()
	if os.Getenv("TS_SMOKE_KEEP") == "" {
		return t.TempDir()
	}
	work, err := os.MkdirTemp("", "ts-smoke-") //nolint:usetesting // kept on purpose, unlike t.TempDir
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("work folder (kept): %s", work)
	return work
}

// run runs name in dir and returns its output; the test fails with it on
// error.
func run(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	return runEnv(t, dir, nil, name, args...)
}

func runEnv(t *testing.T, dir string, env []string, name string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), name, args...) //nolint:gosec // the test's own commands
	cmd.Dir = dir
	cmd.Env = os.Environ()
	if smokeStateDir != "" {
		cmd.Env = append(cmd.Env, "XDG_STATE_HOME="+smokeStateDir)
	}
	cmd.Env = append(cmd.Env, env...)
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
