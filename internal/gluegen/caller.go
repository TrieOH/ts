package gluegen

import (
	"errors"
	"fmt"
	"go/types"
	"strings"
)

// callerParam is the Operations parameter the handler fills with who is
// calling, instead of with something the request says.
const callerParam = "caller"

// caller is the expression that reads the caller of type t from ctx: the one
// exported func(context.Context) (T, error) in T's own package, like
// idx.RequireIdentity for *idx.Identity. An operation takes the whole identity,
// not its ID, so it can use more of it later without a new signature.
func (g *gen) caller(t types.Type, secured bool) (string, error) {
	if !secured {
		return "", errors.New("it takes a caller, but its security lets anyone call it")
	}
	own := t
	if p, ok := own.(*types.Pointer); ok {
		own = p.Elem()
	}
	n, ok := types.Unalias(own).(*types.Named)
	if !ok || n.Obj().Pkg() == nil {
		return "", fmt.Errorf("caller is a %s: take the whole identity", types.TypeString(t, nil))
	}
	p := n.Obj().Pkg()
	var found []string
	for _, name := range p.Scope().Names() {
		fn, ok := p.Scope().Lookup(name).(*types.Func)
		if ok && fn.Exported() && resolves(fn.Type().(*types.Signature), t) {
			found = append(found, name)
		}
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("caller is a %s, and package %s has no func(context.Context) (%s, error) to read it with; take the whole identity",
			types.TypeString(t, nil), p.Path(), types.TypeString(t, (*types.Package).Name))
	case 1:
		return g.name(p, found[0]) + "(ctx)", nil
	}
	return "", fmt.Errorf("package %s has several ways to read the caller: %s", p.Path(), strings.Join(found, ", "))
}

// resolves reports whether sig is func(context.Context) (t, error).
func resolves(sig *types.Signature, t types.Type) bool {
	return sig.TypeParams() == nil && !sig.Variadic() &&
		sig.Params().Len() == 1 && types.TypeString(sig.Params().At(0).Type(), nil) == "context.Context" &&
		sig.Results().Len() == 2 && types.Identical(sig.Results().At(0).Type(), t) &&
		types.TypeString(sig.Results().At(1).Type(), nil) == "error"
}

// name is a package's identifier as the handlers file writes it.
func (g *gen) name(p *types.Package, id string) string {
	if q := g.qual(p); q != "" {
		return q + "." + id
	}
	return id
}
