package main

import (
	"reflect"
	"testing"

	"github.com/TrieOH/ts/internal/prompt"
	"github.com/TrieOH/ts/internal/scaffold"
)

// answer runs the command line's flow with -y against a Backend described
// by info, as ts would.
func answer(t *testing.T, info *scaffold.Info, args ...string) (*place, flowName, *prompt.Answers) {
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
	return p, f, a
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
	_, _, a := answer(t, shopd(), "add", "route", "widgets", "post", "/shops/{shop_id}/widgets/{widget_id}/parts?dry_run",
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
	_, _, a := answer(t, shopd(), "add", "route", "widgets", "GET", "/widgets/{widget_id}?project_id&page")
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
	_, _, a = answer(t, shopd(), "add", "route", "widgets", "POST", "/widgets", "--response", "none")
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
		_, _, a := answer(t, shopd(), append([]string{"add", "route", "widgets", "GET"}, c.args...)...)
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
	if _, err := parse([]string{"--nope"}); err == nil {
		t.Error("an unknown flag was accepted")
	}
	if _, err := parse([]string{"add", "route", "--op"}); err == nil {
		t.Error("a flag without its value was accepted")
	}
}
