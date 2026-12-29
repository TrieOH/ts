package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// frontApp is an app with a backend and a front end, shop.
func frontApp(t *testing.T) string {
	t.Helper()
	app := t.TempDir()
	for path, content := range map[string]string{
		"go.work": "go 1.27\n", "justfile": "", "api/shop/api-spec.yml": "openapi: 3.1.0\n",
		"front/shop/package.json":         `{"name": "shop", "dependencies": {"solid-js": "2", "@tanstack/solid-router": "2"}}`,
		"front/shop/src/features/dead.ts": "export const dead = 1;\n",
	} {
		file := filepath.Join(app, filepath.FromSlash(path))
		err := os.MkdirAll(filepath.Dir(file), 0o750)
		if err != nil {
			t.Fatal(err)
		}
		err = os.WriteFile(file, []byte(content), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	return app
}

func TestAddPageCommand(t *testing.T) {
	app := frontApp(t)
	t.Chdir(app)
	err := runCLI([]string{"add", "page", "/orders/:id", "--front", "shop", "-y"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = os.Stat(filepath.Join(app, "front/shop/src/routes/orders/$id/index.tsx"))
	if err != nil {
		t.Error(err)
	}
	t.Chdir(filepath.Join(app, "front", "shop", "src"))
	err = runCLI([]string{"add", "page", "/cart", "--title", "Carrinho", "-y"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ args, want string }{
		{"add page /cart -y", "is a page already"},
		{"add page -y", "missing the page's address"},
		{"add feature x -y", "this is a front end"},
		{"new front x -y", "this is a front end"},
		{"doctor", "to fix"},
	} {
		err := runCLI(strings.Fields(c.args))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("ts %s: got %v, want %q", c.args, err, c.want)
		}
	}
	t.Chdir(filepath.Join(app, "api", "shop"))
	err = runCLI([]string{"add", "page", "/x", "-y"})
	if err == nil || !strings.Contains(err.Error(), "this is a backend") {
		t.Errorf("in a backend: %v", err)
	}
}
