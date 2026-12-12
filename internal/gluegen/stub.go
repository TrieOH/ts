package gluegen

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/TrieOH/ts/internal/layout"
	"golang.org/x/tools/go/ast/astutil"
	"golang.org/x/tools/imports"
)

// Stub writes an Operations method for every operation of the Backend at
// root that has neither a hand-written handler nor an Operations method of
// its name. The stub takes exactly what derive passes and returns what it
// wraps, so the next gen writes the handler; until it is filled in, it
// fails with httpserver.ErrNotImplemented, which the mapper answers 501. It
// goes at the end of the file that declares Operations, and Stub returns
// "<feature>.<Method>" for each one written.
func Stub(root string) ([]string, error) {
	feats, err := readFeatures(filepath.Join(root, layout.FeaturesDir))
	if err != nil {
		return nil, err
	}
	w, err := load(root)
	if err != nil {
		return nil, err
	}
	var written []string
	for _, f := range feats {
		if len(f.ops) == 0 {
			continue
		}
		fp, err := w.feature(f)
		if err != nil {
			return nil, err
		}
		var stubs []stub
		for _, op := range f.ops {
			name := goName(op)
			if fp.handWritten[name] != nil || hasMethod(fp, name) {
				continue
			}
			if fp.ops == nil {
				return nil, fmt.Errorf("%s: no Operations type to add %s to", f.name, name)
			}
			s, err := w.stub(fp, name)
			if err != nil {
				return nil, fmt.Errorf("%s.%s: %w", f.name, name, err)
			}
			stubs = append(stubs, s)
			written = append(written, f.name+"."+name)
		}
		if len(stubs) > 0 {
			err = w.appendStubs(fp, stubs)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", f.name, err)
			}
		}
	}
	return written, nil
}

// stub is one stub method and the imports it needs (path → name).
type stub struct {
	src     string
	imports map[string]string
}

func hasMethod(fp *featPkg, name string) bool {
	if fp.ops == nil {
		return false
	}
	obj, _, _ := types.LookupFieldOrMethod(fp.ops, true, fp.pkg.Types, name)
	_, ok := obj.(*types.Func)
	return ok
}

func (w *world) stub(fp *featPkg, name string) (stub, error) {
	g := &gen{w: w, fp: fp, imps: map[string]string{}}
	err := g.inputs(name)
	if err != nil {
		return stub{}, err
	}
	params := []string{"ctx context.Context"}
	for _, s := range g.srcs {
		if strings.HasPrefix(s.expr, "req.Body.") || s == g.whole {
			continue
		}
		params = append(params, paramName(s.name)+" "+types.TypeString(types.Unalias(s.typ), g.qual))
	}
	if g.whole != nil {
		params = append(params, "body "+types.TypeString(types.Unalias(g.whole.typ), g.qual))
	}

	success, empty, err := w.success(name)
	if err != nil {
		return stub{}, err
	}
	results, ret := "error", ""
	if t, named := w.resultType(success); named || !emptyStruct(success.Type()) {
		if empty != nil {
			if _, ok := t.(*types.Pointer); !ok {
				t = types.NewPointer(t)
			}
		}
		results = "(" + types.TypeString(t, g.qual) + ", error)"
		ret = zero(t, g.qual) + ", "
	}

	var b strings.Builder
	fmt.Fprintf(&b, "\n// %s is a stub written by ts add route: it answers 501 until you write it.\n", name)
	// The parameters go unused until it's written; nolintlint flags the
	// directive once they're used, so it doesn't outlive the stub.
	fmt.Fprintf(&b, "func (o *Operations) %s(%s) %s { //nolint:revive // a stub until written\n", name, strings.Join(params, ", "), results)
	fmt.Fprintf(&b, "\treturn %sfmt.Errorf(\"operations.%s: %%w\", httpserver.ErrNotImplemented)\n}\n", ret, name)
	g.imps["context"] = "context"
	g.imps["fmt"] = "fmt"
	g.imps["github.com/TrieOH/ts/kit/httpserver"] = "httpserver"
	return stub{src: b.String(), imports: g.imps}, nil
}

// resultType is what an Operations method returns for the success
// response: the named type oapi-codegen built the response from (as a
// pointer when it is a struct; named reports this case, even for a model
// with no fields yet), the field of a one-field envelope, or the response
// type itself.
func (w *world) resultType(success types.Object) (t types.Type, named bool) {
	for _, file := range w.api.Syntax {
		for _, d := range file.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, s := range gd.Specs {
				ts, ok := s.(*ast.TypeSpec)
				if !ok || ts.Name.Name != success.Name() {
					continue
				}
				if id, ok := ts.Type.(*ast.Ident); ok {
					if obj := w.api.Types.Scope().Lookup(id.Name); obj != nil {
						t := types.Unalias(obj.Type())
						if _, isStruct := t.Underlying().(*types.Struct); isStruct {
							return types.NewPointer(t), true
						}
						return t, true
					}
				}
			}
		}
	}
	if st, ok := success.Type().Underlying().(*types.Struct); ok && st.NumFields() == 1 {
		return st.Field(0).Type(), false
	}
	return success.Type(), false
}

// zero is the zero value of t as Go source.
func zero(t types.Type, q types.Qualifier) string {
	switch u := t.Underlying().(type) {
	case *types.Pointer, *types.Slice, *types.Map, *types.Interface, *types.Chan, *types.Signature:
		return "nil"
	case *types.Struct, *types.Array:
		return types.TypeString(t, q) + "{}"
	case *types.Basic:
		switch {
		case u.Info()&types.IsString != 0:
			return `""`
		case u.Info()&types.IsBoolean != 0:
			return "false"
		}
		return "0"
	}
	return "*new(" + types.TypeString(t, q) + ")"
}

// paramName is the parameter derive matches to the request input name:
// GadgetId → gadgetId. A Go keyword keeps its capital (Type), which still
// matches, since matching ignores case.
func paramName(name string) string {
	r := []rune(name)
	r[0] = unicode.ToLower(r[0])
	if token.IsKeyword(string(r)) || string(r) == "ctx" || string(r) == "body" {
		return name
	}
	return string(r)
}

// appendStubs adds the stubs at the end of the file declaring Operations,
// with their imports.
func (w *world) appendStubs(fp *featPkg, stubs []stub) error {
	path := ""
	for _, file := range fp.pkg.Syntax {
		for _, d := range file.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, s := range gd.Specs {
				if ts, ok := s.(*ast.TypeSpec); ok && ts.Name.Name == "Operations" {
					path = w.fset.Position(file.Pos()).Filename
				}
			}
		}
	}
	if path == "" {
		return errors.New("no file declares Operations")
	}
	src, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var b bytes.Buffer
	b.Write(src)
	for _, s := range stubs {
		b.WriteString(s.src)
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, b.Bytes(), parser.ParseComments)
	if err != nil {
		return fmt.Errorf("stubs don't parse: %w\n%s", err, b.String())
	}
	for _, s := range stubs {
		for p, name := range s.imports {
			if p == fp.pkg.PkgPath {
				continue
			}
			if name == filepath.Base(p) {
				name = ""
			}
			astutil.AddNamedImport(fset, file, name, p)
		}
	}
	var out bytes.Buffer
	err = format.Node(&out, fset, file)
	if err != nil {
		return err
	}
	// AddNamedImport puts a new import in the first group; goimports moves
	// it to its own.
	src, err = imports.Process(path, out.Bytes(), nil)
	if err != nil {
		return err
	}
	return os.WriteFile(path, src, 0o644) //nolint:gosec // source, readable like the rest of the tree
}
