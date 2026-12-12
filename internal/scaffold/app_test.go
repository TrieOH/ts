package scaffold

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeCheckout makes a ts checkout at root/ts: the kit's go.mod and
// cmd/ts, all NewApp looks at; and a lone kit at root/lone/kit.
func fakeCheckout(t *testing.T, root string) string {
	t.Helper()
	files := map[string]string{
		"ts/kit/go.mod":     "module " + KitModule + "\n\ngo 1.27.5\n",
		"ts/cmd/ts/main.go": "package main\n",
		"ts/go.mod":         "module github.com/TrieOH/ts\n",
		"lone/kit/go.mod":   "module " + KitModule + "\n", // a kit with no ts beside it
	}
	for rel, body := range files {
		p := filepath.Join(root, rel)
		err := os.MkdirAll(filepath.Dir(p), 0o750)
		if err != nil {
			t.Fatal(err)
		}
		err = os.WriteFile(p, []byte(body), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(root, "ts", "kit")
}

func TestNewAppWritesAWorkspaceUsingTheKit(t *testing.T) {
	root := t.TempDir()
	kit := fakeCheckout(t, root)
	app := filepath.Join(root, "apps", "shop")
	files, err := NewApp(app, kit, "shopd")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".gitignore", "README.md", "go.work", "justfile"}
	if !slices.Equal(files, want) {
		t.Errorf("wrote %v, want %v", files, want)
	}
	w, err := FindWorkspace(app)
	if err != nil {
		t.Fatal(err)
	}
	if w.Root != app || w.kit != kit {
		t.Errorf("workspace at %s with the kit at %s, want %s and %s", w.Root, w.kit, app, kit)
	}
	for file, wants := range map[string][]string{
		"go.work":    {"go 1.27.5\n", "use ../../ts/kit\n"},
		"justfile":   {`ts_src := "../../ts"`, "`just run shopd`", `-o "{{justfile_directory()}}/.bin/ts" ./cmd/ts`},
		"README.md":  {"# Shop\n", "`api/shopd`", "`../../ts/kit`"},
		".gitignore": {"api/*/internal/openapi/", "/.bin/"},
	} {
		got := read(t, filepath.Join(app, file))
		for _, w := range wants {
			if !strings.Contains(got, w) {
				t.Errorf("%s lacks %q:\n%s", file, w, got)
			}
		}
	}

	_, err = NewApp(app, kit, "shopd")
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("a second app at the same folder: %v", err)
	}
}

func TestNewAppRefuses(t *testing.T) {
	root := t.TempDir()
	kit := fakeCheckout(t, root)
	app := filepath.Join(root, "apps", "shop")
	for name, c := range map[string]struct{ kit, backend, want string }{
		"a backend name that isn't one word": {kit, "shop-api", "one lowercase word"},
		"a folder that isn't the kit":        {filepath.Join(root, "ts"), "shop", "isn't " + KitModule},
		"a kit outside a ts checkout":        {filepath.Join(root, "lone", "kit"), "shop", "isn't inside a ts checkout"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewApp(app, c.kit, c.backend)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want an error with %q", err, c.want)
			}
			if exists(app) {
				t.Error("the app's folder was written")
			}
		})
	}
}

func TestRelPath(t *testing.T) {
	for _, c := range []struct{ from, target, want string }{
		{"/home/me/apps/shop", "/home/me/TheTree/ts/kit", "../../TheTree/ts/kit"},
		{"/home/me/apps/shop", "/home/me/apps/shop/api", "api"},
		{"/tmp/scratch/shop", "/home/me/TheTree/ts/kit", "/home/me/TheTree/ts/kit"},
	} {
		got, err := relPath(filepath.FromSlash(c.from), filepath.FromSlash(c.target))
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("relPath(%s, %s) = %s, want %s", c.from, c.target, got, c.want)
		}
	}
}
