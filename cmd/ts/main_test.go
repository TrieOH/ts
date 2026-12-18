package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/TrieOH/ts/internal/prompt"
	"github.com/TrieOH/ts/internal/scaffold"
)

// answer runs the command line's flow with -y against a Backend described
// by info, as ts would.
func answer(t *testing.T, info *scaffold.Info, args ...string) *prompt.Answers {
	t.Helper()
	c, err := parse(append(args, "-y"))
	if err != nil {
		t.Fatal(err)
	}
	f, init, err := c.request()
	if err != nil {
		t.Fatal(err)
	}
	p := &place{cwd: t.TempDir(), root: "/shop/api/shopd", infos: map[string]*scaffold.Info{"/shop/api/shopd": info}}
	a := prompt.NewAnswers(init)
	err = prompt.Auto(func(a *prompt.Answers) []prompt.Step { return p.steps(f, a) }, a)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func shopd() *scaffold.Info {
	info := scaffold.Planned([]string{"problems", "db", "auth"})
	info.Features = []string{"widgets"}
	info.Schemas = []string{"UUID"}
	info.Params = map[string]string{"shop_id": "ShopID", "?project_id": "ProjectIDQuery"}
	info.Scopes = []string{"platform-only"}
	info.Routes = []scaffold.RouteInfo{{Feature: "widgets", Method: "GET", Path: "/widgets", Op: "listWidgets"}}
	return info
}

func TestRouteFromFlags(t *testing.T) {
	a := answer(t, shopd(), "add", "route", "widgets", "post", "/shops/{shop_id}/widgets/{widget_id}/parts?dry_run",
		"--param", "widget_id=int64", "--query", "tags=[]string,required", "--query", "since=civil.Date@cloud.google.com/go/civil",
		"--security", "bearerAuth,apiKeyAuth", "--scope", "platform-only", "--status", "202", "--body", "none", "--response", "none")
	r, fresh := route(a)
	want := scaffold.Route{
		Feature: "widgets", Method: "POST", Path: "/shops/{shop_id}/widgets/{widget_id}/parts", Op: "createPart",
		Description: "Create part.", Security: []string{"bearerAuth", "apiKeyAuth"}, Scope: "platform-only", Status: 202,
		Params: []scaffold.Param{
			{Name: "shop_id", In: "path", Type: "param:ShopID"},
			{Name: "widget_id", In: "path", Type: "int64"},
			{Name: "dry_run", In: "query", Type: "string"},
			{Name: "tags", In: "query", Type: "[]string", Required: true},
			{Name: "since", In: "query", Type: "civil.Date", Import: "cloud.google.com/go/civil"},
		},
	}
	if !reflect.DeepEqual(r, want) || len(fresh) != 0 {
		t.Errorf("got  %+v %v\nwant %+v", r, fresh, want)
	}
}

func TestRouteDefaults(t *testing.T) {
	a := answer(t, shopd(), "add", "route", "widgets", "GET", "/widgets/{widget_id}?project_id&page")
	r, fresh := route(a)
	want := scaffold.Route{
		Feature: "widgets", Method: "GET", Path: "/widgets/{widget_id}", Op: "getWidget", Description: "Get widget.",
		Response: "Widget", Status: 200,
		Params: []scaffold.Param{
			{Name: "widget_id", In: "path", Type: "schema:UUID"},
			{Name: "project_id", In: "query", Type: "param:ProjectIDQuery"},
			{Name: "page", In: "query", Type: "int"},
		},
	}
	if !reflect.DeepEqual(r, want) || !reflect.DeepEqual(fresh, []string{"Widget"}) {
		t.Errorf("got  %+v %v\nwant %+v", r, fresh, want)
	}
	// A POST to a collection makes the body's schema, answers 201.
	a = answer(t, shopd(), "add", "route", "widgets", "POST", "/widgets", "--response", "none")
	r, fresh = route(a)
	if r.Body != "NewWidget" || r.Status != 204 || !reflect.DeepEqual(fresh, []string{"NewWidget"}) {
		t.Errorf("POST: %+v %v", r, fresh)
	}
}

func TestRouteShapes(t *testing.T) {
	for _, c := range []struct {
		args           []string
		list, optional bool
	}{
		{[]string{"/shops"}, true, false},
		{[]string{"/shops/{shop_id}"}, false, false},
		{[]string{"/shops/{shop_slug}:by-slug"}, false, false},
		{[]string{"/shops/{shop_slug}:by-slug/parts"}, true, false},
		{[]string{"/shops/count", "--op", "getShopCount"}, false, false},
		{[]string{"/shops", "--one"}, false, false},
		{[]string{"/shops", "--optional"}, false, true},
		{[]string{"/shops/{shop_id}", "--list"}, true, false},
	} {
		a := answer(t, shopd(), append([]string{"add", "route", "widgets", "GET"}, c.args...)...)
		if r, _ := route(a); r.List != c.list || r.Optional != c.optional || r.Status != 200 {
			t.Errorf("%v: got %+v", c.args, r)
		}
	}
}

func TestMissingWithYes(t *testing.T) {
	c, _ := parse([]string{"add", "route", "widgets", "-y"})
	f, init, _ := c.request()
	p := &place{root: "/shop/api/shopd", infos: map[string]*scaffold.Info{"/shop/api/shopd": shopd()}}
	err := prompt.Auto(func(a *prompt.Answers) []prompt.Step { return p.steps(f, a) }, prompt.NewAnswers(init))
	if err == nil || err.Error() != "missing the method: with -y it has to come from the arguments or flags" {
		t.Errorf("got %v", err)
	}
}

func TestParse(t *testing.T) {
	c, err := parse([]string{"new", "backend", "api/x", "--db", "--module=m", "--auth", "-y"})
	if err != nil || !c.yes || c.flags["module"] != "m" || !c.bools["db"] || !reflect.DeepEqual(c.pos, []string{"new", "backend", "api/x"}) {
		t.Errorf("got %+v, %v", c, err)
	}
	_, err = parse([]string{"--nope"})
	if err == nil {
		t.Error("an unknown flag was accepted")
	}
	_, err = parse([]string{"add", "route", "--op"})
	if err == nil {
		t.Error("a flag without its value was accepted")
	}
}

func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	os.Stdout = w
	runErr := fn()
	os.Stdout = orig
	_ = w.Close()
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	_ = r.Close()
	return buf.String(), runErr
}

