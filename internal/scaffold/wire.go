package scaffold

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/TrieOH/ts/internal/layout"
	"golang.org/x/tools/go/ast/astutil"
)

// param is one of newServer's parameters: a feature's Handlers.
type param struct {
	pkg  string // the package name it is typed by, *pkg.Handlers
	path string // its import path
}

// Wire passes every feature that newServer takes (server.gen.go) but the
// newServer call in internal/app doesn't, at its place in folder order:
// <pkg>.NewHandlers(<pkg>.New(<pkg>.Deps{...})), with the feature's repo
// when it has exactly one and the call's function has a q from sqlc.New.
// It returns the features it wired. When the call isn't one argument per
// line, it changes nothing and returns ErrWireByHand with the lines to
// paste.
func Wire(root string) ([]string, error) {
	params, err := serverParams(filepath.Join(root, layout.AppDir, "server.gen.go"))
	if err != nil {
		return nil, err
	}
	path, fset, call, err := findNewServerCall(filepath.Join(root, layout.AppDir))
	if err != nil {
		return nil, err
	}
	passed := map[string]int{} // pkg → arg index
	for i, a := range call.Args {
		if pkg := handlersPkg(a); pkg != "" {
			passed[pkg] = i
		}
	}
	var missing []int
	for i, p := range params {
		if _, ok := passed[p.pkg]; !ok {
			missing = append(missing, i)
		}
	}
	if len(missing) == 0 {
		return nil, nil
	}
	src, err := os.ReadFile(path) //nolint:gosec // the Backend's own source
	if err != nil {
		return nil, err
	}
	hasQ := bytes.Contains(src, []byte("q := sqlc.New("))
	addQ := false
	if !hasQ {
		addQ, err = needsQ(root, params, missing)
		if err != nil {
			return nil, err
		}
		hasQ = addQ
	}
	exprs := make([]string, len(params))
	for _, i := range missing {
		exprs[i] = wireExpr(root, params[i].pkg, hasQ)
	}
	lines := strings.Split(string(src), "\n")
	var edited []string
	switch {
	case len(call.Args) == 0:
		edited = openCall(lines, fset, call, missing, exprs)
	case oneArgPerLine(fset, call):
		edited = insertArgs(lines, fset, call, params, passed, missing, exprs)
	default:
		var b strings.Builder
		if addQ {
			b.WriteString("\tq := sqlc.New(d.DB) // before the call\n")
		}
		for _, i := range missing {
			b.WriteString("\t" + exprs[i] + ",\n")
		}
		return nil, fmt.Errorf("%w: pass these to newServer in %s, at their place in folder order:\n%s", ErrWireByHand, path, b.String())
	}
	var imports []string
	if addQ {
		// Above the statement holding the call, at its indent.
		at := fset.Position(call.Pos()).Line - 1
		edited = slices.Insert(edited, at, leadingSpace(edited[at])+"q := sqlc.New(d.DB)")
		module, err := layout.Module(root)
		if err != nil {
			return nil, err
		}
		imports = append(imports, module+"/internal/sqlc")
	}
	return writeWired(path, []byte(strings.Join(edited, "\n")), params, missing, imports)
}

// needsQ reports whether Build must open a q for the missing features: a
// new Backend's Build has none until its first feature with a repo.
func needsQ(root string, params []param, missing []int) (bool, error) {
	db, err := layout.HasDB(root)
	if err != nil || !db {
		return false, err
	}
	for _, i := range missing {
		if repoField(filepath.Join(root, layout.FeaturesDir, params[i].pkg)) != "" {
			return true, nil
		}
	}
	return false, nil
}

func leadingSpace(line string) string { return line[:len(line)-len(strings.TrimLeft(line, " \t"))] }

// openCall turns an empty newServer() into one argument per line.
func openCall(lines []string, fset *token.FileSet, call *ast.CallExpr, missing []int, exprs []string) []string {
	lp, rp := fset.Position(call.Lparen), fset.Position(call.Rparen)
	at := lp.Line - 1
	line := lines[at]
	indent := leadingSpace(line)
	args := make([]string, 0, len(missing)+2)
	args = append(args, line[:lp.Column]) // up to and with the (
	for _, i := range missing {
		args = append(args, indent+"\t"+exprs[i]+",")
	}
	args = append(args, indent+line[rp.Column-1:])
	return slices.Concat(lines[:at], args, lines[rp.Line:])
}

// oneArgPerLine reports whether the call has each argument on its own line,
// between the parentheses' lines, so new ones go in as lines.
func oneArgPerLine(fset *token.FileSet, call *ast.CallExpr) bool {
	line := func(p token.Pos) int { return fset.Position(p).Line }
	if len(call.Args) == 0 || line(call.Lparen) >= line(call.Args[0].Pos()) || line(call.Rparen) <= line(call.Args[len(call.Args)-1].End()) {
		return false
	}
	for i := 1; i < len(call.Args); i++ {
		if line(call.Args[i].Pos()) <= line(call.Args[i-1].End()) {
			return false
		}
	}
	return true
}

