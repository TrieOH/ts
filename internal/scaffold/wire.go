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
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/TrieOH/ts/internal/layout"
	"golang.org/x/tools/go/ast/astutil"
)

// param is one of server.New's parameters: a feature's operations.
type param struct {
	pkg  string // the package name it is typed by, *pkg.Operations
	path string // its import path
}

// Wire passes every feature that server.New takes (gen/server) but its call
// in internal/app doesn't, at its place in folder order:
// <pkg>.New(<pkg>.Deps{...}), with the DB when the feature takes one.
// It returns the features it wired. When the call isn't one argument per
// line, it changes nothing and returns ErrWireByHand with the lines to
// paste.
func Wire(root string) ([]string, error) {
	params, err := serverParams(filepath.Join(root, layout.ServerGoFile))
	if err != nil {
		return nil, err
	}
	path, fset, file, call, made, err := findServerCall(filepath.Join(root, layout.AppDir))
	if err != nil {
		return nil, err
	}
	passed, missing, err := unwired(fset, call, params, made, path)
	if err != nil {
		return nil, err
	}
	if len(missing) == 0 {
		return nil, nil
	}
	if len(call.Args) > 0 {
		if _, ok := call.Args[0].(*ast.SelectorExpr); ok {
			return wireFields(root, path, fset, file, call, params, passed, missing)
		}
	}
	src, err := os.ReadFile(path) //nolint:gosec // the Backend's own source
	if err != nil {
		return nil, err
	}
	exprs := make([]string, len(params))
	fields := make([]string, len(params))
	needsDB := false
	for _, i := range missing {
		field := featureDB(filepath.Join(root, layout.FeaturesDir, params[i].pkg))
		fields[i] = field
		needsDB = needsDB || field != ""
	}
	// A new Backend's Build opens none until its first feature with one.
	dbVar := "queries"
	opened := openedDB.FindSubmatch(src)
	if opened != nil {
		dbVar = string(opened[1])
	}
	addDB := needsDB && opened == nil
	for _, i := range missing {
		exprs[i] = wireExpr(params[i].pkg, fields[i], dbVar)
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
		if addDB {
			b.WriteString("\tqueries := db.NewDB(d.DB) // before the call\n")
		}
		for _, i := range missing {
			b.WriteString("\t" + exprs[i] + ",\n")
		}
		return nil, fmt.Errorf("%w: pass these to server.New in %s, at their place in folder order:\n%s", ErrWireByHand, path, b.String())
	}
	var imports []string
	if addDB {
		// Above the statement holding the call, at its indent.
		at := fset.Position(call.Pos()).Line - 1
		edited = slices.Insert(edited, at, leadingSpace(edited[at])+"queries := db.NewDB(d.DB)")
		module, err := layout.Module(root)
		if err != nil {
			return nil, err
		}
		imports = append(imports, module+"/"+layout.SQLCDir)
	}
	return writeWired(path, []byte(strings.Join(edited, "\n")), params, missing, imports)
}

// unwired says which argument passes each feature (package → index), and which
// parameters have none.
func unwired(fset *token.FileSet, call *ast.CallExpr, params []param, made map[string]string, path string) (passed map[string]int, missing []int, err error) {
	passed = map[string]int{}
	for i, a := range call.Args {
		pkg := featureOf(a, made)
		if pkg == "" {
			return nil, nil, unknownArg(fset, a, len(params)-len(call.Args), path)
		}
		passed[pkg] = i
	}
	for i, p := range params {
		if _, ok := passed[p.pkg]; !ok {
			missing = append(missing, i)
		}
	}
	return passed, missing, nil
}

func leadingSpace(line string) string { return line[:len(line)-len(strings.TrimLeft(line, " \t"))] }

// openCall turns an empty server.New() into one argument per line.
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
// server.New's order, or before the closing parenthesis.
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

// openedDB is where Build opens the DB, whatever it calls it.
var openedDB = regexp.MustCompile(`(\w+) := db\.NewDB\(`)

// ErrWireByHand says Wire couldn't place the lines itself.
var ErrWireByHand = errors.New("wire these by hand")

// serverParams reads the parameters of the generated New.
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
		if !ok || fn.Name.Name != "New" {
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
	return nil, fmt.Errorf("%s has no New: run ts gen", path)
}

// findServerCall finds the one server.New call in the app package's
// hand-written files, and the variables of its file that hold a feature:
// name → package, from name := pkg.New(...), and fields, from f.name = pkg.New(...).
func findServerCall(dir string) (path string, fset *token.FileSet, file *ast.File, call *ast.CallExpr, made map[string]string, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", nil, nil, nil, nil, err
	}
	found := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || strings.HasSuffix(name, ".gen.go") {
			continue
		}
		fs := token.NewFileSet()
		f, err := parser.ParseFile(fs, filepath.Join(dir, name), nil, parser.ParseComments)
		if err != nil {
			return "", nil, nil, nil, nil, err
		}
		vars, _ := builtFields(f)
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.AssignStmt:
				if len(n.Lhs) == 1 && len(n.Rhs) == 1 {
					if id, ok := n.Lhs[0].(*ast.Ident); ok {
						vars[id.Name] = newOf(n.Rhs[0])
					}
				}
			case *ast.CallExpr:
				if newOf(n) == "server" {
					found++
					path, fset, file, call, made = filepath.Join(dir, name), fs, f, n, vars
				}
			}
			return true
		})
	}
	if found != 1 {
		return "", nil, nil, nil, nil, fmt.Errorf("%w: found %d server.New calls in %s, want one", ErrWireByHand, found, dir)
	}
	return path, fset, file, call, made, nil
}

// newOf is the package of a pkg.New(...) call, or "".
func newOf(e ast.Expr) string {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return ""
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "New" {
		return ""
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok {
		return ""
	}
	return id.Name
}

// featureOf is the package of the feature an argument passes: pkg.New(...), or
// a variable or a field made from it.
func featureOf(arg ast.Expr, made map[string]string) string {
	switch arg := arg.(type) {
	case *ast.Ident:
		return made[arg.Name]
	case *ast.SelectorExpr:
		return made[arg.Sel.Name]
	}
	return newOf(arg)
}

// unknownArg is what Wire says of an argument it can't tell the feature of:
// nothing, when every feature is passed already.
func unknownArg(fset *token.FileSet, arg ast.Expr, missing int, path string) error {
	if missing <= 0 {
		return nil
	}
	return fmt.Errorf("%w: %s:%d passes server.New something other than <feature>.New(...) or a variable or field made from it, so ts can't tell which feature is missing",
		ErrWireByHand, path, fset.Position(arg.Pos()).Line)
}

// wireExpr is the argument that passes a feature to server.New.
func wireExpr(pkg, field, dbVar string) string {
	deps := ""
	if field != "" {
		deps = field + ": " + dbVar
	}
	return fmt.Sprintf("%s.New(%s.Deps{%s})", pkg, pkg, deps)
}

// featureDB is the Deps field that holds the DB of the feature in dir, or "".
func featureDB(dir string) string {
	files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		if field := dbField(file); field != "" {
			return field
		}
	}
	return ""
}
