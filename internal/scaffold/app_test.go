package scaffold

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"
)

// testApp makes an app with ts new app's files in a temp folder and
// returns its workspace: every backend goes inside one.
func testApp(t *testing.T) *Workspace {
	t.Helper()
	app := filepath.Join(t.TempDir(), "app")
	_, err := NewApp(app, "", "first")
	if err != nil {
		t.Fatal(err)
	}
	w, err := FindWorkspace(app)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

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
	want := []string{".gitignore", "README.md", "compose.yml", "go.work", "justfile", "tools.versions"}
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
		"justfile":   {"`just run shopd`", "go tool ts gen"},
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
	want := []string{".gitignore", "README.md", "compose.yml", "go.work", "justfile", "tools.versions"}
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
	for _, want := range []string{"api-spec.yml", "gen *SVCS:", "check *SVCS:", "lint *SVCS:", "go tool ts gen", "GOLANGCI_LINT_VERSION", "migrate SVC"} {
		if !strings.Contains(justfile, want) {
			t.Errorf("justfile lacks %q:\n%s", want, justfile)
		}
	}
	// ts is the tool: the justfile has project verbs, never ts wrappers.
	for _, forbidden := range []string{"ts_src", "api/*/go.mod", `cd "api/{{SVC}}"`, "\nts *ARGS:", "new-backend", "@latest", "just ts"} {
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

func TestNewBackendNeedsAnApp(t *testing.T) {
	_, err := NewBackend(nil, filepath.Join(t.TempDir(), "orders"), BackendOptions{Name: "orders"})
	if !errors.Is(err, ErrNotInApp) {
		t.Errorf("NewBackend outside an app: got %v, want ErrNotInApp", err)
	}
	app := filepath.Join(t.TempDir(), "shop")
	_, err = NewApp(app, "", "shopd")
	if err != nil {
		t.Fatal(err)
	}
	w, err := FindWorkspace(app)
	if err != nil {
		t.Fatal(err)
	}
	_, err = NewBackend(w, app, BackendOptions{Name: "shop"})
	if err == nil || !strings.Contains(err.Error(), "not at its root") {
		t.Errorf("NewBackend at the app root: got %v, want a refusal", err)
	}
	if got, ok := FindApp(filepath.Join(app, "api", "shopd")); !ok || got != app {
		t.Errorf("FindApp below the app = %q, %v; want %q", got, ok, app)
	}
	if _, ok := FindApp(t.TempDir()); ok {
		t.Error("FindApp in an empty folder found an app")
	}
}

func TestNewBackendInAppHasNoGitignore(t *testing.T) {
	// Monorepo backend does not write its own .gitignore (the app root has one).
	appDir := filepath.Join(t.TempDir(), "mono")
	_, err := NewApp(appDir, "", "billing")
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
	if !strings.Contains(just, "# Generate every backend, or the ones named, e.g. `just gen shopd`.\ngen *SVCS:") {
		t.Errorf("justfile gen recipe should have a single-line comment:\n%s", just)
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
	w := &Workspace{Root: t.TempDir(), file: &modfile.WorkFile{}}
	raw, err := goMod(w, t.TempDir(), "shopd", "")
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
		raw, err = goMod(w, t.TempDir(), "shopd", "")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), TSTool) {
			t.Errorf("%s: a dev build can't require itself; ts new backend pins the latest with go get -tool:\n%s", dev, raw)
		}
	}
}

func TestJustfileMigratePortSearch(t *testing.T) {
	_, err := exec.LookPath("awk")
	if err != nil {
		t.Skip("awk not installed")
	}
	dir := filepath.Join(t.TempDir(), "app")
	_, err = NewApp(dir, "", "shopd")
	if err != nil {
		t.Fatal(err)
	}
	just := read(t, filepath.Join(dir, "justfile"))
	const prefix = "local_port=$(awk -v svc=\"  {{SVC}}-db:\" '"
	const suffix = "' compose.yml)"
	_, after, ok := strings.Cut(just, prefix)
	if !ok {
		t.Fatalf("justfile missing migrate awk port search:\n%s", just)
	}
	awkProg, _, ok := strings.Cut(after, suffix)
	if !ok {
		t.Fatalf("justfile migrate awk line has unexpected shape:\n%s", after)
	}

	compose := `services:
  alpha-db:
    ports:
      - "5433:5432"
  beta-db:
    ports:
      - "127.0.0.1:5436:5432"
`
	composePath := filepath.Join(dir, "compose.yml")
	err = os.WriteFile(composePath, []byte(compose), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ svc, want string }{
		{"alpha", "5433"},
		{"beta", "5436"},
	} {
		out, err := exec.CommandContext(t.Context(), "awk", "-v", "svc=  "+tc.svc+"-db:", awkProg, composePath).Output() //nolint:gosec // test runs template awk on temp file
		if err != nil {
			t.Fatalf("awk for %s failed: %v", tc.svc, err)
		}
		if got := strings.TrimSpace(string(out)); got != tc.want {
			t.Errorf("migrate port for %s = %q, want %q", tc.svc, got, tc.want)
		}
	}
}
