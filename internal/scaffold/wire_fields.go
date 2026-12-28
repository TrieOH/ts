package scaffold

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/TrieOH/ts/internal/layout"
)

// A Backend with many features keeps them in a struct: its fields hold them,
// f.todos = todos.New(...) builds one, and server.New gets f.todos. A new
// feature is then three lines instead of one.

// builtFields are the fields of a struct that hold a feature in file: field →
// package, from f.field = pkg.New(...).
func builtFields(file *ast.File) (fields map[string]string, last *ast.AssignStmt) {
	fields = map[string]string{}
	ast.Inspect(file, func(n ast.Node) bool {
		a, ok := n.(*ast.AssignStmt)
		if !ok || len(a.Lhs) != 1 || len(a.Rhs) != 1 {
			return true
		}
		if sel, ok := a.Lhs[0].(*ast.SelectorExpr); ok && newOf(a.Rhs[0]) != "" {
			fields[sel.Sel.Name] = newOf(a.Rhs[0])
			last = a
		}
		return true
	})
	return fields, last
}

// wireFields wires the missing features of a call whose arguments are fields.
// It answers ErrWireByHand when it can't find where each line goes.
func wireFields(root, path string, fset *token.FileSet, file *ast.File, call *ast.CallExpr, params []param, passed map[string]int, missing []int) ([]string, error) {
	src, err := os.ReadFile(path) //nolint:gosec // the Backend's own source
	if err != nil {
		return nil, err
	}
	_, last := builtFields(file)
	holder := fieldHolder(file, params)
	first, ok := call.Args[0].(*ast.SelectorExpr)
	if last == nil || holder == nil || !ok || !oneArgPerLine(fset, call) {
		return nil, fmt.Errorf("%w: ts can't tell where %s builds its features", ErrWireByHand, path)
	}
	from, built := exprText(fset, first.X), last.Lhs[0].(*ast.SelectorExpr)
	exported := ast.IsExported(first.Sel.Name)
	db := depsDB(fset, last)
	names, exprs := make([]string, len(params)), make([]string, len(params))
	var decls, news []string
	for _, i := range missing {
		pkg := params[i].pkg
		names[i] = fieldName(filepath.Base(params[i].path), exported)
		exprs[i] = from + "." + names[i]
		decls = append(decls, "\t"+names[i]+" *"+pkg+".Operations")
		news = append(news, "\t"+exprText(fset, built.X)+"."+names[i]+" = "+wireExpr(pkg, featureDB(filepath.Join(root, layout.FeaturesDir, pkg)), db))
	}
	line := func(p token.Pos) int { return fset.Position(p).Line }
	lines := insertArgs(strings.Split(string(src), "\n"), fset, call, params, passed, missing, exprs)
	// The other two go in bottom up as well. The call is below both or above
	// both, so what insertArgs added only moves what follows it.
	type insert struct {
		at    int
		lines []string
	}
	inserts := []insert{{line(last.End()), news}, {line(holder.End()), decls}}
	slices.SortFunc(inserts, func(a, b insert) int { return b.at - a.at })
	for _, in := range inserts {
		at := in.at
		if at > line(call.Rparen) {
			at += len(missing)
		}
		lines = slices.Insert(lines, at, in.lines...)
	}
	return writeWired(path, []byte(strings.Join(lines, "\n")), params, missing, nil)
}

// fieldHolder is the last field of a struct typed by a feature.
func fieldHolder(file *ast.File, params []param) *ast.Field {
	var last *ast.Field
	ast.Inspect(file, func(n ast.Node) bool {
		st, ok := n.(*ast.StructType)
		if !ok {
			return true
		}
		for _, f := range st.Fields.List {
			star, ok := f.Type.(*ast.StarExpr)
			if !ok {
				continue
			}
			sel, ok := star.X.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Operations" {
				continue
			}
			pkg, ok := sel.X.(*ast.Ident)
			if ok && slices.ContainsFunc(params, func(p param) bool { return p.pkg == pkg.Name }) {
				last = f
			}
		}
		return true
	})
	return last
}

// depsDB is what the Deps of a feature gets as its DB.
func depsDB(fset *token.FileSet, a *ast.AssignStmt) string {
	db := "queries"
	ast.Inspect(a, func(n ast.Node) bool {
		if kv, ok := n.(*ast.KeyValueExpr); ok {
			if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "DB" {
				db = exprText(fset, kv.Value)
			}
		}
		return true
	})
	return db
}

func exprText(fset *token.FileSet, e ast.Expr) string {
	var b bytes.Buffer
	_ = format.Node(&b, fset, e)
	return b.String()
}

// fieldName is a folder's name as a field: api_keys is apiKeys, or ApiKeys.
func fieldName(folder string, exported bool) string {
	parts := strings.Split(folder, "_")
	for i, p := range parts {
		if i > 0 || exported {
			r := []rune(p)
			r[0] = unicode.ToUpper(r[0])
			parts[i] = string(r)
		}
	}
	return strings.Join(parts, "")
}
