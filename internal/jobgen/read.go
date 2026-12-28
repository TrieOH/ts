// Package jobgen reads the jobs a Backend declares (kit/jobs' List) and writes
// gen/jobs, the typed calls that queue them. It reads the source, not a build,
// because the features that queue jobs don't build before gen/jobs exists.
package jobgen

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/TrieOH/ts/internal/layout"
)

const kitJobs = "github.com/TrieOH/ts/kit/jobs"

// Job is one job of a list.
type Job struct {
	Name  string        // webhook.deliver
	Every time.Duration // 0 when only code queues it
	Func  string        // what runs it, as the list writes it: o.Deliver
	Owner string        // the folder that declares it: webhooks, or jobs
	Pos   token.Position

	arg     string            // the type it's queued with, "" for none
	param   string            // what the function calls it
	imports map[string]string // import path → name, of arg
}

// Read lists the jobs of the Backend at root, sorted by name: those of every
// feature, and those of internal/jobs.
func Read(root string) ([]Job, error) {
	dirs, err := folders(root)
	if err != nil {
		return nil, err
	}
	var out []Job
	for _, dir := range dirs {
		found, err := readDir(dir)
		if err != nil {
			return nil, err
		}
		out = append(out, found...)
	}
	slices.SortFunc(out, func(a, b Job) int { return strings.Compare(a.Name, b.Name) })
	for i := 1; i < len(out); i++ {
		if out[i].Name == out[i-1].Name {
			return nil, fmt.Errorf("%s: %s also declares a job called %s", at(out[i].Pos), at(out[i-1].Pos), out[i].Name)
		}
	}
	return out, nil
}

// folders are the packages that can declare jobs.
func folders(root string) ([]string, error) {
	features, err := filepath.Glob(filepath.Join(root, layout.FeaturesDir, "*"))
	if err != nil {
		return nil, err
	}
	out := features
	err = filepath.WalkDir(filepath.Join(root, layout.JobsDir), func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err == nil && d.IsDir() {
			out = append(out, p)
		}
		return err
	})
	return out, err
}

// pkg is a folder's source.
type pkg struct {
	fset  *token.FileSet
	files []*ast.File
	owner string
}

func parseDir(dir string) (*pkg, error) {
	p := &pkg{fset: token.NewFileSet(), owner: filepath.Base(dir)}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(p.fset, filepath.Join(dir, e.Name()), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		p.files = append(p.files, f)
	}
	return p, nil
}

// imported is the name file has for the package at path, or "".
func imported(file *ast.File, path string) string {
	for _, imp := range file.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil || p != path {
			continue
		}
		if imp.Name != nil {
			return imp.Name.Name
		}
		return filepath.Base(p)
	}
	return ""
}

func readDir(dir string) ([]Job, error) {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return nil, err
	}
	p, err := parseDir(dir)
	if err != nil {
		return nil, err
	}
	var out []Job
	for _, file := range p.files {
		kit := imported(file, kitJobs)
		if kit == "" {
			continue
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || !lists(fn, kit) {
				continue
			}
			found, err := p.list(file, fn, kit)
			if err != nil {
				return nil, err
			}
			out = append(out, found...)
		}
	}
	return out, nil
}

// lists reports whether fn is a Jobs method that returns the kit's List.
func lists(fn *ast.FuncDecl, kit string) bool {
	if fn.Recv == nil || fn.Name.Name != "Jobs" || fn.Body == nil || fn.Type.Results == nil || len(fn.Type.Results.List) != 1 {
		return false
	}
	return isSel(fn.Type.Results.List[0].Type, kit, "List")
}

// Lists reports whether the package in dir declares jobs as a method of its
// Operations.
func Lists(dir string) (bool, error) {
	p, err := parseDir(dir)
	if err != nil {
		return false, err
	}
	for _, file := range p.files {
		kit := imported(file, kitJobs)
		for _, d := range file.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && kit != "" && lists(fn, kit) && receiver(fn) == "Operations" {
				return true, nil
			}
		}
	}
	return false, nil
}

