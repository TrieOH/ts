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

func TestNewAppPublishedKitByDefault(t *testing.T) {
	root := t.TempDir()
	app := filepath.Join(root, "minimal-app")
	files, err := NewApp(app, "", "minimalapp")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".gitignore", "README.md", "go.work", "justfile"}
	if !slices.Equal(files, want) {
		t.Errorf("wrote %v, want %v", files, want)
	}
	w, err := FindWorkspace(app)
	if err != nil {
		t.Fatalf("FindWorkspace: %v", err)
	}
	if w.Root != app || w.kit != "" {
		t.Errorf("workspace = (%q, %q), want (%q, %q)", w.Root, w.kit, app, "")
	}

	gowork := read(t, filepath.Join(app, "go.work"))
	if strings.Contains(gowork, "use ") {
		t.Errorf("published-kit go.work should not have a local kit use line:\n%s", gowork)
	}

	justfile := read(t, filepath.Join(app, "justfile"))
	for _, want := range []string{"command -v ts", "github.com/TrieOH/ts/cmd/ts@latest", "api-spec.yml", `new-backend NAME *PARTS:`} {
		if !strings.Contains(justfile, want) {
			t.Errorf("justfile lacks %q:\n%s", want, justfile)
		}
	}
	for _, forbidden := range []string{"ts_src", "api/*/go.mod", `cd "api/{{SVC}}"`} {
		if strings.Contains(justfile, forbidden) {
			t.Errorf("justfile should not contain %q:\n%s", forbidden, justfile)
		}
	}

	readme := read(t, filepath.Join(app, "README.md"))
	for _, forbidden := range []string{"Until ts is published", "Local kit checkout", "A ts checkout at"} {
		if strings.Contains(readme, forbidden) {
			t.Errorf("published-kit README.md should not contain %q:\n%s", forbidden, readme)
		}
	}
}

func TestNewBackendPublishedKit(t *testing.T) {
	root := t.TempDir()
	app := filepath.Join(root, "shop")
	_, err := NewApp(app, "", "shopd")
	if err != nil {
		t.Fatal(err)
	}
	w, err := FindWorkspace(app)
	if err != nil {
		t.Fatal(err)
	}
	beDir := filepath.Join(app, "api", "shopd")
	_, err = NewBackend(w, beDir, BackendOptions{Module: "example.com/shopd"})
	if err != nil {
		t.Fatal(err)
	}
	gomod := read(t, filepath.Join(beDir, "go.mod"))
	if !strings.Contains(gomod, "require "+KitModule+" "+KitVersion()) {
		t.Errorf("go.mod lacks published kit require:\n%s", gomod)
	}
	if strings.Contains(gomod, "replace ") {
		t.Errorf("published-kit go.mod should not have replace:\n%s", gomod)
	}
}

func TestNewBackendStandaloneInExistingDir(t *testing.T) {
	root := t.TempDir()
	beDir := filepath.Join(root, "my-orders")
	err := os.MkdirAll(beDir, 0o750)
	if err != nil {
		t.Fatal(err)
	}
	// Existing non-backend file (e.g. README.md in a freshly cloned polyrepo) is allowed.
	err = os.WriteFile(filepath.Join(beDir, "README.md"), []byte("# Orders\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = NewBackend(nil, beDir, BackendOptions{
		Name:   "orders",
		Module: "github.com/acme/orders",
		Parts:  Parts{Problems: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	gomod := read(t, filepath.Join(beDir, "go.mod"))
	if !strings.Contains(gomod, "module github.com/acme/orders") || !strings.Contains(gomod, "require "+KitModule+" "+KitVersion()) {
		t.Errorf("unexpected standalone go.mod:\n%s", gomod)
	}
	if strings.Contains(gomod, "replace ") {
		t.Errorf("standalone go.mod should not have replace:\n%s", gomod)
	}
	if !exists(filepath.Join(beDir, "cmd", "orders", "main.go")) {
		t.Error("expected cmd/orders/main.go")
	}
	dockerfile := read(t, filepath.Join(beDir, "Dockerfile"))
	if strings.Contains(dockerfile, "COPY go.work") {
		t.Errorf("standalone Dockerfile should not copy go.work:\n%s", dockerfile)
	}
	if !strings.Contains(dockerfile, "COPY go.mod go.sum ./") {
		t.Errorf("standalone Dockerfile lacks COPY go.mod go.sum ./:\n%s", dockerfile)
	}
	// Standalone --problems writes self-contained problems.yml and does not write ../problems.yml.
	if exists(filepath.Join(root, "problems.yml")) {
		t.Error("standalone backend should not write ../problems.yml outside its directory")
	}
	probs := read(t, filepath.Join(beDir, "problems.yml"))
	if !strings.Contains(probs, "slug: not-found") {
		t.Errorf("standalone problems.yml lacks shared problems:\n%s", probs)
	}
	// Refuses scaffolding a second time into the same dir.
	_, err = NewBackend(nil, beDir, BackendOptions{Name: "orders"})
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("second NewBackend in same dir: got %v, want already exists", err)
	}
}

func TestNewBackendStandaloneWithLocalKit(t *testing.T) {
	root := t.TempDir()
	kit := fakeCheckout(t, root)
	beDir := filepath.Join(root, "orders")
	_, err := NewBackend(nil, beDir, BackendOptions{Kit: kit})
	if err != nil {
		t.Fatal(err)
	}
	gomod := read(t, filepath.Join(beDir, "go.mod"))
	if !strings.Contains(gomod, "replace "+KitModule+" => ../ts/kit") {
		t.Errorf("standalone --kit go.mod lacks replace:\n%s", gomod)
	}
}

func TestBackendNameRejectsGoKeywords(t *testing.T) {
	for _, kw := range []string{"type", "func", "map", "chan", "select", "package"} {
		err := CheckBackendName(kw)
		if err == nil || !strings.Contains(err.Error(), "Go keyword") {
			t.Errorf("CheckBackendName(%q) = %v, want Go keyword error", kw, err)
		}
		_, err = NewBackend(nil, filepath.Join(t.TempDir(), kw), BackendOptions{})
		if err == nil || !strings.Contains(err.Error(), "Go keyword") {
			t.Errorf("NewBackend(%q) = %v, want Go keyword error", kw, err)
		}
		_, err = NewApp(filepath.Join(t.TempDir(), "myapp"), "", kw)
		if err == nil || !strings.Contains(err.Error(), "Go keyword") {
			t.Errorf("NewApp(--backend %q) = %v, want Go keyword error", kw, err)
		}
	}
	err := CheckBackendName("shopd")
	if err != nil {
		t.Errorf("CheckBackendName(shopd) = %v, want nil", err)
	}
}
