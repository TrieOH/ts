package gen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TrieOH/ts/internal/layout"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	err := os.MkdirAll(filepath.Dir(path), 0o750)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(path, []byte(content), 0o600)
	if err != nil {
		t.Fatal(err)
	}
}

func TestQueriesSkipsWithoutDB(t *testing.T) {
	err := queries(t.Context(), t.TempDir())
	if err != nil {
		t.Fatalf("no db/: want nothing to do, got %v", err)
	}
}

func TestQueriesNeedsConfig(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "db", "migrations", "001_init.sql"), "")
	err := queries(t.Context(), root)
	if err == nil || !strings.Contains(err.Error(), layout.SQLCFile) {
		t.Fatalf("db/ without %s: want an error naming it, got %v", layout.SQLCFile, err)
	}
}

func TestRequireRuntimeKeepsTheBackendsVersion(t *testing.T) {
	root := t.TempDir()
	goMod := "module example.com/b\n\ngo 1.27\n\nrequire " + oapiRuntimeModule + " v1.0.0\n"
	write(t, filepath.Join(root, "go.mod"), goMod)
	err := requireRuntime(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(root, "go.mod")) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != goMod {
		t.Errorf("go.mod changed:\n%s", got)
	}
}
