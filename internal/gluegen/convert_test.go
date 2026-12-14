package gluegen

import (
	"go/token"
	"go/types"
	"testing"
)

func named(pkg *types.Package, name string, under types.Type) *types.Named {
	return types.NewNamed(types.NewTypeName(token.NoPos, pkg, name, nil), under, nil)
}

func TestConvert(t *testing.T) {
	models := types.NewPackage("shopd/models", "models")
	api := types.NewPackage("shopd/internal/openapi", "openapi")
	id := types.NewField(token.NoPos, models, "ID", types.Typ[types.Int64], false)
	label := named(models, "Label", types.NewStruct([]*types.Var{id}, nil))
	// type GetLabel200JSONResponse Label: the model's own shape, one field.
	one := named(api, "GetLabel200JSONResponse", label.Underlying())
	items := types.NewField(token.NoPos, api, "Items", types.NewSlice(label), false)
	envelope := named(api, "ListLabels200JSONResponse", types.NewStruct([]*types.Var{items}, nil))

	for name, c := range map[string]struct {
		r, s types.Type
		want string
	}{
		"one-field model, by pointer": {types.NewPointer(label), one, "R(*res)"},
		"one-field model, by value":   {label, one, "R(res)"},
		"envelope":                    {types.NewSlice(label), envelope, "R{Items: res}"},
	} {
		got, ok := convert(c.r, c.s, "R")
		if !ok || got != c.want {
			t.Errorf("%s: convert = %q, %v; want %q", name, got, ok, c.want)
		}
	}
}