func TestVersion(t *testing.T) {
	orig := version
	t.Cleanup(func() { version = orig })

	for _, args := range [][]string{{"version"}, {"--version"}, {"-v"}} {
		version = ""
		out, err := captureStdout(t, func() error { return runCLI(args) })
		if err != nil {
			t.Fatalf("runCLI(%v): %v", args, err)
		}
		if strings.TrimSpace(out) != "ts dev" {
			t.Errorf("runCLI(%v) = %q, want %q", args, strings.TrimSpace(out), "ts dev")
		}

		version = "v1.2.3"
		out, err = captureStdout(t, func() error { return runCLI(args) })
		if err != nil {
			t.Fatalf("runCLI(%v) with override: %v", args, err)
		}
		if strings.TrimSpace(out) != "ts v1.2.3" {
			t.Errorf("runCLI(%v) with override = %q, want %q", args, strings.TrimSpace(out), "ts v1.2.3")
		}
	}

	if !strings.Contains(usage, "ts version") || !strings.Contains(usage, "--version") {
		t.Errorf("usage does not document ts version / --version:\n%s", usage)
	}
}

func TestContextAwareMenu(t *testing.T) {
	optionValues := func(p *place) []string {
		st := p.menuStep(flowMenu)
		if len(st) != 1 {
			t.Fatalf("expected 1 menu step, got %d", len(st))
		}
		opts := st[0].Options(prompt.NewAnswers(nil))
		vals := make([]string, len(opts))
		for i, o := range opts {
			vals[i] = o.Value.(string)
		}
		return vals
	}

	// Inside a backend: only what changes it, gen and help.
	inBackend := &place{root: "/repo/api/shopd", app: "/repo", ws: &scaffold.Workspace{Root: "/repo"}}
	got := optionValues(inBackend)
	wantBackend := []string{flowRoute, flowFeature, flowProblem, flowMigration, flowParts, flowGen, flowHelp}
	if !reflect.DeepEqual(got, wantBackend) {
		t.Errorf("inside backend menu = %v, want %v", got, wantBackend)
	}

	// At an app's root with no backends yet: a new backend, gen and help.
	atApp := &place{app: "/repo", ws: &scaffold.Workspace{Root: "/repo"}}
	got = optionValues(atApp)
	wantApp := []string{flowNewBE, flowGen, flowHelp}
	if !reflect.DeepEqual(got, wantApp) {
		t.Errorf("app root (no backends) menu = %v, want %v", got, wantApp)
	}

	// At an app's root with backends: adding to one, too; never a new app.
	atAppWithBackends := &place{app: "/repo", ws: &scaffold.Workspace{Root: "/repo"}, below: []string{"/repo/api/shopd"}}
	got = optionValues(atAppWithBackends)
	wantFull := []string{flowNewBE, flowRoute, flowFeature, flowProblem, flowMigration, flowParts, flowGen, flowHelp}
	if !reflect.DeepEqual(got, wantFull) {
		t.Errorf("app root with backends menu = %v, want %v", got, wantFull)
	}

	// Not in an app: only a new app and help.
	elsewhere := &place{cwd: t.TempDir()}
	got = optionValues(elsewhere)
	if want := []string{flowNewApp, flowHelp}; !reflect.DeepEqual(got, want) {
		t.Errorf("elsewhere menu = %v, want %v", got, want)
	}
}

func TestWhereCommandsRun(t *testing.T) {
	app := &place{app: "/repo", ws: &scaffold.Workspace{Root: "/repo"}}
	inBackend := &place{root: "/repo/api/shopd", app: "/repo"}
	legacy := &place{root: "/sa"}
	outsideApp := &place{cwd: "/tmp/empty"}
	for _, c := range []struct {
		name string
		p    *place
		f    flowName
		want string // "" when allowed
	}{
		{"new app outside", outsideApp, flowNewApp, ""},
		{"new backend outside", outsideApp, flowNewBE, "run ts new app first"},
		{"add feature outside", outsideApp, flowFeature, "run ts new app first"},
		{"gen outside", outsideApp, flowGen, "run ts new app first"},
		{"new backend at app", app, flowNewBE, ""},
		{"add route at app", app, flowRoute, ""},
		{"new app at app", app, flowNewApp, "already inside app repo (/repo)"},
		{"add route in backend", inBackend, flowRoute, ""},
		{"new backend in backend", inBackend, flowNewBE, "from the app root, /repo"},
		{"new app in backend", inBackend, flowNewApp, "already inside app repo"},
		{"new backend in a backend outside an app", legacy, flowNewBE, "run ts new app first"},
		{"add in a backend outside an app", legacy, flowFeature, ""},
		{"help anywhere", outsideApp, flowHelp, ""},
	} {
		err := c.p.allowed(c.f)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v, want allowed", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v, want an error with %q", c.name, err, c.want)
		}
	}
	if legacy.legacyNote() == "" || inBackend.legacyNote() != "" {
		t.Error("only a backend outside an app gets the legacy note")
	}
}

