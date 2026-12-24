package gluegen

import (
	"errors"
	"fmt"
	"go/types"
	"regexp"
	"strings"

	"github.com/TrieOH/ts/internal/layout"
)

const httpcachePkg = "github.com/TrieOH/ts/kit/httpcache"

// tagCall is one entry of x-cache-tags or x-cache-purge: a name of
// internal/cachetags and, when it's a function, its argument. The argument is
// a request input (edition_id) or a field of the result (res.edition_id).
var tagCall = regexp.MustCompile(`^([A-Z]\w*)(?:\((res\.)?(\w+)\))?$`)

// errTag is a cache tag the spec gets wrong. It fails the run: no handler
// written by hand would fix it.
var errTag = errors.New("cache tag")

// hooks are the lines of an operation's x-cache-tags and x-cache-purge.
func (g *gen) hooks(spec operation, sig *types.Signature) (string, error) {
	var result types.Type
	if sig.Results().Len() == 2 {
		result = sig.Results().At(0).Type()
	}
	tag, err := g.cache("Tag", spec.tags, result)
	if err != nil {
		return "", err
	}
	purge, err := g.cache("Purge", spec.purges, result)
	return tag + purge, err
}

// cache is the line that names what a response holds (Tag) or what a write
// changed (Purge), after the operation succeeded. result is its result type,
// nil when it only returns an error.
func (g *gen) cache(call string, entries []string, result types.Type) (string, error) {
	if len(entries) == 0 {
		return "", nil
	}
	if g.w.cachetags == nil {
		return "", fmt.Errorf("%w: the backend has no %s", errTag, layout.CacheTagsDir)
	}
	args := []string{"ctx"}
	for _, e := range entries {
		arg, err := g.tag(e, result)
		if err != nil {
			return "", fmt.Errorf("%w %s: %w", errTag, e, err)
		}
		args = append(args, arg)
	}
	g.imps[httpcachePkg] = "httpcache"
	return "httpcache." + call + "(" + strings.Join(args, ", ") + ")\n", nil
}

func (g *gen) tag(entry string, result types.Type) (string, error) {
	m := tagCall.FindStringSubmatch(entry)
	if m == nil {
		return "", errors.New("write it as Name, Name(input) or Name(res.field)")
	}
	obj := g.w.cachetags.Scope().Lookup(m[1])
	if obj == nil {
		return "", fmt.Errorf("%s has no %s", layout.CacheTagsDir, m[1])
	}
	name := g.name(g.w.cachetags, m[1])
	fn, isFunc := obj.(*types.Func)
	if isFunc != (m[3] != "") {
		return "", fmt.Errorf("%s takes %s", m[1], map[bool]string{true: "one argument", false: "no argument"}[isFunc])
	}
	if !isFunc {
		return name, nil
	}
	sig := fn.Type().(*types.Signature)
	if sig.Params().Len() != 1 {
		return "", fmt.Errorf("%s takes %d arguments, and a tag has one", m[1], sig.Params().Len())
	}
	candidates := g.srcs
	if m[2] != "" {
		candidates = resultFields(result)
	}
	for _, s := range candidates {
		if norm(s.name) != norm(m[3]) {
			continue
		}
		switch fit(s.typ, sig.Params().At(0).Type()) {
		case "as":
			return name + "(" + s.expr + ")", nil
		case "addr":
			return name + "(&" + s.expr + ")", nil
		}
		return "", fmt.Errorf("%s is a %s, and %s takes a %s", m[3], types.TypeString(s.typ, nil), m[1], types.TypeString(sig.Params().At(0).Type(), nil))
	}
	return "", fmt.Errorf("neither the request nor the result has a %s", m[3])
}

// resultFields are the fields of the operation's result, a struct or a
// pointer to one.
func resultFields(t types.Type) []*source {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	if t == nil {
		return nil
	}
	st, ok := t.Underlying().(*types.Struct)
	if !ok {
		return nil
	}
	var out []*source
	for f := range st.Fields() {
		out = append(out, &source{expr: "res." + f.Name(), name: f.Name(), typ: f.Type()})
	}
	return out
}