func receiver(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) != 1 {
		return ""
	}
	t := fn.Recv.List[0].Type
	if star, ok := t.(*ast.StarExpr); ok {
		t = star.X
	}
	id, _ := t.(*ast.Ident)
	if id == nil {
		return ""
	}
	return id.Name
}

// list reads the entries of a Jobs method. They are written out, one call
// each, so they can be read here and at a glance.
func (p *pkg) list(file *ast.File, fn *ast.FuncDecl, kit string) ([]Job, error) {
	var out []Job
	var bad error
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if bad != nil {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || !isIdent(sel.X, kit) {
			return true
		}
		var j Job
		switch sel.Sel.Name {
		case "On":
			j, bad = p.entry(file, call.Args, true)
		case "Daily":
			j, bad = p.entry(file, call.Args, false)
			j.Every = day
		case "Every":
			if len(call.Args) != 3 {
				return true
			}
			j, bad = p.entry(file, call.Args[1:], false)
			if bad == nil {
				j.Every, bad = p.interval(call.Args[0], kit)
			}
		default:
			return true
		}
		if bad == nil {
			out = append(out, j)
		}
		return false
	})
	return out, bad
}

const day = 24 * time.Hour

// entry reads a name and a function, and what the function takes when code
// queues it with something.
func (p *pkg) entry(file *ast.File, args []ast.Expr, takes bool) (Job, error) {
	if len(args) < 2 {
		return Job{}, fmt.Errorf("%s: a job is a name and a function", p.at(file))
	}
	j := Job{Owner: p.owner, Pos: p.fset.Position(args[0].Pos()), Func: p.text(args[1])}
	name, ok := p.str(args[0])
	if !ok {
		return j, fmt.Errorf("%s: write the job's name out, in quotes: it's how the queue knows it", p.at(args[0]))
	}
	if !validName(name) {
		return j, fmt.Errorf("%s: job name %q: words of lowercase letters and digits, joined by dots or underscores, like webhook.deliver", p.at(args[0]), name)
	}
	j.Name = name
	if !takes {
		return j, nil
	}
	typ, in := p.signature(file, args[1])
	if typ == nil {
		return j, fmt.Errorf("%s: %s: ts can't see what it takes; pass a method of this package", p.at(args[1]), j.Func)
	}
	params := flat(typ.Params)
	if len(params) != 2 {
		return j, fmt.Errorf("%s: %s takes a context and one thing: an id, or a type of models", p.at(args[1]), j.Func)
	}
	j.arg, j.param = p.text(params[1].typ), params[1].name
	j.imports = map[string]string{}
	var local string
	ast.Inspect(params[1].typ, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			if id, ok := n.X.(*ast.Ident); ok {
				for _, imp := range in.Imports {
					path, _ := strconv.Unquote(imp.Path.Value)
					if imported(in, path) == id.Name {
						j.imports[path] = id.Name
					}
				}
			}
			return false
		case *ast.Ident:
			if !builtin[n.Name] {
				local = n.Name
			}
		}
		return true
	})
	if local != "" {
		return j, fmt.Errorf("%s: %s takes %s, a type of this package: the call that queues it is generated outside, so move it to models", p.at(args[1]), j.Func, local)
	}
	return j, nil
}

var builtin = map[string]bool{"string": true, "bool": true, "int": true, "int32": true, "int64": true, "float64": true, "byte": true, "any": true}

func validName(s string) bool {
	if s == "" {
		return false
	}
	for word := range strings.FieldsFuncSeq(s, func(r rune) bool { return r == '.' || r == '_' }) {
		if strings.Trim(word, "abcdefghijklmnopqrstuvwxyz0123456789") != "" {
			return false
		}
	}
	first := s[0]
	last := s[len(s)-1]
	return first >= 'a' && first <= 'z' && last != '.' && last != '_'
}