func TestMissingBackendWithYes(t *testing.T) {
	want := "which backend? run this inside a backend folder (one with api-spec.yml)"
	for _, args := range [][]string{
		{"add", "feature", "widgets", "-y"},
		{"add", "route", "widgets", "GET", "/widgets", "-y"},
		{"add", "problem", "widget-missing", "-y"},
		{"add", "migration", "add_widgets", "-y"},
		{"add", "db", "-y"},
	} {
		c, err := parse(args)
		if err != nil {
			t.Fatalf("parse(%v): %v", args, err)
		}
		f, init, err := c.request()
		if err != nil {
			t.Fatalf("request(%v): %v", args, err)
		}
		p := &place{cwd: t.TempDir(), app: "/repo", ws: &scaffold.Workspace{Root: "/repo"}, below: []string{"/repo/api/shopd"}}
		err = prompt.Auto(func(a *prompt.Answers) []prompt.Step { return p.steps(f, a) }, prompt.NewAnswers(init))
		if err == nil || err.Error() != want {
			t.Errorf("ts %s: got %v, want %q", strings.Join(args, " "), err, want)
		}
	}
}

func TestNameValidationMessages(t *testing.T) {
	// Project name starting with a digit.
	c, err := parse([]string{"new", "app", "01-minimal", "-y"})
	if err != nil {
		t.Fatal(err)
	}
	f, init, err := c.request()
	if err != nil {
		t.Fatal(err)
	}
	p := &place{cwd: t.TempDir()}
	err = prompt.Auto(func(a *prompt.Answers) []prompt.Step { return p.steps(f, a) }, prompt.NewAnswers(init))
	if err == nil || !strings.Contains(err.Error(), "start with a lowercase letter") {
		t.Errorf("project name 01-minimal: got %v, want message mentioning 'start with a lowercase letter'", err)
	}

	// Backend name starting with a digit.
	c, err = parse([]string{"new", "backend", "api/01api", "-y"})
	if err != nil {
		t.Fatal(err)
	}
	f, init, err = c.request()
	if err != nil {
		t.Fatal(err)
	}
	p = &place{cwd: t.TempDir(), ws: &scaffold.Workspace{Root: "/repo"}}
	err = prompt.Auto(func(a *prompt.Answers) []prompt.Step { return p.steps(f, a) }, prompt.NewAnswers(init))
	if err == nil || !strings.Contains(err.Error(), "start with a lowercase letter") {
		t.Errorf("backend name 01api: got %v, want message mentioning 'start with a lowercase letter'", err)
	}
}

func TestNewAppDefaultsToPublishedKit(t *testing.T) {
	c, err := parse([]string{"new", "app", "minimal-app", "-y"})
	if err != nil {
		t.Fatal(err)
	}
	f, init, err := c.request()
	if err != nil {
		t.Fatal(err)
	}
	p := &place{cwd: t.TempDir()}
	a := prompt.NewAnswers(init)
	err = prompt.Auto(func(a *prompt.Answers) []prompt.Step { return p.steps(f, a) }, a)
	if err != nil {
		t.Fatalf("ts new app minimal-app -y without --kit failed: %v", err)
	}
	if a.Str("appBackend") != "minimalapp" {
		t.Errorf("appBackend = %q, want %q", a.Str("appBackend"), "minimalapp")
	}
	if a.Str("appKit") != "" {
		t.Errorf("appKit = %q, want empty (published kit)", a.Str("appKit"))
	}
}

func TestNewBackendDirResolution(t *testing.T) {
	ws := &scaffold.Workspace{Root: "/repo"}
	for _, tc := range []struct {
		name     string
		p        *place
		args     []string
		wantDir  string
		wantName string
	}{
		{
			name:     "bare name at repo root defaults to api/<name>",
			p:        &place{cwd: "/repo", app: "/repo", ws: ws},
			args:     []string{"new", "backend", "billing", "-y"},
			wantDir:  "/repo/api/billing",
			wantName: "billing",
		},
		{
			name:     "bare name inside api/ stays in api/<name>",
			p:        &place{cwd: "/repo/api", app: "/repo", ws: ws},
			args:     []string{"new", "backend", "billing", "-y"},
			wantDir:  "/repo/api/billing",
			wantName: "billing",
		},
		{
			name:     "bare name inside sibling backend goes to ws/api/<name>",
			p:        &place{cwd: "/repo/api/shopd", app: "/repo", ws: ws},
			args:     []string{"new", "backend", "billing", "-y"},
			wantDir:  "/repo/api/billing",
			wantName: "billing",
		},
		{
			name:     "explicit custom path honored",
			p:        &place{cwd: "/repo", app: "/repo", ws: ws},
			args:     []string{"new", "backend", "services/orders", "-y"},
			wantDir:  "/repo/services/orders",
			wantName: "orders",
		},
		{
			name:     "explicit ./billing honored",
			p:        &place{cwd: "/repo", app: "/repo", ws: ws},
			args:     []string{"new", "backend", "./billing", "-y"},
			wantDir:  "/repo/billing",
			wantName: "billing",
		},
		{
			name:     "explicit api/billing honored",
			p:        &place{cwd: "/repo", app: "/repo", ws: ws},
			args:     []string{"new", "backend", "api/billing", "-y"},
			wantDir:  "/repo/api/billing",
			wantName: "billing",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := parse(tc.args)
			if err != nil {
				t.Fatal(err)
			}
			f, init, err := c.request()
			if err != nil {
				t.Fatal(err)
			}
			a := prompt.NewAnswers(init)
			err = prompt.Auto(func(a *prompt.Answers) []prompt.Step { return tc.p.steps(f, a) }, a)
			if err != nil {
				t.Fatalf("Auto(%v): %v", tc.args, err)
			}
			gotDir := tc.p.newBackendDir(a)
			if gotDir != filepath.FromSlash(tc.wantDir) {
				t.Errorf("dir = %q, want %q", gotDir, tc.wantDir)
			}
			if a.Str("nbName") != tc.wantName {
				t.Errorf("nbName = %q, want %q", a.Str("nbName"), tc.wantName)
			}
		})
	}
}

