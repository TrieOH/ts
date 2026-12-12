package gluegen

import (
	"go/types"
	"testing"
)

func TestParamName(t *testing.T) {
	for in, want := range map[string]string{"GadgetId": "gadgetId", "Type": "Type", "Ctx": "Ctx", "Body": "Body", "q": "q"} {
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
