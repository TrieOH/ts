package gluegen

import (
	"go/types"
	"testing"
)

func TestParamName(t *testing.T) {
	for in, want := range map[string]string{"GadgetId": "gadgetID", "WidgetId": "widgetID", "Url": "url", "ApiKey": "apiKey", "APIKey": "apiKey", "ProjectIdQuery": "projectIDQuery", "Type": "Type", "Ctx": "Ctx", "Body": "Body", "q": "q", "Limit": "limit"} {
		if got := paramName(in); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
}

func TestZero(t *testing.T) {
	pkg := types.NewPackage("example.com/m", "m")
	named := types.NewNamed(types.NewTypeName(0, pkg, "Thing", nil), types.NewStruct(nil, nil), nil)
	q := func(p *types.Package) string { return p.Name() }
	for _, c := range []struct {
		typ  types.Type
		want string
	}{
		{types.NewPointer(named), "nil"},
		{types.NewSlice(named), "nil"},
		{named, "m.Thing{}"},
		{types.Typ[types.String], `""`},
		{types.Typ[types.Int64], "0"},
		{types.Typ[types.Bool], "false"},
	} {
		if got := zero(c.typ, q); got != c.want {
			t.Errorf("%s: got %s, want %s", types.TypeString(c.typ, q), got, c.want)
		}
	}
}

func TestDeepUnaliasAndGeneratedIn(t *testing.T) {
	models := types.NewPackage("example.com/m/models", "models")
	api := types.NewPackage("example.com/m/internal/openapi", "openapi")
	todo := types.NewNamed(types.NewTypeName(0, models, "Todo", nil), types.NewStruct(nil, nil), nil)
	alias := types.NewAlias(types.NewTypeName(0, api, "Todo", nil), todo)
	q := func(p *types.Package) string { return p.Name() }
	got := deepUnalias(types.NewSlice(alias))
	if s := types.TypeString(got, q); s != "[]models.Todo" {
		t.Errorf("deepUnalias([]openapi.Todo) = %s, want []models.Todo", s)
	}
	if n := generatedIn(got, "example.com/m"); n != nil {
		t.Errorf("[]models.Todo: generatedIn = %v, want nil", n)
	}
	gen := types.NewNamed(types.NewTypeName(0, api, "Envelope", nil), types.NewStruct(nil, nil), nil)
	if n := generatedIn(types.NewPointer(types.NewSlice(gen)), "example.com/m"); n != gen {
		t.Errorf("*[]openapi.Envelope: generatedIn = %v, want openapi.Envelope", n)
	}
}
