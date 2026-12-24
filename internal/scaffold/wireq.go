package scaffold

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/tools/go/ast/astutil"

	"github.com/TrieOH/ts/internal/edits"
	"github.com/TrieOH/ts/internal/layout"
)

// goField is a named, typed thing: a parameter or a struct field, its type as
// Go source.
type goField struct{ name, typ string }

// dbMethod is a query's method on internal/sqlc's DB.
type dbMethod struct {
	params  []goField // after ctx
	results string    // as written: (*models.Todo, error)
}

// WireQueries is the edits that make each operation still answering 501 call
// the query of its name, once ts gen has written the query's method and it
// gives what the operation returns. It writes nothing: ts gen --fix shows the
// diff.
func WireQueries(root string) ([]edits.File, error) {
	methods, structs, err := readDB(root)
	if err != nil || len(methods) == 0 {
		return nil, err
	}
	models, err := modelStructs(root)
	if err != nil {
		return nil, err
	}
	paths, err := filepath.Glob(filepath.Join(root, layout.FeaturesDir, "*", "operations.go"))
	if err != nil {
		return nil, err
	}
	module, err := layout.Module(root)
	if err != nil {
		return nil, err
	}
	var out []edits.File
	for _, path := range paths {
		f, err := wireOperations(path, module, methods, structs, models)
		if err != nil {
			return nil, err
		}
		out = append(out, f...)
	}
	return out, nil
}

// readDB reads internal/sqlc: the methods of its DB, and its structs (the
// queries' params).
func readDB(root string) (map[string]dbMethod, map[string][]goField, error) {
	files, err := filepath.Glob(filepath.Join(root, layout.SQLCDir, "*.go"))
	if err != nil {
		return nil, nil, err
	}
	methods := map[string]dbMethod{}
	structs := map[string][]goField{}
	for _, path := range files {
		file, text, err := parseGo(path)
		if err != nil {
			return nil, nil, err
		}
		for _, d := range file.Decls {
			switch d := d.(type) {
			case *ast.GenDecl:
				maps.Copy(structs, structsOf(d, text))
			case *ast.FuncDecl:
				if d.Recv != nil && len(d.Recv.List) == 1 && text(d.Recv.List[0].Type) == "*DB" && d.Type.Results != nil {
					methods[d.Name.Name] = dbMethod{params: paramsOf(d.Type, text), results: text(d.Type.Results)}
				}
			}
		}
	}
	return methods, structs, nil
}

// modelStructs are the Backend's models with their fields, as models.X.
func modelStructs(root string) (map[string][]goField, error) {
	files, err := filepath.Glob(filepath.Join(root, "models", "*.go"))
	if err != nil {
		return nil, err
	}
	out := map[string][]goField{}
	for _, path := range files {
		file, text, err := parseGo(path)
		if err != nil {
			return nil, err
		}
		for _, d := range file.Decls {
			if gd, ok := d.(*ast.GenDecl); ok {
				for name, fields := range structsOf(gd, text) {
					out["models."+name] = fields
				}
			}
		}
	}
	return out, nil
}

// parseGo parses a file; text is a node as written in it.
func parseGo(path string) (file *ast.File, text func(ast.Node) string, err error) {
	src, err := os.ReadFile(path) //nolint:gosec // the backend's own source
	if err != nil {
		return nil, nil, err
	}
	fset := token.NewFileSet()
	file, err = parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, nil, err
	}
	return file, func(n ast.Node) string {
		return string(src[fset.Position(n.Pos()).Offset:fset.Position(n.End()).Offset])
	}, nil
}

// structsOf are the struct types a declaration declares, with their fields.
func structsOf(d *ast.GenDecl, text func(ast.Node) string) map[string][]goField {
	out := map[string][]goField{}
	for _, s := range d.Specs {
		ts, ok := s.(*ast.TypeSpec)
		if !ok {
			continue
		}
		st, ok := ts.Type.(*ast.StructType)
		if !ok {
			continue
		}
		var fs []goField
		for _, f := range st.Fields.List {
			for _, n := range f.Names {
				fs = append(fs, goField{n.Name, text(f.Type)})
			}
		}
		out[ts.Name.Name] = fs
	}
	return out
}

// paramsOf is fn's parameters after ctx, as written.
func paramsOf(ft *ast.FuncType, text func(ast.Node) string) []goField {
	var out []goField
	for i, p := range ft.Params.List {
		if i == 0 {
			continue // ctx
		}
		for _, n := range p.Names {
			out = append(out, goField{n.Name, text(p.Type)})
		}
	}
	return out
}

// bodyCut replaces the text from..to (a function's body) with body.
type bodyCut struct {
	from, to int
	body     string
}

// applyCuts replaces each cut in src, last first so offsets hold.
func applyCuts(src []byte, cuts []bodyCut) []byte {
	out := slices.Clone(src)
	slices.SortFunc(cuts, func(a, b bodyCut) int { return b.from - a.from })
	for _, c := range cuts {
		out = slices.Concat(out[:c.from], []byte(c.body), out[c.to:])
	}
	return out
}