// insertArgs puts each missing argument before the next passed one in
// newServer's order, or before the closing parenthesis.
func insertArgs(lines []string, fset *token.FileSet, call *ast.CallExpr, params []param, passed map[string]int, missing []int, exprs []string) []string {
	line := func(p token.Pos) int { return fset.Position(p).Line }
	indent := leadingSpace(lines[line(call.Args[0].Pos())-1])
	type insert struct {
		at   int // insert before this 0-based line
		text string
	}
	inserts := make([]insert, 0, len(missing))
	for _, i := range missing {
		at := line(call.Rparen) - 1
		for j := i + 1; j < len(params); j++ {
			if k, ok := passed[params[j].pkg]; ok {
				at = line(call.Args[k].Pos()) - 1
				break
			}
		}
		inserts = append(inserts, insert{at: at, text: indent + exprs[i] + ","})
	}
	// Bottom up, so earlier line numbers stay put; same line keeps order.
	slices.SortStableFunc(inserts, func(a, b insert) int { return b.at - a.at })
	for k := 0; k < len(inserts); {
		at := inserts[k].at
		var group []string
		for k < len(inserts) && inserts[k].at == at {
			group = append([]string{inserts[k].text}, group...)
			k++
		}
		lines = append(lines[:at], append(group, lines[at:]...)...)
	}
	return lines
}

// writeWired adds the wired features' imports to the edited file, formats
// and writes it, and returns the features.
func writeWired(path string, edited []byte, params []param, missing []int, imports []string) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, edited, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("%s after wiring: %w", path, err)
	}
	var wired []string
	for _, i := range missing {
		name := params[i].pkg
		if name == filepath.Base(params[i].path) {
			name = ""
		}
		astutil.AddNamedImport(fset, file, name, params[i].path)
		wired = append(wired, filepath.Base(params[i].path))
	}
	for _, imp := range imports {
		astutil.AddImport(fset, file, imp)
	}
	var out bytes.Buffer
	err = format.Node(&out, fset, file)
	if err != nil {
		return nil, err
	}
	return wired, os.WriteFile(path, out.Bytes(), 0o644) //nolint:gosec // source, readable like the rest of the tree
}

// ErrWireByHand says Wire couldn't place the lines itself.
var ErrWireByHand = errors.New("wire these by hand")

// serverParams reads newServer's parameters from server.gen.go.
func serverParams(path string) ([]param, error) {
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	imports := map[string]string{} // package name → path
	for _, imp := range file.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return nil, err
		}
		name := filepath.Base(p)
		if imp.Name != nil {
			name = imp.Name.Name
		}
		imports[name] = p
	}
	for _, d := range file.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "newServer" {
			continue
		}
		var out []param
		for _, f := range fn.Type.Params.List {
			star, ok := f.Type.(*ast.StarExpr)
			if !ok {
				continue
			}
			sel, ok := star.X.(*ast.SelectorExpr)
			if !ok {
				continue
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok {
				continue
			}
			for range f.Names {
				out = append(out, param{pkg: pkg.Name, path: imports[pkg.Name]})
			}
		}
		return out, nil
	}
	return nil, fmt.Errorf("%s has no newServer: run ts gen", path)
}

// findNewServerCall finds the one newServer call in the app package's
// hand-written files.
func findNewServerCall(dir string) (string, *token.FileSet, *ast.CallExpr, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", nil, nil, err
	}
	var path string
	var fset *token.FileSet
	var calls []*ast.CallExpr
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || strings.HasSuffix(name, ".gen.go") {
			continue
		}
		fs := token.NewFileSet()
		f, err := parser.ParseFile(fs, filepath.Join(dir, name), nil, parser.ParseComments)
		if err != nil {
			return "", nil, nil, err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "newServer" {
					calls = append(calls, c)
					path, fset = filepath.Join(dir, name), fs
				}
			}
			return true
		})
	}
	if len(calls) != 1 {
		return "", nil, nil, fmt.Errorf("%w: found %d newServer calls in %s, want one", ErrWireByHand, len(calls), dir)
	}
	return path, fset, calls[0], nil
}

// handlersPkg is the package of the X.NewHandlers call in an argument.
func handlersPkg(arg ast.Expr) string {
	pkg := ""
	ast.Inspect(arg, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "NewHandlers" {
			if id, ok := sel.X.(*ast.Ident); ok && pkg == "" {
				pkg = id.Name
			}
		}
		return pkg == ""
	})
	return pkg
}

// wireExpr is the argument for feature pkg: its Deps get its repo when the
// feature has a NewRepo and one Deps field of a *Repo port, and q is there.
func wireExpr(root, pkg string, hasQ bool) string {
	deps := ""
	if hasQ {
		if field := repoField(filepath.Join(root, layout.FeaturesDir, pkg)); field != "" {
			deps = field + ": " + pkg + ".NewRepo(q)"
		}
	}
	return fmt.Sprintf("%s.NewHandlers(%s.New(%s.Deps{%s}))", pkg, pkg, pkg, deps)
}

// repoField is the Deps field a feature's repo fills: the one field typed
// by a port ending in Repo, when the feature has a NewRepo.
func repoField(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var fields []string
	hasNewRepo := false
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			return ""
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "NewRepo" {
				hasNewRepo = true
			}
			fields = append(fields, repoDeps(d)...)
		}
	}
	if !hasNewRepo || len(fields) != 1 {
		return ""
	}
	return fields[0]
}

// repoDeps lists the fields of a Deps declaration typed by a *Repo port.
func repoDeps(d ast.Decl) []string {
	gd, ok := d.(*ast.GenDecl)
	if !ok {
		return nil
	}
	var out []string
	for _, s := range gd.Specs {
		ts, ok := s.(*ast.TypeSpec)
		if !ok || ts.Name.Name != "Deps" {
			continue
		}
		st, ok := ts.Type.(*ast.StructType)
		if !ok {
			continue
		}
		for _, fl := range st.Fields.List {
			if sel, ok := fl.Type.(*ast.SelectorExpr); ok && strings.HasSuffix(sel.Sel.Name, "Repo") && len(fl.Names) == 1 {
				out = append(out, fl.Names[0].Name)
			}
		}
	}
	return out
}
