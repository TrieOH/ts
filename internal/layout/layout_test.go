package layout

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	err := os.MkdirAll(filepath.Dir(path), 0o750)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(path, []byte(body), 0o600)
	if err != nil {
		t.Fatal(err)
	}
}

func TestFindRootWalksUp(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, SpecFile), "openapi: 3.1.0\n")
	deep := filepath.Join(root, FeaturesDir, "widgets")
	err := os.MkdirAll(deep, 0o750)
	if err != nil {
		t.Fatal(err)
	}

	got, err := FindRoot(deep)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := filepath.EvalSymlinks(root)
	gotReal, _ := filepath.EvalSymlinks(got)
	if gotReal != want {
		t.Errorf("FindRoot = %s, want %s", got, root)
	}
}

func TestFindRootOutsideABackend(t *testing.T) {
	_, err := FindRoot(t.TempDir())
	if err == nil {
		t.Fatal("FindRoot found a Backend in an empty dir")
	}
}

func TestModule(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "go.mod"), "// comment\nmodule Informd\n\ngo 1.27\n")
	got, err := Module(root)
	if err != nil || got != "Informd" {
		t.Errorf("Module = %q, %v; want Informd", got, err)
	}

	write(t, filepath.Join(root, "go.mod"), "go 1.27\n")
	_, err = Module(root)
	if err == nil {
		t.Error("Module accepted a go.mod without a module line")
	}
}

func TestPartsFollowFiles(t *testing.T) {
	root := t.TempDir()
	for name, has := range map[string]func(string) (bool, error){"problems": HasProblems, "db": HasDB, "cloudflare": HasCloudflare} {
		on, err := has(root)
		if err != nil || on {
			t.Errorf("%s on in an empty Backend (%v)", name, err)
		}
	}
	write(t, filepath.Join(root, ProblemsFile), "components: {}\n")
	write(t, filepath.Join(root, DBDir, "migrations", "001_init.sql"), "")
	write(t, filepath.Join(root, CloudflareDir, "wrangler.jsonc"), "{}")
	for name, has := range map[string]func(string) (bool, error){"problems": HasProblems, "db": HasDB, "cloudflare": HasCloudflare} {
		on, err := has(root)
		if err != nil || !on {
			t.Errorf("%s off with its file present (%v)", name, err)
		}
	}
}

func TestFindBackends(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "api", "a", SpecFile), "")
	write(t, filepath.Join(root, "api", "b", SpecFile), "")
	write(t, filepath.Join(root, "api", "b", "nested", SpecFile), "") // inside a Backend: not another one
	write(t, filepath.Join(root, "front", "node_modules", "x", SpecFile), "")
	write(t, filepath.Join(root, ".hidden", SpecFile), "")

	got, err := FindBackends(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(root, "api", "a"), filepath.Join(root, "api", "b")}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("FindBackends = %v, want %v", got, want)
	}
}

func TestName(t *testing.T) {
	// Single cmd/<name> wins over folder basename (standalone --name).
	root := filepath.Join(t.TempDir(), "poly1")
	write(t, filepath.Join(root, "cmd", "invoices", "main.go"), "package main\n")
	if got := Name(root); got != "invoices" {
		t.Errorf("Name(%s) = %q, want invoices", root, got)
	}

	// Multiple cmds: prefers the one matching folder basename.
	multi := filepath.Join(t.TempDir(), "orders")
	write(t, filepath.Join(multi, "cmd", "orders", "main.go"), "package main\n")
	write(t, filepath.Join(multi, "cmd", "migrate", "main.go"), "package main\n")
	if got := Name(multi); got != "orders" {
		t.Errorf("Name(%s) = %q, want orders", multi, got)
	}

	// No cmd/ falls back to folder basename.
	plain := filepath.Join(t.TempDir(), "billing")
	write(t, filepath.Join(plain, SpecFile), "")
	if got := Name(plain); got != "billing" {
		t.Errorf("Name(%s) = %q, want billing", plain, got)
	}
}

