package gluegen

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/scanner"
	"go/token"
	"sort"
	"strings"
)

// cmpResult is how one hand-written handler compares with the generated one.
type cmpResult struct {
	feature, name string
	op            string // the Operations method the hand-written one calls
	same          bool
	why           string // not derivable: the reason; different: both versions
}

// compare derives the hand-written handler name from the Operations method
// it calls and records whether the generated code is the same.
func (w *world) compare(fp *featPkg, op operation) {
	name := goName(op.id)
	hand := fp.handWritten[name]
	r := cmpResult{feature: fp.name, name: name}
	r.op = calledOp(hand)
	if r.op == "" {
		r.why = "calls no Operations method"
		w.cmp = append(w.cmp, r)
		return
	}
	gen, err := w.derive(fp, op, r.op, true)
	if err != nil {
		r.why = err.Error()
		w.cmp = append(w.cmp, r)
		return
	}
	a, b := canon(w.fset, hand), canonSrc(gen.src)
	r.same = a == b
	if !r.same {
		var hb bytes.Buffer
		_ = printer.Fprint(&hb, w.fset, hand) // into a buffer: only fails on a bad AST, which shows in the report
		r.why = "hand-written:\n" + hb.String() + "\ngenerated:\n" + gen.src
	}
	w.cmp = append(w.cmp, r)
}

// calledOp is the method of h.ops the handler calls, when it calls one.
func calledOp(fn *ast.FuncDecl) string {
	var op string
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || op != "" {
			return op == ""
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if inner, ok := sel.X.(*ast.SelectorExpr); ok && inner.Sel.Name == "ops" {
			op = sel.Sel.Name
		}
		return true
	})
	return op
}

func canonSrc(src string) string {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", "package p\n"+src, 0)
	if err != nil {
		return "unparsable: " + err.Error()
	}
	return canon(fset, f.Decls[0].(*ast.FuncDecl))
}

// canon prints a handler with the names that don't change behaviour made
// the same (receiver h, parameters ctx and req, the result variable res),
// keyed literal fields sorted and whitespace dropped, so two handlers with
// the same behaviour print the same.
func canon(fset *token.FileSet, fn *ast.FuncDecl) string {
	ren := map[string]string{}
	if n := fn.Recv.List[0].Names; len(n) == 1 {
		ren[n[0].Name] = "h"
	}
	params := fn.Type.Params.List
	if len(params) == 2 {
		for i, want := range []string{"ctx", "req"} {
			if len(params[i].Names) == 1 {
				ren[params[i].Names[0].Name] = want
			}
		}
	}
	if len(fn.Body.List) > 0 {
		if as, ok := fn.Body.List[0].(*ast.AssignStmt); ok && len(as.Lhs) == 2 && as.Tok == token.DEFINE {
			if id, ok := as.Lhs[0].(*ast.Ident); ok && id.Name != "_" {
				ren[id.Name] = "res"
			}
		}
	}
	var out bytes.Buffer
	cp := *fn
	cp.Doc = nil
	_ = printer.Fprint(&out, fset, &cp) // as above
	toks := tokenize(out.Bytes())
	for i, t := range toks {
		if r, ok := ren[t]; ok && (i == 0 || toks[i-1] != ".") {
			toks[i] = r
		}
	}
	got, _ := group(toks, 0)
	return strings.Join(got, " ")
}

// tokenize splits Go source into its tokens, without comments or the
// semicolons the scanner inserts at line ends.
func tokenize(src []byte) []string {
	var sc scanner.Scanner
	fs := token.NewFileSet()
	sc.Init(fs.AddFile("", -1, len(src)), src, nil, 0)
	var out []string
	for {
		_, tok, lit := sc.Scan()
		if tok == token.EOF {
			return out
		}
		if tok == token.SEMICOLON && lit == "\n" {
			continue
		}
		if lit != "" && tok != token.SEMICOLON {
			out = append(out, lit)
		} else {
			out = append(out, tok.String())
		}
	}
}

// group reads tokens from i up to the brace that closes the current block
// and returns them with every keyed literal's entries sorted and trailing
// commas dropped, and the index after the closing brace.
func group(toks []string, i int) ([]string, int) {
	var out []string
	for i < len(toks) {
		t := toks[i]
		switch t {
		case "{":
			inner, next := group(toks, i+1)
			out = append(out, "{")
			out = append(out, normalizeInner(inner)...)
			out = append(out, "}")
			i = next
			continue
		case "}":
			return out, i + 1
		}
		out = append(out, t)
		i++
	}
	return out, i
}

// normalizeInner sorts a keyed literal's entries (split on top-level
// commas) and drops the trailing comma; anything else stays as it is.
func normalizeInner(inner []string) []string {
	inner = trimComma(inner)
	if len(inner) < 2 || inner[1] != ":" {
		return inner
	}
	var entries [][]string
	var cur []string
	depth := 0
	for _, t := range inner {
		switch t {
		case "{", "(", "[":
			depth++
		case "}", ")", "]":
			depth--
		}
		if t == "," && depth == 0 {
			entries = append(entries, cur)
			cur = nil
			continue
		}
		cur = append(cur, t)
	}
	if len(cur) > 0 {
		entries = append(entries, cur)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i][0] < entries[j][0] })
	var out []string
	for i, e := range entries {
		if i > 0 {
			out = append(out, ",")
		}
		out = append(out, e...)
	}
	return out
}

func trimComma(t []string) []string {
	if len(t) > 0 && t[len(t)-1] == "," {
		return t[:len(t)-1]
	}
	return t
}

func (w *world) report() {
	sort.Slice(w.cmp, func(i, j int) bool {
		if w.cmp[i].feature != w.cmp[j].feature {
			return w.cmp[i].feature < w.cmp[j].feature
		}
		return w.cmp[i].name < w.cmp[j].name
	})
	same, diff, no := 0, 0, 0
	for _, r := range w.cmp {
		switch {
		case r.same:
			same++
			fmt.Printf("SAME      %s.%s (calls ops.%s)\n", r.feature, r.name, r.op)
		case strings.HasPrefix(r.why, "hand-written:"):
			diff++
			fmt.Printf("DIFFERENT %s.%s (calls ops.%s)\n%s\n", r.feature, r.name, r.op, indent(r.why))
		default:
			no++
			fmt.Printf("KEEP      %s.%s: %s\n", r.feature, r.name, r.why)
		}
	}
	fmt.Printf("\ncompare: %d reproduced exactly, %d derivable but different, %d stay hand-written\n", same, diff, no)
}

func indent(s string) string {
	return "    " + strings.ReplaceAll(strings.TrimRight(s, "\n"), "\n", "\n    ")
}
