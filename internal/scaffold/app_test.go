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
	want := []string{".gitignore", "README.md", "go.work", "justfile", "tools.versions"}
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
	want := []string{".gitignore", "README.md", "go.work", "justfile", "tools.versions"}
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

func TestNewBackendExistingGoModError(t *testing.T) {
	dir := t.TempDir()
	err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/pay\n\ngo 1.27\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = NewBackend(nil, dir, BackendOptions{Name: "payments"})
	if err == nil || !strings.Contains(err.Error(), "go.mod already exists in") {
		t.Fatalf("NewBackend with existing go.mod: got %v, want 'go.mod already exists in'", err)
	}
}

func TestNewBackendStandaloneGitignore(t *testing.T) {
	// Standalone backend gets a .gitignore ignoring .env and generated files.
	dir := filepath.Join(t.TempDir(), "invoices")
	_, err := NewBackend(nil, dir, BackendOptions{Name: "invoices", Parts: Parts{Problems: true}})
	if err != nil {
		t.Fatal(err)
	}
	gi := read(t, filepath.Join(dir, ".gitignore"))
	for _, want := range []string{".env", "!*.example.env", "/.bin/", "api-spec.gen.yml", "internal/openapi/", "internal/problems/", "internal/sqlc/"} {
		if !strings.Contains(gi, want) {
			t.Errorf("standalone .gitignore lacks %q:\n%s", want, gi)
		}
	}

	// Existing .gitignore in dir is preserved.
	dir2 := filepath.Join(t.TempDir(), "custom")
	err = os.MkdirAll(dir2, 0o750)
	if err != nil {
		t.Fatal(err)
	}
	custom := "# custom ignore\nsecret.txt\n"
	err = os.WriteFile(filepath.Join(dir2, ".gitignore"), []byte(custom), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = NewBackend(nil, dir2, BackendOptions{Name: "custom"})
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(dir2, ".gitignore")); got != custom {
		t.Errorf("existing .gitignore was overwritten: got %q, want %q", got, custom)
	}

	// Monorepo backend does not write its own .gitignore (the app root has one).
	appDir := filepath.Join(t.TempDir(), "mono")
	_, err = NewApp(appDir, "", "billing")
	if err != nil {
		t.Fatal(err)
	}
	ws, err := FindWorkspace(appDir)
	if err != nil {
		t.Fatal(err)
	}
	monoBE := filepath.Join(appDir, "api", "billing")
	_, err = NewBackend(ws, monoBE, BackendOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(monoBE, ".gitignore")) {
		t.Error("monorepo backend should not write a backend-local .gitignore")
	}
}

func TestNewBackendCustomPathSharesWorkspaceProblems(t *testing.T) {
	appDir := filepath.Join(t.TempDir(), "mono")
	_, err := NewApp(appDir, "", "billing")
	if err != nil {
		t.Fatal(err)
	}
	ws, err := FindWorkspace(appDir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = NewBackend(ws, filepath.Join(appDir, "api", "billing"), BackendOptions{Parts: Parts{Problems: true}})
	if err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(appDir, "api", "problems.yml")) {
		t.Fatal("expected api/problems.yml from first backend")
	}

	// Second backend at custom path services/orders reuses api/problems.yml.
	ordersDir := filepath.Join(appDir, "services", "orders")
	_, err = NewBackend(ws, ordersDir, BackendOptions{Parts: Parts{Problems: true}})
	if err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(appDir, "services", "problems.yml")) {
		t.Error("services/orders should reuse api/problems.yml instead of creating services/problems.yml")
	}
	dockerfile := read(t, filepath.Join(ordersDir, "Dockerfile"))
	if !strings.Contains(dockerfile, "COPY api/problems.yml ./api/problems.yml") {
		t.Errorf("services/orders Dockerfile should copy api/problems.yml:\n%s", dockerfile)
	}
	info, err := Inspect(ordersDir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(info.Shared, "not-found") {
		t.Errorf("Inspect(services/orders).Shared = %v, want not-found from api/problems.yml", info.Shared)
	}
}

func TestTemplatesPolish(t *testing.T) {
	appDir := filepath.Join(t.TempDir(), "polish")
	_, err := NewApp(appDir, "", "shopd")
	if err != nil {
		t.Fatal(err)
	}
	just := read(t, filepath.Join(appDir, "justfile"))
	if strings.Contains(just, "# Backend. Arguments pass through") {
		t.Errorf("justfile still has wrapped multi-line comment above ts recipe:\n%s", just)
	}
	if !strings.Contains(just, "# Run ts in the current folder, e.g. `just ts add feature widgets`.\n[no-cd]") {
		t.Errorf("justfile ts recipe should have a single-line comment:\n%s", just)
	}

	ws, err := FindWorkspace(appDir)
	if err != nil {
		t.Fatal(err)
	}
	beDir := filepath.Join(appDir, "api", "shopd")
	_, err = NewBackend(ws, beDir, BackendOptions{Parts: Parts{Problems: true, Auth: true, Cloudflare: true}})
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{
		"api-spec.yml",
		"internal/app/build.go",
		"cloudflare/src/index.ts",
		"cloudflare/wrangler.jsonc",
		"../problems.yml",
	} {
		content := read(t, filepath.Join(beDir, rel))
		if strings.Contains(content, "ADR-") {
			t.Errorf("%s leaks internal ADR reference:\n%s", rel, content)
		}
	}
}

func TestNewAppPinsToolVersions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shop")
	_, err := NewApp(dir, "", "shopd")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "tools.versions")) //nolint:gosec // test file
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"GO_VERSION=" + defaultGoVersion(), "SQLC_VERSION=", "GOOSE_VERSION=", "GOLANGCI_LINT_VERSION=", "# renovate: datasource=github-releases depName=sqlc-dev/sqlc"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("tools.versions lacks %q:\n%s", want, raw)
		}
	}
	just, err := os.ReadFile(filepath.Join(dir, "justfile")) //nolint:gosec // test file
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(just), `set dotenv-filename := "tools.versions"`) {
		t.Errorf("the justfile doesn't load tools.versions:\n%s", just)
	}
}

func TestGoModPinsTS(t *testing.T) {
	TSVersion = "v0.5.0"
	defer func() { TSVersion = "" }()
	raw, err := goMod(nil, t.TempDir(), "shopd", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"require " + TSModule + " v0.5.0", "tool " + TSTool} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("go.mod lacks %q:\n%s", want, raw)
		}
	}
	for _, dev := range []string{"dev", "v0.0.0-20261218010033-7149cb5338af+dirty", "v0.4.1-0.20261218010033-7149cb5338af"} {
		TSVersion = dev
		raw, err = goMod(nil, t.TempDir(), "shopd", "")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), TSTool) {
			t.Errorf("%s: a dev build can't require itself; ts new backend pins the latest with go get -tool:\n%s", dev, raw)
		}
	}
}