func TestFindSharedProblems(t *testing.T) {
	ws := t.TempDir()
	write(t, filepath.Join(ws, "go.work"), "go 1.27\n")
	apiShared := filepath.Join(ws, "api", ProblemsFile)
	write(t, apiShared, "components: {}\n")

	// Backend at api/billing finds ../problems.yml (api/problems.yml).
	billing := filepath.Join(ws, "api", "billing")
	write(t, filepath.Join(billing, SpecFile), "")
	got, ok, err := FindSharedProblems(billing)
	if err != nil || !ok || got != apiShared {
		t.Errorf("FindSharedProblems(api/billing) = (%q, %v, %v), want %q", got, ok, err, apiShared)
	}

	// Backend at custom path services/orders falls back to <ws>/api/problems.yml.
	orders := filepath.Join(ws, "services", "orders")
	write(t, filepath.Join(orders, SpecFile), "")
	got, ok, err = FindSharedProblems(orders)
	if err != nil || !ok || got != apiShared {
		t.Errorf("FindSharedProblems(services/orders) = (%q, %v, %v), want %q", got, ok, err, apiShared)
	}

	// Backend at workspace root does not treat its own problems.yml as shared.
	rootWS := t.TempDir()
	write(t, filepath.Join(rootWS, "go.work"), "go 1.27\n")
	write(t, filepath.Join(rootWS, ProblemsFile), "components: {}\n")
	got, ok, err = FindSharedProblems(rootWS)
	if err != nil || ok {
		t.Errorf("FindSharedProblems(rootWS) = (%q, %v, %v), want not found", got, ok, err)
	}
}

// What a ts from before GenDir left on disk goes, and nothing written by hand.
func TestRemoveOld(t *testing.T) {
	root := t.TempDir()
	const generated = "// Code generated by ts gen. DO NOT EDIT.\n\npackage x\n"
	old := []string{
		"api-spec.gen.yml", "errs/errs.gen.go", "internal/app/server.gen.go", "internal/features/todos/handlers.gen.go",
		"internal/openapi/types.gen.go", "internal/problems/problems.gen.go", "internal/sqlc/todos.sql.go",
	}
	kept := []string{"errs/payments.go", "internal/app/build.go", "internal/features/todos/handlers.go", "internal/sqlc/mine.go", ErrsGoFile}
	for _, f := range old {
		write(t, filepath.Join(root, f), generated)
	}
	for _, f := range kept {
		write(t, filepath.Join(root, f), "package x\n")
	}
	removed, err := RemoveOld(root)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(removed)
	if !slices.Equal(removed, old) {
		t.Errorf("removed %v, want %v", removed, old)
	}
	for _, f := range kept {
		_, err := os.Stat(filepath.Join(root, f))
		if err != nil {
			t.Errorf("%s is gone: %v", f, err)
		}
	}
	for _, dir := range []string{"internal/openapi", "internal/problems"} {
		_, err := os.Stat(filepath.Join(root, dir))
		if err == nil {
			t.Errorf("%s is empty and still there", dir)
		}
	}
	again, err := RemoveOld(root)
	if err != nil || len(again) != 0 {
		t.Errorf("a second run removed %v, %v", again, err)
	}
}

func TestAppFile(t *testing.T) {
	const own, run = "package app\n\nfunc New() backend.App {\n\treturn backend.App{\n\t}\n}\n", "package main\n\nfunc main() { backend.Run(backend.App{}) }\n"
	for name, c := range map[string]struct {
		files map[string]string
		want  string
	}{
		"no code yet":         {nil, ""},
		"app.go":              {map[string]string{"internal/app/app.go": own, "cmd/a/main.go": "package main\n"}, "internal/app/app.go"},
		"not a test's":        {map[string]string{"internal/app/x_test.go": own, "cmd/a/main.go": run}, "cmd/a/main.go"},
		"main.go":             {map[string]string{"internal/app/build.go": "package app\n", "cmd/a/main.go": run}, "cmd/a/main.go"},
		"main.go and another": {map[string]string{"cmd/cli/main.go": "package main\n", "cmd/a/main.go": run}, "cmd/a/main.go"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			for rel, src := range c.files {
				write(t, filepath.Join(root, rel), src)
			}
			got, err := AppFile(root)
			if err != nil {
				t.Fatal(err)
			}
			if got != "" {
				got, _ = filepath.Rel(root, got)
			}
			if got != filepath.FromSlash(c.want) {
				t.Errorf("AppFile = %q, want %q", got, c.want)
			}
		})
	}

	root := t.TempDir()
	write(t, filepath.Join(root, "internal", "app", "a.go"), own)
	write(t, filepath.Join(root, "internal", "app", "b.go"), own)
	_, err := AppFile(root)
	if err == nil {
		t.Error("two files with a backend.App: no error")
	}
}
