package gluegen

import (
	"errors"
	"fmt"
	"go/types"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/TrieOH/ts/internal/layout"
)

const httpcachePkg = "github.com/TrieOH/ts/kit/httpcache"

// tagCall is one entry of x-cache-tags or x-cache-purge: a name, and what it's
// about. Each argument is a tagArg: a request input (edition_id), a field of
// the result (res.edition_id), or a word in quotes ("terms").
var (
	tagCall = regexp.MustCompile(`^([A-Z]\w*)(?:\((.+)\))?$`)
	tagArg  = regexp.MustCompile(`^(res\.)?(\w+)$`)
	tagWord = regexp.MustCompile(`^["']([\w-]+)["']$`)
)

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
	n, err := parseName(entry)
	if err != nil {
		return "", err
	}
	path := g.w.module + "/" + layout.CacheTagsDir
	g.imps[path] = filepath.Base(path)
	name := filepath.Base(path) + "." + n.name
	if len(n.about) == 0 {
		return name, nil
	}
	args := make([]string, len(n.about))
	for i, arg := range n.about {
		args[i], err = g.tagArg(n.name, arg, result)
		if err != nil {
			return "", err
		}
	}
	return name + "(" + strings.Join(args, ", ") + ")", nil
}

// tagArg is the expression of one thing the name called tag is about.
func (g *gen) tagArg(tag, arg string, result types.Type) (string, error) {
	if m := tagWord.FindStringSubmatch(arg); m != nil {
		return strconv.Quote(m[1]), nil
	}
	m := tagArg.FindStringSubmatch(arg)
	if m == nil {
		return "", fmt.Errorf("%q is neither an input, a res.field nor a word in quotes", arg)
	}
	candidates := g.srcs
	if m[1] != "" {
		candidates = resultFields(result)
	}
	for _, s := range candidates {
		if norm(s.name) != norm(m[2]) {
			continue
		}
		if !nameable(s.typ) {
			return "", fmt.Errorf("%s is a %s, and %s takes an id, a number or a word", m[2], types.TypeString(s.typ, nil), tag)
		}
		return s.expr, nil
	}
	return "", fmt.Errorf("neither the request nor the result has a %s", m[2])
}

// nameable reports whether a cache name can be about a t (httpcache.Key).
func nameable(t types.Type) bool {
	if p, ok := types.Unalias(t).(*types.Pointer); ok {
		switch e := types.Unalias(p.Elem()).(type) {
		case *types.Basic:
			return nameable(e)
		case *types.Named:
			return types.TypeString(e, nil) == "uuid.UUID"
		}
		return false
	}
	switch u := t.Underlying().(type) {
	case *types.Basic:
		switch u.Kind() { //nolint:exhaustive // the others aren't httpcache.Key's
		case types.String, types.Int, types.Int32, types.Int64:
			return true
		}
	case *types.Array:
		b, ok := u.Elem().Underlying().(*types.Basic)
		return ok && b.Kind() == types.Byte && u.Len() == 16
	}
	return false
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
