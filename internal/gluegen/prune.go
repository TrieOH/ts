package gluegen

import (
	"bytes"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"

	"github.com/TrieOH/ts/internal/layout"

	"golang.org/x/tools/imports"
)

// pruneHandlers deletes every hand-written handler whose generated version
// is the same (see compare), and a handlers.go left with nothing but the
// plain Handlers type, so the generator writes them instead.
func pruneHandlers(dir string) (int, error) {
	cuts, err := reproduced(dir)
	if err != nil {
		return 0, err
	}
	n := 0
	for file, rs := range cuts {
		err := cut(file, rs)
		if err != nil {
			return 0, err
		}
		n += len(rs)
	}
	return n, nil
}

// reproduced maps each handlers file to the byte ranges of the
// hand-written handlers the generator reproduces exactly.
func reproduced(dir string) (map[string][][2]int, error) {
	feats, err := readFeatures(filepath.Join(dir, layout.FeaturesDir))
	if err != nil {
		return nil, err
	}
	w, err := load(dir)
	if err != nil {
		return nil, err
	}
	cuts := map[string][][2]int{}
	for _, f := range feats {
		if len(f.ops) == 0 {
			continue
		}
		fp, err := w.feature(f)
		if err != nil {
			return nil, err
		}
		for _, op := range f.ops {
			name := goName(op)
			hand := fp.handWritten[name]
			if hand == nil || calledOp(hand) != name {
				continue
			}
			gen, err := w.derive(fp, name, name)
			if err != nil || canon(w.fset, hand) != canonSrc(gen.src) {
				continue
			}
			start := hand.Pos()
			if hand.Doc != nil {
				start = hand.Doc.Pos()
			}
			pos, end := w.fset.Position(start), w.fset.Position(hand.End())
			cuts[pos.Filename] = append(cuts[pos.Filename], [2]int{pos.Offset, end.Offset})
		}
	}
	return cuts, nil
}

// cut removes the ranges from file and fixes its imports, deleting the
// file when only the plain Handlers type is left.
func cut(file string, rs [][2]int) error {
	src, err := os.ReadFile(file) //nolint:gosec // a handlers file of the Backend being generated
	if err != nil {
		return err
	}
	sort.Slice(rs, func(i, j int) bool { return rs[i][0] > rs[j][0] })
	for _, r := range rs {
		end := r[1]
		for end < len(src) && src[end] == '\n' {
			end++
		}
		src = append(src[:r[0]:r[0]], src[end:]...)
	}
	out, err := imports.Process(file, src, nil)
	if err != nil {
		return err
	}
	if onlyPlainHandlers(out) {
		return os.Remove(file)
	}
	out, err = format.Source(out)
	if err != nil {
		return err
	}
	return os.WriteFile(file, out, 0o644) //nolint:gosec // codegen step; source, readable like the rest of the tree
}

// onlyPlainHandlers reports whether a file holds nothing but
// `type Handlers struct{ ops *Operations }` and its constructor: exactly
// what the generator writes when no handler is hand-written.
func onlyPlainHandlers(src []byte) bool {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", src, 0)
	if err != nil {
		return false
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.GenDecl:
			if d.Tok == token.IMPORT {
				continue
			}
			ts, ok := d.Specs[0].(*ast.TypeSpec)
			if !ok || len(d.Specs) != 1 || ts.Name.Name != "Handlers" {
				return false
			}
			var b bytes.Buffer
			err := format.Node(&b, fset, ts.Type)
			if err != nil || b.String() != "struct {\n\tops *Operations\n}" {
				return false
			}
		case *ast.FuncDecl:
			if d.Recv != nil || d.Name.Name != "NewHandlers" {
				return false
			}
		}
	}
	return true
}