// queryArgs are the arguments an operation passes a query: its own param of
// the same name, a field of that name in a model it takes, or its only param
// of that type; a Params struct is filled field by field. What can't be
// matched is left with a TODO (zero, so it builds).
func queryArgs(params, have []goField, structs, models map[string][]goField) string {
	from := func(name, typ string) string {
		for _, h := range have {
			if strings.EqualFold(h.name, name) && h.typ == typ {
				return h.name
			}
		}
		for _, h := range have {
			for _, f := range models[strings.TrimPrefix(h.typ, "*")] {
				if strings.EqualFold(f.name, name) && f.typ == typ {
					return h.name + "." + f.name
				}
			}
		}
		same := slices.DeleteFunc(slices.Clone(have), func(h goField) bool { return h.typ != typ })
		if len(same) == 1 {
			return same[0].name
		}
		return ""
	}
	args := make([]string, 0, 1+len(params))
	args = append(args, "ctx")
	for _, p := range params {
		v := from(p.name, p.typ)
		switch fields := structs[p.typ]; {
		case fields != nil:
			var lit strings.Builder
			for _, f := range fields {
				if got := from(f.name, f.typ); got != "" {
					lit.WriteString("\t\t" + f.name + ": " + got + ",\n")
				} else {
					lit.WriteString("\t\t// TODO: " + f.name + " (" + f.typ + ")\n")
				}
			}
			v = "sqlc." + p.typ + "{\n" + lit.String() + "\t}"
		case v == "":
			v = "*new(" + p.typ + ") /* TODO: " + p.name + " */"
		}
		args = append(args, v)
	}
	return strings.Join(args, ", ")
}

// wireOperations makes each operation that still answers 501 call the DB
// method of its name, when that gives what the operation returns.
func wireOperations(path, module string, methods map[string]dbMethod, structs, models map[string][]goField) ([]edits.File, error) {
	src, err := os.ReadFile(path) //nolint:gosec // the backend's own operations
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	text := func(n ast.Node) string {
		return string(src[fset.Position(n.Pos()).Offset:fset.Position(n.End()).Offset])
	}
	if dbField(file) == "" {
		return nil, nil
	}
	var cuts []bodyCut
	for _, d := range file.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Body == nil || !onOperationsDecl(fn) || !strings.Contains(text(fn.Body), "httpserver.ErrNotImplemented") {
			continue
		}
		m, ok := methods[fn.Name.Name]
		if !ok || fn.Type.Results == nil || text(fn.Type.Results) != m.results {
			continue
		}
		call := "o." + dbField(file) + "." + fn.Name.Name + "(" + queryArgs(m.params, paramsOf(fn.Type, text), structs, models) + ")"
		cuts = append(cuts, bodyCut{fset.Position(fn.Body.Pos()).Offset, fset.Position(fn.Body.End()).Offset, "{\n\treturn " + call + "\n}"})
	}
	if len(cuts) == 0 {
		return nil, nil
	}
	out, err := withImports(path, applyCuts(src, cuts), []string{module + "/" + layout.SQLCDir, "uuid", "time"})
	if err != nil {
		return nil, err
	}
	return []edits.File{{Path: path, Old: src, New: out}}, nil
}

// dbField is the Deps field of a feature that holds the DB, or "".
func dbField(file *ast.File) string {
	name := ""
	ast.Inspect(file, func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSpec)
		if !ok {
			return true
		}
		if st, ok := ts.Type.(*ast.StructType); ok && ts.Name.Name == "Deps" {
			for _, f := range st.Fields.List {
				if isDB(f.Type) && len(f.Names) == 1 {
					name = f.Names[0].Name
				}
			}
		}
		return false
	})
	return name
}

// isDB reports whether a type is *sqlc.DB.
func isDB(t ast.Expr) bool {
	star, ok := t.(*ast.StarExpr)
	if !ok {
		return false
	}
	sel, ok := star.X.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "DB" {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "sqlc"
}

func onOperationsDecl(fn *ast.FuncDecl) bool {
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

// withImports adds the imports src uses from maybe, drops the ones it no
// longer uses, and formats it.
func withImports(path string, src []byte, maybe []string) ([]byte, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("%s: %w\n%s", path, err, src)
	}
	for _, p := range maybe {
		if usesPackage(file, filepath.Base(p)) {
			addImport(fset, file, p)
		}
	}
	for _, imp := range slices.Clone(file.Imports) {
		p := strings.Trim(imp.Path.Value, `"`)
		name := filepath.Base(p)
		if imp.Name != nil {
			name = imp.Name.Name
		}
		if name != "_" && !usesPackage(file, name) {
			deleteImport(fset, file, p)
		}
	}
	var b bytes.Buffer
	err = format.Node(&b, fset, file)
	if err != nil {
		return nil, err
	}
	return format.Source(b.Bytes())
}

func addImport(fset *token.FileSet, file *ast.File, path string) { astutil.AddImport(fset, file, path) }

func deleteImport(fset *token.FileSet, file *ast.File, path string) {
	astutil.DeleteImport(fset, file, path)
}
