package problemgen

import (
	"fmt"
	"go/ast"
	"go/types"
	"slices"

	"github.com/TrieOH/ts/internal/layout"

	"golang.org/x/tools/go/packages"
)

// rule is one case of the Backend's mapper: an error carrying id answers
// slugs. A rule with a further condition (errors.As(err, &e) && e.Op ==
// "x") may not answer, so later rules still apply.
type rule struct {
	id        string
	slugs     []string
	exclusive bool
}

// mapperRules reads the mapper problems.Mapper builds, in the order it
// tries them: the Backend's own errmap.Problem, then the generated typed
// and named errors, then the shared cases.
func mapperRules(module string, pkgs []*packages.Package, slugOf map[string]string) ([]rule, error) {
	var errmap, probs *packages.Package
	packages.Visit(pkgs, nil, func(p *packages.Package) {
		switch p.PkgPath {
		case module + "/" + layout.AppDir + "/errmap":
			errmap = p
		case module + "/" + layout.ProblemsDir:
			probs = p
		}
	})
	if probs == nil {
		return nil, fmt.Errorf("%s/%s isn't generated: run problemgen first", module, layout.ProblemsDir)
	}
	r := &ruleReader{slugOf: slugOf, probsPath: probs.PkgPath, funcs: map[string]*ast.FuncDecl{}}
	for _, p := range []*packages.Package{errmap, probs} {
		if p == nil {
			continue
		}
		for _, f := range p.Syntax {
			for _, d := range f.Decls {
				if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv == nil {
					r.funcs[p.PkgPath+"."+fd.Name.Name] = fd
				}
			}
		}
	}
	var rules []rule
	if errmap != nil {
		rules = append(rules, r.function(errmap, "Problem")...)
	}
	rules = append(rules, r.function(probs, "typed")...)
	rules = append(rules, r.table(probs, "named")...)
	rules = append(rules, r.function(probs, "shared")...)
	rules = append(rules, r.table(probs, "sharedSentinels")...)
	return rules, r.err
}

type ruleReader struct {
	slugOf    map[string]string // constructor name -> slug
	probsPath string
	funcs     map[string]*ast.FuncDecl
	err       error
}

// function reads the cases of a mapper func: switch cases and if
// statements on errors.Is, errors.As and errors.AsType.
func (r *ruleReader) function(p *packages.Package, name string) []rule {
	fd := r.funcs[p.PkgPath+"."+name]
	if fd == nil {
		return nil
	}
	var rules []rule
	for _, stmt := range fd.Body.List {
		switch s := stmt.(type) {
		case *ast.SwitchStmt:
			if s.Tag != nil {
				continue
			}
			for _, cc := range s.Body.List {
				clause := cc.(*ast.CaseClause)
				for _, cond := range clause.List {
					rules = append(rules, r.cases(p, cond, nil, clause.Body)...)
				}
			}
		case *ast.IfStmt:
			rules = append(rules, r.cases(p, s.Cond, s.Init, s.Body.List)...)
		}
	}
	return rules
}

// cases is the rule a condition and its body make.
func (r *ruleReader) cases(p *packages.Package, cond ast.Expr, init ast.Stmt, body []ast.Stmt) []rule {
	var ids []string
	extra := false
	var conj []ast.Expr
	flattenAnd(cond, &conj)
	for _, c := range conj {
		id := r.matchID(p, c, init)
		if id == "" {
			extra = true
			continue
		}
		ids = append(ids, id)
	}
	if len(ids) != 1 {
		if len(ids) > 1 {
			r.err = fmt.Errorf("%s: a mapper case matching two errors isn't supported", p.Fset.Position(cond.Pos()))
		}
		return nil
	}
	slugs := r.slugs(p, body, map[*ast.FuncDecl]bool{})
	if len(slugs) == 0 {
		return nil
	}
	return []rule{{id: ids[0], slugs: slugs, exclusive: !extra}}
}

func flattenAnd(e ast.Expr, out *[]ast.Expr) {
	if b, ok := e.(*ast.BinaryExpr); ok && b.Op.String() == "&&" {
		flattenAnd(b.X, out)
		flattenAnd(b.Y, out)
		return
	}
	if p, ok := e.(*ast.ParenExpr); ok {
		flattenAnd(p.X, out)
		return
	}
	*out = append(*out, e)
}