type param struct {
	name string
	typ  ast.Expr
}

func flat(l *ast.FieldList) []param {
	var out []param
	for _, f := range l.List {
		if len(f.Names) == 0 {
			out = append(out, param{typ: f.Type})
		}
		for _, n := range f.Names {
			out = append(out, param{name: n.Name, typ: f.Type})
		}
	}
	return out
}

// signature is what a function of a list takes, and the file it's written in:
// a literal, or a function or method of the package.
func (p *pkg) signature(file *ast.File, e ast.Expr) (*ast.FuncType, *ast.File) {
	name := ""
	switch e := e.(type) {
	case *ast.FuncLit:
		return e.Type, file
	case *ast.Ident:
		name = e.Name
	case *ast.SelectorExpr:
		if _, ok := e.X.(*ast.Ident); !ok {
			return nil, nil // o.Keys.Rotate: another package's
		}
		name = e.Sel.Name
	}
	for _, f := range p.files {
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == name {
				return fn.Type, f
			}
		}
	}
	return nil, nil
}

// str is a string written out, or a constant of the package.
func (p *pkg) str(e ast.Expr) (string, bool) {
	switch e := e.(type) {
	case *ast.BasicLit:
		s, err := strconv.Unquote(e.Value)
		return s, err == nil
	case *ast.Ident:
		v := p.constant(e.Name)
		if v == nil {
			return "", false
		}
		return p.str(v)
	}
	return "", false
}

func (p *pkg) constant(name string) ast.Expr { //nolint:ireturn // go/ast's own
	for _, f := range p.files {
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, s := range gd.Specs {
				vs := s.(*ast.ValueSpec)
				for i, n := range vs.Names {
					if n.Name == name && i < len(vs.Values) {
						return vs.Values[i]
					}
				}
			}
		}
	}
	return nil
}

// interval evaluates an Every: 6*time.Hour, jobs.Day, or a constant of either.
func (p *pkg) interval(e ast.Expr, kit string) (time.Duration, error) {
	units := map[string]time.Duration{"Second": time.Second, "Minute": time.Minute, "Hour": time.Hour}
	switch e := e.(type) {
	case *ast.ParenExpr:
		return p.interval(e.X, kit)
	case *ast.BasicLit:
		n, err := strconv.Atoi(e.Value)
		if err == nil {
			return time.Duration(n), nil
		}
	case *ast.BinaryExpr:
		if e.Op != token.MUL {
			break
		}
		a, err := p.interval(e.X, kit)
		if err != nil {
			return 0, err
		}
		b, err := p.interval(e.Y, kit)
		return a * b, err //nolint:durationcheck // 6*time.Hour: one side is a plain number
	case *ast.SelectorExpr:
		if isSel(e, kit, "Day") {
			return day, nil
		}
		if u, ok := units[e.Sel.Name]; ok && isIdent(e.X, "time") {
			return u, nil
		}
	case *ast.Ident:
		if v := p.constant(e.Name); v != nil {
			return p.interval(v, kit)
		}
	}
	return 0, fmt.Errorf("%s: %s: write how often it runs out, like 6*time.Hour", p.at(e), p.text(e))
}

func isIdent(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}

func isSel(e ast.Expr, x, sel string) bool {
	s, ok := e.(*ast.SelectorExpr)
	return ok && isIdent(s.X, x) && s.Sel.Name == sel
}

func (p *pkg) text(e ast.Expr) string {
	var b strings.Builder
	_ = printer.Fprint(&b, p.fset, e) // into memory: it can't fail on a parsed node
	return b.String()
}

func (p *pkg) at(n ast.Node) string { return at(p.fset.Position(n.Pos())) }

func at(p token.Position) string { return fmt.Sprintf("%s:%d", p.Filename, p.Line) }
