package front

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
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

func read(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

const rootPackage = `{
  "packageManager": "bun@1.5.0",
  "workspaces": {
    "packages": ["front/*"],
    "catalog": {
      "zod": "^4.0.0",
      "qrcode": "^1.5.4"
    },
    "catalogs": { "solid": { "solid-js": "2.0.6" } }
  }
}
`

// shop is an app with a Solid front end, which it gives.
func shop(t *testing.T) (string, Front) {
	t.Helper()
	app := t.TempDir()
	write(t, filepath.Join(app, "go.work"), "")
	write(t, filepath.Join(app, "justfile"), "")
	write(t, filepath.Join(app, "package.json"), rootPackage)
	dir := filepath.Join(app, "front", "shop-solid")
	write(t, filepath.Join(dir, "package.json"), `{"name": "@acme/shop", "dependencies": {"solid-js": "catalog:solid", "@tanstack/solid-router": "2.0.0-rc.12"}}`)
	write(t, filepath.Join(dir, "src", "features", "x.ts"), "")
	f, ok := At(filepath.Join(dir, "src", "features"))
	if !ok || f.Dir != dir || f.ShortName() != "shop" {
		t.Fatalf("At found %+v, %v", f, ok)
	}
	return app, f
}

func TestAddress(t *testing.T) {
	for in, want := range map[string]string{
		"/events/:eventId/": "/events/$eventId", "events/{event_id}": "/events/$event_id", "/a/$b": "/a/$b", "/": "/", "": "/",
		"/a.b": "", "/../x": "", "/_layout": "", "/(group)": "", "/a_": "", "/a b": "", "/:": "",
	} {
		got, err := Address(in)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("Address(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestNewPage(t *testing.T) {
	_, f := shop(t)
	routes := map[string]string{
		// draws what is under it
		"admin.tsx": `createFileRoute("/admin")({ component: () => <Outlet /> })`,
		// only checks something, so the router draws what is under it
		"account.tsx": `createFileRoute("/account")({ beforeLoad: signedIn })`,
		// a page and nothing else
		"about.tsx":              `createFileRoute("/about")({ component: About })`,
		"_plain/terms/index.tsx": `createFileRoute("/_plain/terms/")({ component: Terms })`,
		"admin/$id_.edit.tsx":    `createFileRoute("/admin/$id_/edit")({ component: Edit })`,
	}
	for file, src := range routes {
		write(t, filepath.Join(f.Dir, "src", "routes", file), src)
	}
	for address, want := range map[string]struct{ file, outside string }{
		"/admin":          {"admin/index.tsx", ""},
		"/admin/users":    {"admin/users/index.tsx", ""},
		"/account/orders": {"account/orders/index.tsx", ""},
		"/about/team/$id": {"about_/team/$id/index.tsx", "/about"},
		"/":               {"index.tsx", ""},
	} {
		p, err := f.NewPage(address, "T")
		if err != nil {
			t.Errorf("%s: %v", address, err)
			continue
		}
		rel, _ := filepath.Rel(filepath.Join(f.Dir, "src", "routes"), p.File)
		if filepath.ToSlash(rel) != want.file || p.Outside != want.outside {
			t.Errorf("%s goes to %s, outside %q; want %+v", address, rel, p.Outside, want)
		}
	}
	for _, address := range []string{"/about", "/terms", "/admin/$id/edit"} {
		_, err := f.NewPage(address, "T")
		if err == nil || !strings.Contains(err.Error(), "is a page already") {
			t.Errorf("%s: got %v, want it refused", address, err)
		}
	}
	p, err := f.NewPage("/about/team", `The "team"`)
	if err != nil {
		t.Fatal(err)
	}
	err = p.Write()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`from "@tanstack/solid-router"`, `createFileRoute("/about_/team/")`, `<h1>{"The \"team\""}</h1>`} {
		if src := read(t, p.File); !strings.Contains(src, want) {
			t.Errorf("the page lacks %s:\n%s", want, src)
		}
	}
	if p.Write() == nil {
		t.Error("it wrote over a page")
	}
}

func TestTakes(t *testing.T) {
	for _, c := range []struct {
		versions string
		major    int
		want     bool
	}{
		{"^1.8.0", 2, false},
		{"^1.8.0 || ^2.0.0-rc.1", 2, true},
		{">=1.6", 2, true},
		{">=1.6 <2.0.0", 2, false},
		{">= 1.6 < 3", 2, true},
		{"1.x", 1, true},
		{"~2.0.1", 2, true},
		{"1 - 2", 2, true},
		{"*", 2, true},
	} {
		if got := takes(c.versions, c.major); got != c.want {
			t.Errorf("takes(%q, %d) = %v", c.versions, c.major, got)
		}
	}
}

// npm answers with these packages, and finds all of them whatever is asked.
func npm(t *testing.T, packages map[string]string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/-/v1/search") {
			found := make([]string, 0, len(packages))
			for _, name := range sortedKeys(packages) {
				found = append(found, fmt.Sprintf(`{"downloads": {"weekly": 5}, "package": {"name": %q}}`, name))
			}
			_, _ = w.Write([]byte(`{"objects": [` + strings.Join(found, ",") + `]}`))
			return
		}
		body, ok := packages[strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/"), "/latest")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	old := Registry
	Registry = srv.URL
	t.Cleanup(func() { Registry = old; srv.Close() })
}

func TestFindSaysWhatWorksHere(t *testing.T) {
	_, f := shop(t)
	npm(t, map[string]string{
		"a-react":       `{"peerDependencies": {"react": "^19"}}`,
		"b-old-solid":   `{"peerDependencies": {"solid-js": "^1.8.0"}}`,
		"c-everywhere":  `{"peerDependencies": {"react": "*", "solid-js": ">=1.6"}}`,
		"d-plain":       `{}`,
		"qrcode":        `{"version": "1.5.4"}`,
		"@types/qrcode": `{"version": "1.5.6"}`,
	})
	libs, err := f.Find(t.Context(), "qr code")
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(libs))
	for _, l := range libs {
		got = append(got, l.Name+": "+l.Wont)
	}
	want := []string{"qrcode: ", "c-everywhere: ", "d-plain: ", "a-react: made for React", "b-old-solid: not for Solid 2: it wants ^1.8.0"}
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	_, ok, err := f.Lookup(t.Context(), "not-there")
	if ok || err != nil {
		t.Errorf("a library npm doesn't have: %v, %v", ok, err)
	}
	_, ok, err = f.Lookup(t.Context(), "qr code")
	if ok || err != nil {
		t.Errorf("a phrase isn't a name: %v, %v", ok, err)
	}
}

func TestInstallKeepsTheCatalog(t *testing.T) {
	app, f := shop(t)
	npm(t, map[string]string{"qrcode": `{"version": "1.5.4"}`, "@types/qrcode": `{"version": "1.5.6"}`, "typed": `{"version": "3.1.0", "types": "./x.d.ts"}`})
	install := func(name string) string {
		lib, ok, err := f.Lookup(t.Context(), name)
		if err != nil || !ok {
			t.Fatalf("%s: %v, %v", name, ok, err)
		}
		cmds, err := f.Install(t.Context(), lib)
		if err != nil {
			t.Fatal(err)
		}
		lines := make([]string, 0, len(cmds))
		for _, c := range cmds {
			lines = append(lines, strings.Join(c, " "))
		}
		return strings.Join(lines, "; ")
	}
	if got, want := install("qrcode"), "bun add qrcode@catalog:; bun add --dev @types/qrcode@catalog:"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if got, want := install("typed"), "bun add typed@catalog:"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	want := strings.Replace(rootPackage, `"qrcode": "^1.5.4"`, `"qrcode": "^1.5.4",
      "@types/qrcode": "^1.5.6",
      "typed": "^3.1.0"`, 1)
	if got := read(t, filepath.Join(app, "package.json")); got != want {
		t.Errorf("package.json:\n%s\nwant:\n%s", got, want)
	}

	// Without a catalog, the package manager does it all.
	write(t, filepath.Join(app, "package.json"), `{"packageManager": "npm@11.0.0"}`)
	if got, want := install("qrcode"), "npm install qrcode; npm install -D @types/qrcode"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestDoctor(t *testing.T) {
	_, f := shop(t)
	f.Dependencies = map[string]string{"used": "1", "asked-for": "1", "dead": "1"}
	for dep, peers := range map[string]string{"used": `{"asked-for": "*"}`, "asked-for": `{}`, "dead": `{}`} {
		write(t, filepath.Join(f.Dir, "node_modules", dep, "package.json"), `{"peerDependencies": `+peers+`}`)
	}
	write(t, filepath.Join(f.Dir, "src", "features", "x.ts"), "import \"used\";\n\nexport const oldQuery = 1;\nexport const here = 2;\nexport function inTests() { return here; }\n")
	write(t, filepath.Join(f.Dir, "tests", "x.test.ts"), "inTests();")
	write(t, filepath.Join(f.Dir, "src", "routes", "index.tsx"), "export const Route = 1;")
	write(t, filepath.Join(f.Dir, "src", "server.ts"), "export class Hook {}")
	write(t, filepath.Join(f.Dir, "gen", "shop", "queries.ts"), "export const generated = 1;")
	found, err := f.Doctor()
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(found))
	for _, x := range found {
		got = append(got, fmt.Sprintf("%s:%d %s", x.File, x.Line, x.What))
	}
	want := []string{"src/features/x.ts:3 oldQuery is exported and nothing uses it", "package.json:1 dead is installed and nothing imports it"}
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestCreate(t *testing.T) {
	app, _ := shop(t)
	write(t, filepath.Join(app, "api", "pay", "api-spec.yml"), "")
	write(t, filepath.Join(app, "lib", "ts", "pay", "package.json"), `{"name": "@acme/pay-api"}`)
	n, err := Create(app, "pay")
	if err != nil {
		t.Fatal(err)
	}
	err = n.Write()
	if err != nil {
		t.Fatal(err)
	}
	pkg := read(t, filepath.Join(n.Dir, "package.json"))
	for _, want := range []string{`"name": "pay"`, `"@acme/pay-api": "workspace:*"`, `"solid-js": "catalog:solid"`, `"vite": "^8`} {
		if !strings.Contains(pkg, want) {
			t.Errorf("package.json lacks %s:\n%s", want, pkg)
		}
	}
	for _, file := range n.Files() {
		if strings.Contains(read(t, filepath.Join(n.Dir, file)), "[[") {
			t.Errorf("%s has a blank left", file)
		}
	}
	for _, file := range []string{".gitignore", "src/routes/__root.tsx"} {
		if !slices.Contains(n.Files(), file) {
			t.Errorf("no %s in %v", file, n.Files())
		}
	}
	for _, name := range []string{"pay", "shop-solid", "Pay", "../x", ""} {
		_, err := Create(app, name)
		if err == nil {
			t.Errorf("%q was taken", name)
		}
	}
	f, ok := At(n.Dir)
	if !ok {
		t.Fatal("it isn't a front end")
	}
	_, ok = f.Backend()
	if !ok {
		t.Error("it doesn't find its backend")
	}
}
