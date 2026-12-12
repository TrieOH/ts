package layout

import (
	"os"
	"path/filepath"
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