func answerErr(t *testing.T, info *scaffold.Info, args ...string) error {
	t.Helper()
	c, err := parse(append(args, "-y"))
	if err != nil {
		return err
	}
	f, init, err := c.request()
	if err != nil {
		return err
	}
	p := &place{cwd: t.TempDir(), root: "/shop/api/shopd", infos: map[string]*scaffold.Info{"/shop/api/shopd": info}}
	return prompt.Auto(func(a *prompt.Answers) []prompt.Step { return p.steps(f, a) }, prompt.NewAnswers(init))
}

func TestRouteQueryMerge(t *testing.T) {
	// Path query shorthand + --query override merges in order without dropping or duplicating.
	a := answer(t, shopd(), "add", "route", "widgets", "GET", "/items?status&limit", "--query", "limit=int32")
	r, _ := route(a)
	want := []scaffold.Param{
		{Name: "status", In: "query", Type: "string"},
		{Name: "limit", In: "query", Type: "int32"},
	}
	if !reflect.DeepEqual(r.Params, want) {
		t.Errorf("override merge: got %+v, want %+v", r.Params, want)
	}

	// Override + additional --query flag + required.
	a = answer(t, shopd(), "add", "route", "widgets", "GET", "/items?status&limit", "--query", "limit=int32,required", "--query", "q=string")
	r, _ = route(a)
	want = []scaffold.Param{
		{Name: "status", In: "query", Type: "string"},
		{Name: "limit", In: "query", Type: "int32", Required: true},
		{Name: "q", In: "query", Type: "string"},
	}
	if !reflect.DeepEqual(r.Params, want) {
		t.Errorf("override+add merge: got %+v, want %+v", r.Params, want)
	}

	// --query name,required without =type preserves smart default (int for limit).
	a = answer(t, shopd(), "add", "route", "widgets", "GET", "/items?limit", "--query", "limit,required")
	r, _ = route(a)
	want = []scaffold.Param{
		{Name: "limit", In: "query", Type: "int", Required: true},
	}
	if !reflect.DeepEqual(r.Params, want) {
		t.Errorf("required-only override: got %+v, want %+v", r.Params, want)
	}

	// Duplicate in path shorthand is deduplicated.
	a = answer(t, shopd(), "add", "route", "widgets", "GET", "/items?status&status")
	r, _ = route(a)
	want = []scaffold.Param{
		{Name: "status", In: "query", Type: "string"},
	}
	if !reflect.DeepEqual(r.Params, want) {
		t.Errorf("dedup path shorthand: got %+v, want %+v", r.Params, want)
	}
}

func TestAddFeatureRelaxedNames(t *testing.T) {
	for _, name := range []string{"auth", "billing", "people", "checkin", "search", "health", "api_keys"} {
		a := answer(t, shopd(), "add", "feature", name)
		if a.Str("fName") != name {
			t.Errorf("feature %q: got %q", name, a.Str("fName"))
		}
	}
	for _, bad := range []struct {
		name string
		want string
	}{
		{"type", "Go keyword"},
		{"func", "Go keyword"},
		{"select", "Go keyword"},
		{"Widgets", "lowercase words"},
		{"01auth", "lowercase words"},
		{"api-keys", "lowercase words"},
		{"widgets", "exists already"},
	} {
		err := answerErr(t, shopd(), "add", "feature", bad.name)
		if err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("feature %q: got %v, want error containing %q", bad.name, err, bad.want)
		}
	}
}

func TestAddProblemDetailValidation(t *testing.T) {
	// Valid details pass upfront validation.
	for _, detail := range []string{"widget is archived", "OAuth token expired"} {
		a := answer(t, shopd(), "add", "problem", "widget-archived", "--detail", detail)
		if a.Str("pDetail") != detail {
			t.Errorf("detail %q: got %q", detail, a.Str("pDetail"))
		}
	}
	// Invalid details fail upfront before any file is touched.
	for _, tc := range []struct {
		slug, detail, want string
	}{
		{"widget-archived", "This widget cannot be modified.", "lowercase, no trailing punctuation"},
		{"widget-archived", "widget cannot be modified.", "lowercase, no trailing punctuation"},
		{"widget-archived", "widget cannot be modified!", "lowercase, no trailing punctuation"},
		{"widget-archived", "widget archived", "repeats the title"},
	} {
		err := answerErr(t, shopd(), "add", "problem", tc.slug, "--detail", tc.detail)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("detail %q: got %v, want error containing %q", tc.detail, err, tc.want)
		}
	}
}

