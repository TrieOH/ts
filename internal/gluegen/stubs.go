package gluegen

import (
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TrieOH/ts/internal/edits"
	"github.com/TrieOH/ts/internal/layout"
)

// The markers Stub writes on a stub, matched exactly so that clean never
// touches a comment the user wrote.
const (
	stubDocSuffix = " is a stub written by ts add route: it answers 501 until you write it."
	stubNolint    = "//nolint:revive // a stub until written"
)

// StubInfo is an Operations method that is still a stub, or was one: it
// still carries the markers Stub wrote.
type StubInfo struct {
	Feature string
	Method  string
	File    string // absolute
	Line    int
	// Written is true once the method no longer answers 501 but still
	// carries a stub marker (ts clean strips them).
	Written bool
}

// Name is feature.Method.
func (s StubInfo) Name() string { return s.Feature + "." + s.Method }

// FindStubs reads every feature's Go files (not their types: it's fast and
// works on code that doesn't build) and returns the Operations methods that
// still answer 501, and those written since that still carry a marker.
func FindStubs(root string) (stubs, marked []StubInfo, err error) {
	dirs, err := os.ReadDir(filepath.Join(root, layout.FeaturesDir))
	if os.IsNotExist(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		files, err := filepath.Glob(filepath.Join(root, layout.FeaturesDir, d.Name(), "*.go"))
		if err != nil {
			return nil, nil, err
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") || strings.HasSuffix(f, ".gen.go") {
				continue
			}
			found, err := stubsIn(f, d.Name())
			if err != nil {
				return nil, nil, err
			}
			for _, s := range found {
				if s.Written {
					marked = append(marked, s)
				} else {
					stubs = append(stubs, s)
				}
			}
		}
	}
	return stubs, marked, nil
}

func stubsIn(path, feature string) ([]StubInfo, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	var out []StubInfo
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil || !onOperations(fn) {
			continue
		}
		info := StubInfo{Feature: feature, Method: fn.Name.Name, File: path, Line: fset.Position(fn.Pos()).Line}
		if answers501(fn) {
			out = append(out, info)
			continue
		}
		if hasStubMarker(fset, file, fn) {
			info.Written = true
			out = append(out, info)
		}
	}
	return out, nil
}

// onOperations reports whether fn is a method of Operations or *Operations.
func onOperations(fn *ast.FuncDecl) bool {
	if fn.Recv == nil || len(fn.Recv.List) != 1 {
		return false
	}
	t := fn.Recv.List[0].Type
	if star, ok := t.(*ast.StarExpr); ok {
		t = star.X
	}
	id, ok := t.(*ast.Ident)
	return ok && id.Name == "Operations"
}

// answers501 reports whether a return in fn's body hands back
// httpserver.ErrNotImplemented, as is or wrapped.
func answers501(fn *ast.FuncDecl) bool {
	found := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		ret, ok := n.(*ast.ReturnStmt)
		if !ok {
			return !found
		}
		for _, r := range ret.Results {
			ast.Inspect(r, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "ErrNotImplemented" {
					if x, ok := sel.X.(*ast.Ident); ok && x.Name == "httpserver" {
						found = true
					}
				}
				return !found
			})
		}
		return !found
	})
	return found
}

// hasStubMarker reports whether fn still has Stub's doc line or its nolint
// directive.
func hasStubMarker(fset *token.FileSet, file *ast.File, fn *ast.FuncDecl) bool {
	if fn.Doc != nil && slices.ContainsFunc(fn.Doc.List, func(c *ast.Comment) bool { return c.Text == "// "+fn.Name.Name+stubDocSuffix }) {
		return true
	}
	return nolintComment(fset, file, fn) != nil
}

// nolintComment is the stub's nolint directive on fn's first line, or nil.
func nolintComment(fset *token.FileSet, file *ast.File, fn *ast.FuncDecl) *ast.Comment {
	line := fset.Position(fn.Body.Lbrace).Line
	for _, g := range file.Comments {
		for _, c := range g.List {
			if c.Text == stubNolint && fset.Position(c.Pos()).Line == line {
				return c
			}
		}
	}
	return nil
}

// Clean is the edits that strip the stub markers from every written
// operation: the exact doc line and nolint directive Stub wrote, nothing
// else. It writes nothing; the caller shows the diff and asks first.
func Clean(root string) ([]edits.File, error) {
	_, marked, err := FindStubs(root)
	if err != nil {
		return nil, err
	}
	byFile := map[string][]string{}
	var order []string
	for _, m := range marked {
		if _, ok := byFile[m.File]; !ok {
			order = append(order, m.File)
		}
		byFile[m.File] = append(byFile[m.File], m.Method)
	}
	var out []edits.File
	for _, path := range order {
		f, err := cleanFile(path, byFile[path])
		if err != nil {
			return nil, err
		}
		out = append(out, f...)
	}
	return out, nil
}

func cleanFile(path string, methods []string) ([]edits.File, error) {
	src, err := os.ReadFile(path) //nolint:gosec // the Backend's own operations
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	type cut struct{ from, to int }
	var cuts []cut
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil || !onOperations(fn) || !slices.Contains(methods, fn.Name.Name) {
			continue
		}
		if fn.Doc != nil {
			for _, c := range fn.Doc.List {
				if c.Text != "// "+fn.Name.Name+stubDocSuffix {
					continue
				}
				from, to := fset.Position(c.Pos()).Offset, fset.Position(c.End()).Offset
				if to < len(src) && src[to] == '\n' {
					to++ // the whole line
				}
				cuts = append(cuts, cut{from, to})
			}
		}
		if c := nolintComment(fset, file, fn); c != nil {
			from, to := fset.Position(c.Pos()).Offset, fset.Position(c.End()).Offset
			for from > 0 && (src[from-1] == ' ' || src[from-1] == '\t') {
				from--
			}
			cuts = append(cuts, cut{from, to})
		}
	}
	if len(cuts) == 0 {
		return nil, nil
	}
	slices.SortFunc(cuts, func(a, b cut) int { return b.from - a.from })
	out := slices.Clone(src)
	for _, c := range cuts {
		out = append(out[:c.from], out[c.to:]...)
	}
	formatted, err := format.Source(out)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return []edits.File{{Path: path, Old: src, New: formatted}}, nil
}