// matchID is the identity an errors.Is / errors.As / errors.AsType test
// matches: a named error var or a type. `ok` from an AsType init counts.
func (r *ruleReader) matchID(p *packages.Package, c ast.Expr, init ast.Stmt) string {
	if id, ok := c.(*ast.Ident); ok {
		return r.initMatch(p, id, init)
	}
	call, ok := c.(*ast.CallExpr)
	if !ok {
		return ""
	}
	fun := call.Fun
	var typeArg ast.Expr
	if ix, ok := fun.(*ast.IndexExpr); ok {
		fun, typeArg = ix.X, ix.Index
	}
	sel, ok := fun.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	obj, ok := p.TypesInfo.Uses[sel.Sel].(*types.Func)
	if !ok || obj.Pkg() == nil || obj.Pkg().Path() != "errors" {
		return ""
	}
	switch obj.Name() {
	case "Is":
		if len(call.Args) == 2 {
			if v := errVar(p.TypesInfo, call.Args[1]); v != nil {
				return varID(v)
			}
		}
	case "As":
		if len(call.Args) == 2 {
			if u, ok := call.Args[1].(*ast.UnaryExpr); ok {
				if t := p.TypesInfo.TypeOf(u.X); t != nil {
					return typeID(t)
				}
			}
		}
	case "AsType":
		if typeArg != nil {
			return typeID(p.TypesInfo.TypeOf(typeArg))
		}
	}
	return ""
}

// initMatch is the test an `if e, ok := errors.AsType[T](err); ok` makes.
func (r *ruleReader) initMatch(p *packages.Package, ok *ast.Ident, init ast.Stmt) string {
	as, isAssign := init.(*ast.AssignStmt)
	if !isAssign || len(as.Rhs) != 1 || len(as.Lhs) != 2 {
		return ""
	}
	if lhs, isIdent := as.Lhs[1].(*ast.Ident); isIdent && lhs.Name == ok.Name {
		return r.matchID(p, as.Rhs[0], nil)
	}
	return ""
}

// slugs are the problems a case body can return: the constructors it
// calls, through the helpers it calls.
func (r *ruleReader) slugs(p *packages.Package, body []ast.Stmt, seen map[*ast.FuncDecl]bool) []string {
	var out []string
	for _, stmt := range body {
		ast.Inspect(stmt, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			var id *ast.Ident
			switch f := call.Fun.(type) {
			case *ast.Ident:
				id = f
			case *ast.SelectorExpr:
				id = f.Sel
			default:
				return true
			}
			fn, ok := p.TypesInfo.Uses[id].(*types.Func)
			if !ok || fn.Pkg() == nil {
				return true
			}
			key := fn.Pkg().Path() + "." + fn.Name()
			if fn.Pkg().Path() == r.probsPath {
				if slug, ok := r.slugOf[fn.Name()]; ok && !slices.Contains(out, slug) {
					out = append(out, slug)
					return true
				}
			}
			if decl := r.funcs[key]; decl != nil && !seen[decl] {
				seen[decl] = true
				for _, s := range r.slugs(p, decl.Body.List, seen) {
					if !slices.Contains(out, s) {
						out = append(out, s)
					}
				}
			}
			return true
		})
	}
	return out
}

// table reads a []sentinel{{target, Constructor}} table.
func (r *ruleReader) table(p *packages.Package, name string) []rule {
	var rules []rule
	for _, f := range p.Syntax {
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok || len(vs.Names) != 1 || vs.Names[0].Name != name || len(vs.Values) != 1 {
					continue
				}
				lit, ok := vs.Values[0].(*ast.CompositeLit)
				if !ok {
					continue
				}
				for _, elt := range lit.Elts {
					pair, ok := elt.(*ast.CompositeLit)
					if !ok || len(pair.Elts) != 2 {
						continue
					}
					v := errVar(p.TypesInfo, pair.Elts[0])
					ctor, ok := pair.Elts[1].(*ast.Ident)
					if v == nil || !ok {
						continue
					}
					if slug, ok := r.slugOf[ctor.Name]; ok {
						rules = append(rules, rule{id: varID(v), slugs: []string{slug}, exclusive: true})
					}
				}
			}
		}
	}
	return rules
}

// answer is the problems one concrete error gets: the first exclusive
// rule it matches, and every conditional one before it. An error no rule
// matches is a 500, which every operation lists already.
func answer(rules []rule, a alt) []string {
	var out []string
	for _, r := range rules {
		if !slices.Contains(a, r.id) {
			continue
		}
		for _, s := range r.slugs {
			if !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
		if r.exclusive {
			break
		}
	}
	return out
}