func TestAddRouteUndeclaredSchemaAutoStub(t *testing.T) {
	root := t.TempDir()
	specDir := filepath.Join(root, "internal", "features", "widgets")
	err := os.MkdirAll(specDir, 0o750)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(filepath.Join(root, "api-spec.yml"), []byte("openapi: 3.1.0\ncomponents:\n  schemas:\n    UUID:\n      type: string\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(filepath.Join(specDir, "spec.yml"), []byte("paths: {}\ncomponents:\n  schemas:\n    Widget:\n      type: object\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	info := shopd()
	c, err := parse([]string{"add", "route", "widgets", "POST", "/widgets", "--body", "CreateWidget", "--response", "Widget", "-y"})
	if err != nil {
		t.Fatal(err)
	}
	f, init, err := c.request()
	if err != nil {
		t.Fatal(err)
	}
	p := &place{cwd: root, root: root, infos: map[string]*scaffold.Info{root: info}}
	a := prompt.NewAnswers(init)
	err = prompt.Auto(func(a *prompt.Answers) []prompt.Step { return p.steps(f, a) }, a)
	if err != nil {
		t.Fatalf("Auto failed for undeclared schema: %v", err)
	}
	o := routeOp(root, a, info)
	var sawSchemaChange bool
	for _, ch := range o.changes {
		if strings.Contains(ch.note, "+ schema CreateWidget") {
			sawSchemaChange = true
		}
		if strings.Contains(ch.note, "+ schema Widget") {
			t.Errorf("declared schema Widget should not be stubbed: %+v", ch)
		}
	}
	if !sawSchemaChange {
		t.Errorf("expected + schema CreateWidget in changes, got %+v", o.changes)
	}
	notes := o.notes()
	if len(notes) != 1 || !strings.Contains(notes[0], "stubbed schema CreateWidget") {
		t.Errorf("notes = %v, want stubbed schema CreateWidget note", notes)
	}

	// Same undeclared schema for body and response is deduplicated.
	r := scaffold.Route{Feature: "widgets", Body: "CreateWidget", Response: "CreateWidget"}
	if got := undeclaredSchemas(root, r, info, false); !reflect.DeepEqual(got, []string{"CreateWidget"}) {
		t.Errorf("dedup undeclaredSchemas = %v, want [CreateWidget]", got)
	}

	// Shared schema from api-spec.yml is not stubbed.
	r = scaffold.Route{Feature: "widgets", Response: "UUID"}
	if got := undeclaredSchemas(root, r, info, false); len(got) != 0 {
		t.Errorf("shared schema UUID should not be stubbed: %v", got)
	}

	// Invalid (non-PascalCase) undeclared schema fails upfront.
	err = answerErr(t, info, "add", "route", "widgets", "POST", "/widgets", "--body", "create_widget")
	if err == nil || !strings.Contains(err.Error(), "PascalCase") {
		t.Errorf("invalid schema name: got %v, want PascalCase error", err)
	}
}

func TestAddRouteScopeValidation(t *testing.T) {
	// Declared scope succeeds.
	a := answer(t, shopd(), "add", "route", "widgets", "GET", "/items", "--scope", "platform-only", "--response", "none")
	if r, _ := route(a); r.Scope != "platform-only" {
		t.Errorf("declared scope: got %q, want platform-only", r.Scope)
	}

	// Undeclared scope with known scopes fails upfront with actionable message.
	err := answerErr(t, shopd(), "add", "route", "widgets", "GET", "/items", "--scope", "widgets:write", "--response", "none")
	if err == nil || !strings.Contains(err.Error(), "x-before-handler.scopes") || !strings.Contains(err.Error(), "platform-only") {
		t.Errorf("undeclared scope (with known): got %v", err)
	}

	// Undeclared scope when no scopes exist yet fails upfront with example.
	noScopes := shopd()
	noScopes.Scopes = nil
	err = answerErr(t, noScopes, "add", "route", "widgets", "GET", "/items", "--scope", "widgets:write", "--response", "none")
	if err == nil || !strings.Contains(err.Error(), "x-before-handler.scopes") || !strings.Contains(err.Error(), "widgets:write: [insufficient-role]") {
		t.Errorf("undeclared scope (no scopes): got %v", err)
	}

	// Scope on public route fails upfront.
	err = answerErr(t, shopd(), "add", "route", "widgets", "GET", "/items", "--security", "public", "--scope", "platform-only", "--response", "none")
	if err == nil || !strings.Contains(err.Error(), "public route") {
		t.Errorf("public route with scope: got %v", err)
	}

	// Scope without auth part fails upfront.
	noAuth := shopd()
	noAuth.Schemes = nil
	err = answerErr(t, noAuth, "add", "route", "widgets", "GET", "/items", "--scope", "widgets:write", "--response", "none")
	if err == nil || !strings.Contains(err.Error(), "auth part") {
		t.Errorf("scope without auth: got %v", err)
	}

	// Scope with problems part off is allowed (no x-before-handler).
	noProblems := shopd()
	noProblems.Parts.Problems = false
	noProblems.Scopes = nil
	a = answer(t, noProblems, "add", "route", "widgets", "GET", "/items", "--scope", "widgets:write", "--response", "none")
	if r, _ := route(a); r.Scope != "widgets:write" {
		t.Errorf("scope without problems: got %q, want widgets:write", r.Scope)
	}
}

func TestNewBackendAndAppRejectGoKeywords(t *testing.T) {
	p := &place{cwd: t.TempDir(), infos: map[string]*scaffold.Info{}}
	for _, args := range [][]string{
		{"new", "backend", "type", "-y"},
		{"new", "app", "myapp", "--backend", "type", "-y"},
		{"new", "app", "myapp", "--backend", "func", "-y"},
	} {
		c, err := parse(args)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		flow, init, err := c.request()
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		a := prompt.NewAnswers(init)
		err = prompt.Auto(func(a *prompt.Answers) []prompt.Step { return p.steps(flow, a) }, a)
		if err == nil || !strings.Contains(err.Error(), "Go keyword") {
			t.Errorf("ts %s: got %v, want Go keyword error", strings.Join(args, " "), err)
		}
	}

	// ts new app type -y falls back its default backend name from "type" to "api".
	c, err := parse([]string{"new", "app", "type", "-y"})
	if err != nil {
		t.Fatal(err)
	}
	flow, init, err := c.request()
	if err != nil {
		t.Fatal(err)
	}
	a := prompt.NewAnswers(init)
	err = prompt.Auto(func(a *prompt.Answers) []prompt.Step { return p.steps(flow, a) }, a)
	if err != nil {
		t.Fatalf("ts new app type -y: %v", err)
	}
	if got := a.Str("appBackend"); got != "api" {
		t.Errorf("ts new app type -y: appBackend = %q, want api", got)
	}
}

func TestAddProblemConstraintSummaryEcho(t *testing.T) {
	info := shopd()
	a := answer(t, info, "add", "problem", "duplicate-widget",
		"--status", "409", "--detail", "widget name already exists",
		"--error", "ErrDuplicateWidget", "--constraint", "widgets_name_key")
	if got := a.Str("pConstraint"); got != "widgets_name_key" {
		t.Errorf("pConstraint = %q, want widgets_name_key", got)
	}
	steps := problemSteps(a, info)
	var constraintStep prompt.Step
	for _, st := range steps {
		if st.ID == "pConstraint" {
			constraintStep = st
		}
	}
	line := prompt.DoneLine(constraintStep, a)
	if !strings.Contains(line, "widgets_name_key") || strings.Contains(line, "(none)") {
		t.Errorf("DoneLine(pConstraint) = %q, want widgets_name_key (not (none))", line)
	}

	// Multiple --constraint flags echo comma-separated and validate each.
	a2 := answer(t, info, "add", "problem", "duplicate-widget",
		"--status", "409", "--detail", "widget name already exists",
		"--error", "ErrDuplicateWidget", "--constraint", "widgets_name_key", "--constraint", "widgets_slug_key")
	if got := a2.Str("pConstraint"); got != "widgets_name_key, widgets_slug_key" {
		t.Errorf("multi pConstraint = %q, want %q", got, "widgets_name_key, widgets_slug_key")
	}
}

func TestAddRouteInferredOpForOptionalAndIrregular(t *testing.T) {
	info := shopd()
	info.Features = append(info.Features, "people")

	a := answer(t, info, "add", "route", "widgets", "GET", "/widgets/{widget_id}/draft", "--optional", "--response", "Widget")
	if r, _ := route(a); r.Op != "getDraft" || !r.Optional {
		t.Errorf("--optional GET draft: op=%q optional=%v, want getDraft/true", r.Op, r.Optional)
	}

	a = answer(t, info, "add", "route", "widgets", "GET", "/widgets/{widget_id}/draft", "--one", "--response", "Widget")
	if r, _ := route(a); r.Op != "getDraft" || r.List || r.Optional {
		t.Errorf("--one GET draft: op=%q list=%v optional=%v, want getDraft/false/false", r.Op, r.List, r.Optional)
	}

	a = answer(t, info, "add", "route", "people", "GET", "/people/{person_id}", "--one", "--response", "Person")
	if r, _ := route(a); r.Op != "getPerson" {
		t.Errorf("GET /people/{person_id}: op=%q, want getPerson", r.Op)
	}
}

// testApp makes an app (go.work and justfile) in a temp folder.
func testApp(t *testing.T) (*scaffold.Workspace, string) {
	t.Helper()
	app := filepath.Join(t.TempDir(), "app")
	_, err := scaffold.NewApp(app, "", "first")
	if err != nil {
		t.Fatal(err)
	}
	w, err := scaffold.FindWorkspace(app)
	if err != nil {
		t.Fatal(err)
	}
	return w, app
}

func TestNewBackendExistingGoModMessage(t *testing.T) {
	_, app := testApp(t)
	dir := filepath.Join(app, "api", "payments")
	err := os.MkdirAll(dir, 0o750)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module github.com/acme/payments\n\ngo 1.27\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(app)
	err = runCLI([]string{"new", "backend", "payments", "--problems", "-y"})
	if err == nil || !strings.Contains(err.Error(), "go.mod already exists in api/payments") {
		t.Fatalf("ts new backend with an existing go.mod: got %v, want 'go.mod already exists in api/payments'", err)
	}
}

func TestStandaloneBackendIsRefused(t *testing.T) {
	t.Chdir(t.TempDir())
	err := runCLI([]string{"new", "backend", ".", "--name", "sa", "-y"})
	if err == nil || !strings.Contains(err.Error(), "run ts new app first") {
		t.Fatalf("ts new backend outside an app: got %v, want a refusal", err)
	}
}

func TestGenDisplaysBackendName(t *testing.T) {
	ws, app := testApp(t)
	dir := filepath.Join(app, "api", "poly1")
	_, err := scaffold.NewBackend(ws, dir, scaffold.BackendOptions{Name: "invoices", Parts: scaffold.Parts{Problems: true}})
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)

	oldStderr := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	genErr := genCmd(nil, true)
	_ = w.Close()
	os.Stderr = oldStderr
	if genErr != nil {
		t.Fatalf("genCmd(--spec-only): %v", genErr)
	}
	var buf strings.Builder
	b := make([]byte, 4096)
	for {
		n, readErr := r.Read(b)
		if n > 0 {
			buf.Write(b[:n])
		}
		if readErr != nil {
			break
		}
	}
	_ = r.Close()
	out := buf.String()
	if !strings.Contains(out, "invoices") || strings.Contains(out, "poly1") {
		t.Errorf("ts gen stderr = %q, want backend name 'invoices' (not dir 'poly1')", out)
	}
}

func TestAddFeatureNextSteps(t *testing.T) {
	repo := t.TempDir()
	root := filepath.Join(repo, "api", "yogurt")
	err := os.MkdirAll(root, 0o750)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("with db on from repo root", func(t *testing.T) {
		t.Chdir(repo)
		info := scaffold.Planned([]string{"db", "problems"})
		o := featureOp(root, "tasks", info)
		got := o.later()
		want := []string{
			"write the table in api/yogurt/db/migrations/001_create_tasks.sql",
			"a query in api/yogurt/db/queries/tasks.sql, ts gen",
			"ts add route tasks",
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("featureOp(db=true).later():\ngot  %q\nwant %q", got, want)
		}
	})

	t.Run("with db off from backend root", func(t *testing.T) {
		t.Chdir(root)
		info := scaffold.Planned([]string{"problems"})
		o := featureOp(root, "tasks", info)
		got := o.later()
		want := []string{
			"add Task's fields in models/tasks.go",
			"ts add route tasks",
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("featureOp(db=false).later():\ngot  %q\nwant %q", got, want)
		}
	})
}

func TestAddRouteEmptyModelNote(t *testing.T) {
	root := t.TempDir()
	specDir := filepath.Join(root, "internal", "features", "tasks")
	modelsDir := filepath.Join(root, "models")
	for _, d := range []string{specDir, modelsDir} {
		err := os.MkdirAll(d, 0o750)
		if err != nil {
			t.Fatal(err)
		}
	}
	err := os.WriteFile(filepath.Join(root, "api-spec.yml"), []byte("openapi: 3.1.0\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(filepath.Join(specDir, "spec.yml"), []byte("paths: {}\ncomponents:\n  schemas:\n    Task:\n      type: object\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)

	info := scaffold.Planned(nil)
	info.Features = []string{"tasks"}
	a := prompt.NewAnswers(map[string]any{
		"rFeature": "tasks",
		"rMethod":  "GET",
		"rPath":    "/tasks/{task_id}",
		"rOp":      "getTask",
		"rResp":    "Task",
		"rShape":   shapeOne,
		"rStatus":  "200",
	})

	// Empty model struct triggers a single By hand note.
	err = os.WriteFile(filepath.Join(modelsDir, "tasks.go"), []byte("package models\n\ntype Task struct{}\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	o := routeOp(root, a, info)
	notes := o.notes()
	wantNote := "model Task in models/tasks.go is still empty — add its fields"
	if len(notes) != 1 || notes[0] != wantNote {
		t.Errorf("empty model notes = %q, want [%q]", notes, wantNote)
	}

	// Once fields are added, no empty-model note is emitted.
	err = os.WriteFile(filepath.Join(modelsDir, "tasks.go"), []byte("package models\n\ntype Task struct {\n\tID string\n}\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	o = routeOp(root, a, info)
	if notes := o.notes(); len(notes) != 0 {
		t.Errorf("populated model notes = %q, want empty", notes)
	}
}

func TestAddDBAndNewAppNextSteps(t *testing.T) {
	repo := t.TempDir()
	root := filepath.Join(repo, "api", "yogurt")
	err := os.MkdirAll(root, 0o750)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)

	dbNext := partsOp(root, []string{"db"}).later()
	if len(dbNext) != 2 || !strings.Contains(dbNext[0], "api/yogurt/.example.env") || !strings.Contains(dbNext[1], "ts add migration") {
		t.Errorf("partsOp(db).later() = %q", dbNext)
	}

	p := &place{cwd: repo}
	a := prompt.NewAnswers(map[string]any{
		"appName":    "my-app",
		"appBackend": "yogurt",
		"appModule":  "yogurt",
		"appParts":   []string{"db", "cloudflare"},
	})
	appNext := p.newAppOp(a).next
	if len(appNext) != 3 || !strings.HasPrefix(appNext[0], "cd my-app and cp api/yogurt/.example.env") || appNext[1] != "just run yogurt" {
		t.Errorf("newAppOp.next = %q, want the .env first, then just run", appNext)
	}
	if !slices.Contains(appNext, "pnpm install, for the Worker in api/yogurt/cloudflare/") {
		t.Errorf("newAppOp.next = %q, want cloudflare pnpm install hint", appNext)
	}
}

func TestHelpTopics(t *testing.T) {
	t.Run("general help lists topics", func(t *testing.T) {
		for _, args := range [][]string{{"help"}, {"--help"}, {"-h"}} {
			out, err := captureStdout(t, func() error { return runCLI(args) })
			if err != nil {
				t.Fatalf("runCLI(%v): %v", args, err)
			}
			if !strings.Contains(out, "Topics: ") {
				t.Errorf("runCLI(%v) missing Topics line:\n%s", args, out)
			}
			for _, name := range topicNames() {
				if !strings.Contains(out, name) {
					t.Errorf("runCLI(%v) missing topic %q in usage", args, name)
				}
			}
		}
	})

	t.Run("all canonical topics via help and flags", func(t *testing.T) {
		wantSnippets := map[string]string{
			"models":     "x-go-type",
			"migrations": "+goose Up",
			"queries":    "sqlc",
			"ports":      "TaskRepo",
			"repo":       "database.One",
			"operations": "ErrNotImplemented",
			"spec":       "x-problems",
			"problems":   "problemgen check",
			"parts":      "cloudflare",
			"workflow":   "ts gen --fix",
			"env":        "just migrate",
			"routes":     "{items: [...]}",
			"features":   "vertical",
		}
		for topic, want := range wantSnippets {
			for _, args := range [][]string{{"help", topic}, {"--help", topic}, {"-h", topic}} {
				out, err := captureStdout(t, func() error { return runCLI(args) })
				if err != nil {
					t.Fatalf("runCLI(%v): %v", args, err)
				}
				if !strings.Contains(out, want) {
					t.Errorf("runCLI(%v) output missing %q:\n%s", args, want, out)
				}
			}
		}
	})
}

func TestHelpTopicAliasesAndErrors(t *testing.T) {
	t.Run("aliases and case insensitivity", func(t *testing.T) {
		aliases := map[string]string{
			"model":     "models",
			"migration": "migrations",
			"query":     "queries",
			"port":      "ports",
			"repos":     "repo",
			"op":        "operations",
			"operation": "operations",
			"problem":   "problems",
			"part":      "parts",
			"Models":    "models",
			"route":     "routes",
			"feature":   "features",
			"run":       "env",
		}
		for alias, canonical := range aliases {
			got, err := captureStdout(t, func() error { return runCLI([]string{"help", alias}) })
			if err != nil {
				t.Fatalf("runCLI(help %s): %v", alias, err)
			}
			want, err := captureStdout(t, func() error { return runCLI([]string{"help", canonical}) })
			if err != nil {
				t.Fatalf("runCLI(help %s): %v", canonical, err)
			}
			if got != want {
				t.Errorf("help %q did not match help %q", alias, canonical)
			}
		}
	})

	t.Run("unknown topic errors with available topics", func(t *testing.T) {
		for _, args := range [][]string{{"help", "bogus"}, {"--help", "bogus"}, {"-h", "bogus"}} {
			_, err := captureStdout(t, func() error { return runCLI(args) })
			if err == nil {
				t.Fatalf("runCLI(%v): expected error, got nil", args)
			}
			if !strings.Contains(err.Error(), `unknown help topic "bogus"`) {
				t.Errorf("runCLI(%v) err = %q, want unknown help topic message", args, err.Error())
			}
			for _, name := range topicNames() {
				if !strings.Contains(err.Error(), name) {
					t.Errorf("runCLI(%v) err = %q, missing available topic %q", args, err.Error(), name)
				}
			}
		}
	})
}

func TestHelpCommandPages(t *testing.T) {
	for _, args := range [][]string{
		{"help", "add", "route"}, {"add", "route", "--help"}, {"add", "route", "-h"},
		{"add", "route", "help"}, {"add", "route", "todos", "GET", "/x", "--help"},
	} {
		out, err := captureStdout(t, func() error { return runCLI(args) })
		if err != nil {
			t.Fatalf("runCLI(%v): %v", args, err)
		}
		for _, want := range []string{"ts add route", "ts writes:", "You write:", "--response", "answers 501"} {
			if !strings.Contains(out, want) {
				t.Errorf("runCLI(%v) lacks %q:\n%s", args, want, out)
			}
		}
	}
	for _, args := range [][]string{{"add", "help"}, {"help", "add"}, {"add", "--help"}} {
		out, err := captureStdout(t, func() error { return runCLI(args) })
		if err != nil {
			t.Fatalf("runCLI(%v): %v", args, err)
		}
		if !strings.Contains(out, "ts add route") || !strings.Contains(out, "ts add feature") {
			t.Errorf("runCLI(%v) should list the add commands:\n%s", args, out)
		}
	}
	_, err := captureStdout(t, func() error { return runCLI([]string{"help", "rotues"}) })
	if err == nil || !strings.Contains(err.Error(), "did you mean: ts help routes?") {
		t.Errorf("help rotues: %v, want a suggestion", err)
	}
}

// Every command in the README's command table has a help page.
func TestEveryCommandHasAHelpPage(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	row := regexp.MustCompile("(?m)^\\| `ts ([a-z ]+?)(?: \\[[^`]*)?` \\|")
	n := 0
	for _, m := range row.FindAllStringSubmatch(string(readme), -1) {
		n++
		words := strings.Fields(m[1])
		if _, ok := lookupCommand(words); ok {
			continue
		}
		if _, ok := lookupHelpTopic(m[1]); ok {
			continue
		}
		if len(words) == 1 {
			if _, ok := groupPage(words[0]); ok {
				continue
			}
		}
		t.Errorf("README lists ts %s, which has no help page", m[1])
	}
	if n < 5 {
		t.Fatalf("found %d commands in the README's table; is the pattern stale?", n)
	}
	for _, c := range commands {
		if c.path != "help" && c.page() == "" {
			t.Errorf("ts %s has an empty page", c.path)
		}
	}
}

func TestFlagSuggestions(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"add", "route", "x", "GET", "/x", "--", "op", "listX", "-y"}, `unknown flag "--" — did you mean --op? (no space after --)`},
		{[]string{"add", "route", "x", "GET", "/x", "--oop", "a"}, "unknown flag --oop — did you mean --op?"},
		{[]string{"add", "route", "x", "GET", "/x", "--respnse", "X"}, "did you mean --response?"},
		{[]string{"add", "feature", "x", "--status", "200", "-y"}, "--status isn't a flag of ts add feature; see ts help add feature"},
		{[]string{"new", "app", "x", "--op", "y", "-y"}, "--op isn't a flag of ts new app"},
		{[]string{"gen", "--zzzzzz"}, "unknown flag --zzzzzz; see ts help"},
		{[]string{"add", "x", "--"}, "unknown flag --; see ts help"},
	} {
		err := runCLI(c.args)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("ts %s: %v, want %q", strings.Join(c.args, " "), err, c.want)
		}
	}
}

func TestNextLinesShape(t *testing.T) {
	o := op{more: "workflow"}
	got := nextLines(o, []string{"write the table", "a query, ts gen", "ts add route todos", "a fourth"})
	want := []string{"Done. Next: write the table", "  then:  a query, ts gen, ts add route todos", "  more:  ts status · ts help workflow"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("nextLines:\ngot  %q\nwant %q", got, want)
	}
	o.done = func() string { return "POST /todos answers 501 Not Implemented until you write it:" }
	got = nextLines(o, []string{"operations.go  CreateTodo"})
	if len(got) != 3 || got[1] != "  operations.go  CreateTodo" {
		t.Errorf("nextLines with done: %q", got)
	}
}
