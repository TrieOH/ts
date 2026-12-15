package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"reflect"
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

	// Inside a backend: day-2 backend commands first, create commands at bottom.
	inBackend := &place{root: "/repo/api/shopd", ws: &scaffold.Workspace{Root: "/repo"}}
	got := optionValues(inBackend)
	wantBackend := []string{flowRoute, flowFeature, flowProblem, flowMigration, flowParts, flowGen, flowNewBE, flowNewApp, flowHelp}
	if !reflect.DeepEqual(got, wantBackend) {
		t.Errorf("inside backend menu = %v, want %v", got, wantBackend)
	}

	// Inside a workspace/repo root with no backends yet: gen and new backend first, then new app and help.
	inWorkspace := &place{ws: &scaffold.Workspace{Root: "/repo"}}
	got = optionValues(inWorkspace)
	wantWS := []string{flowGen, flowNewBE, flowNewApp, flowHelp}
	if !reflect.DeepEqual(got, wantWS) {
		t.Errorf("inside workspace (no backends) menu = %v, want %v", got, wantWS)
	}

	// Inside a workspace/repo root with backends below: gen and new backend first, new app and help at bottom.
	inRepoWithBackends := &place{ws: &scaffold.Workspace{Root: "/repo"}, below: []string{"/repo/api/shopd"}}
	got = optionValues(inRepoWithBackends)
	if len(got) < 4 || got[0] != flowGen || got[1] != flowNewBE || got[len(got)-2] != flowNewApp || got[len(got)-1] != flowHelp {
		t.Errorf("inside repo with backends menu = %v, want gen & new-backend first and new-app & help last", got)
	}

	// Elsewhere / empty dir: Create a new app first.
	elsewhere := &place{cwd: t.TempDir()}
	got = optionValues(elsewhere)
	if len(got) == 0 || got[0] != flowNewApp {
		t.Errorf("elsewhere menu = %v, want %s first", got, flowNewApp)
	}
}

func TestMissingBackendWithYes(t *testing.T) {
	want := "no Backend here: run this inside a Backend folder (one with api-spec.yml)"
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
		p := &place{cwd: t.TempDir(), ws: &scaffold.Workspace{Root: "/repo"}, below: []string{"/repo/api/shopd"}}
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

func TestNewBackendDirAndStandaloneResolution(t *testing.T) {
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
			p:        &place{cwd: "/repo", ws: ws},
			args:     []string{"new", "backend", "billing", "-y"},
			wantDir:  "/repo/api/billing",
			wantName: "billing",
		},
		{
			name:     "bare name inside api/ stays in api/<name>",
			p:        &place{cwd: "/repo/api", ws: ws},
			args:     []string{"new", "backend", "billing", "-y"},
			wantDir:  "/repo/api/billing",
			wantName: "billing",
		},
		{
			name:     "bare name inside sibling backend goes to ws/api/<name>",
			p:        &place{cwd: "/repo/api/shopd", ws: ws},
			args:     []string{"new", "backend", "billing", "-y"},
			wantDir:  "/repo/api/billing",
			wantName: "billing",
		},
		{
			name:     "explicit custom path honored",
			p:        &place{cwd: "/repo", ws: ws},
			args:     []string{"new", "backend", "services/orders", "-y"},
			wantDir:  "/repo/services/orders",
			wantName: "orders",
		},
		{
			name:     "explicit ./billing honored",
			p:        &place{cwd: "/repo", ws: ws},
			args:     []string{"new", "backend", "./billing", "-y"},
			wantDir:  "/repo/billing",
			wantName: "billing",
		},
		{
			name:     "explicit api/billing honored",
			p:        &place{cwd: "/repo", ws: ws},
			args:     []string{"new", "backend", "api/billing", "-y"},
			wantDir:  "/repo/api/billing",
			wantName: "billing",
		},
		{
			name:     "standalone dot derives name from cwd basename",
			p:        &place{cwd: "/tmp/orders"},
			args:     []string{"new", "backend", ".", "-y"},
			wantDir:  "/tmp/orders",
			wantName: "orders",
		},
		{
			name:     "standalone dot sanitizes hyphenated cwd basename",
			p:        &place{cwd: "/tmp/my-orders"},
			args:     []string{"new", "backend", ".", "-y"},
			wantDir:  "/tmp/my-orders",
			wantName: "myorders",
		},
		{
			name:     "standalone dot with explicit --name",
			p:        &place{cwd: "/tmp/my-svc"},
			args:     []string{"new", "backend", ".", "--name", "orders", "-y"},
			wantDir:  "/tmp/my-svc",
			wantName: "orders",
		},
		{
			name:     "standalone bare name without go.work defaults to api/<name>",
			p:        &place{cwd: "/tmp/poly"},
			args:     []string{"new", "backend", "billing", "-y"},
			wantDir:  "/tmp/poly/api/billing",
			wantName: "billing",
		},
		{
			name:     "standalone explicit ./billing without go.work",
			p:        &place{cwd: "/tmp/poly"},
			args:     []string{"new", "backend", "./billing", "-y"},
			wantDir:  "/tmp/poly/billing",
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
