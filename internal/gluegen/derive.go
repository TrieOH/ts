package gluegen

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/token"
	"go/types"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"github.com/TrieOH/ts/internal/layout"

	"golang.org/x/tools/go/packages"
)

type world struct {
	fset      *token.FileSet
	api       *packages.Package // gen/openapi
	module    string
	pkgs      map[string]*packages.Package // feature dir (abs) → package
	cmp       []cmpResult
	cachetags *types.Package // nil when the Backend has none
}

func load(dir string) (*world, error) {
	cfg := &packages.Config{
		Fset: token.NewFileSet(),
		Dir:  dir,
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedModule,
	}
	patterns := []string{"./" + layout.OpenAPIDir, "./" + layout.FeaturesDir + "/..."}
	_, err := os.Stat(filepath.Join(dir, layout.CacheTagsDir))
	if err == nil {
		patterns = append(patterns, "./"+layout.CacheTagsDir)
	}
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		return nil, err
	}
	w := &world{fset: cfg.Fset, pkgs: map[string]*packages.Package{}}
	for _, p := range pkgs {
		if p.Name == "openapi" {
			w.api = p
			if p.Module != nil {
				w.module = p.Module.Path
			}
			continue
		}
		if p.Module != nil && p.PkgPath == p.Module.Path+"/"+layout.CacheTagsDir {
			w.cachetags = p.Types
			continue
		}
		if len(p.GoFiles) > 0 {
			abs, _ := filepath.Abs(filepath.Dir(p.GoFiles[0]))
			w.pkgs[abs] = p
		}
	}
	if w.api == nil || w.api.Types == nil {
		return nil, errors.New(layout.OpenAPIDir + " did not load: run oapi-codegen first")
	}
	if len(w.api.Errors) > 0 {
		return nil, fmt.Errorf("%s: %w", layout.OpenAPIDir, w.api.Errors[0])
	}
	return w, nil
}

// featPkg is a loaded feature package.
type featPkg struct {
	feat

	pkg         *packages.Package
	ops         types.Type // *Operations
	handWritten map[string]*ast.FuncDecl
}

func (w *world) feature(f feat) (*featPkg, error) {
	abs, _ := filepath.Abs(f.dir)
	p := w.pkgs[abs]
	if p == nil || p.Types == nil {
		return nil, fmt.Errorf("%s: package did not load", f.name)
	}
	fp := &featPkg{feat: f, pkg: p, handWritten: map[string]*ast.FuncDecl{}}
	if obj := p.Types.Scope().Lookup("Operations"); obj != nil {
		fp.ops = types.NewPointer(obj.Type())
	}
	for _, file := range p.Syntax {
		if strings.HasSuffix(w.fset.Position(file.Pos()).Filename, "_test.go") {
			continue
		}
		for _, d := range file.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv != nil && recvName(fn) == "Handlers" {
				fp.handWritten[fn.Name.Name] = fn
			}
		}
	}
	if len(fp.handWritten) > 0 && p.Types.Scope().Lookup("NewHandlers") == nil {
		return nil, fmt.Errorf("%s has handlers written by hand and nothing makes them: add to its handlers.go\n\ttype Handlers struct{ ops *Operations }\n\n\tfunc NewHandlers(ops *Operations) *Handlers { return &Handlers{ops: ops} }", f.name)
	}
	return fp, nil
}

func recvName(d *ast.FuncDecl) string {
	t := d.Recv.List[0].Type
	if s, ok := t.(*ast.StarExpr); ok {
		t = s.X
	}
	if id, ok := t.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

// handler is one generated handler.
type handler struct {
	name    string
	src     string
	imports map[string]string // path → name
}

// source is one request input: a path parameter, a query parameter, a body
// field or the whole body.
type source struct {
	expr string
	name string
	typ  types.Type
	used bool
}

var successRe = regexp.MustCompile(`^(2\d\d)(JSON)?Response$`)

// gen is the state of deriving one handler.
type gen struct {
	w     *world
	fp    *featPkg
	srcs  []*source
	whole *source  // the body as a whole, when there is a JSON body
	pre   []string // statements before the call: what fromPath fills
	imps  map[string]string
	own   bool // write it as the feature itself would, to compare with a hand-written one
}

func (g *gen) qual(p *types.Package) string {
	if g.own && p == g.fp.pkg.Types {
		return ""
	}
	g.imps[p.Path()] = p.Name()
	return p.Name()
}

// derive writes the handler of an operation as a call to Operations.op, or
// says why it can't be done exactly.
func (w *world) derive(fp *featPkg, spec operation, op string, own bool) (*handler, error) {
	name := goName(spec.id)
	if fp.ops == nil {
		return nil, errors.New("the feature has no Operations type")
	}
	g := &gen{w: w, fp: fp, imps: map[string]string{}, own: own}
	g.qual(w.api.Types)

	success, empty, err := w.success(name)
	if err != nil {
		return nil, err
	}
	sig, err := g.signature(op)
	if err != nil {
		return nil, err
	}
	err = g.inputs(name)
	if err != nil {
		return nil, err
	}
	args, caller, err := g.args(sig, spec.secured)
	if err != nil {
		return nil, err
	}
	err = g.allUsed(op)
	if err != nil {
		return nil, err
	}
	ret, err := g.response(sig, success, op)
	if err != nil {
		return nil, err
	}
	hooks, err := g.hooks(spec, sig)
	if err != nil {
		return nil, err
	}
	var none string
	if empty != nil {
		if sig.Results().Len() != 2 || !nilable(sig.Results().At(0).Type()) {
			return nil, fmt.Errorf("the 204 needs Operations.%s to return a pointer, nil for the 204", op)
		}
		none = types.TypeString(empty.Type(), g.qual) + "{}"
	}

	api := w.api.Types.Name()
	reqName := "req"
	if len(g.srcs) == 0 && g.whole == nil {
		reqName = "_"
	}
	call := "h.ops." + op + "(" + strings.Join(args, ", ") + ")"
	var b strings.Builder
	fmt.Fprintf(&b, "func (h *%s) %s(ctx context.Context, %s %s.%sRequestObject) (%s.%sResponseObject, error) {\n", g.receiver(), name, reqName, api, name, api, name)
	if caller != "" {
		fmt.Fprintf(&b, "%s, err := %s\nif err != nil {\nreturn nil, err\n}\n", callerParam, caller)
	}
	for _, p := range g.pre {
		b.WriteString(p + "\n")
	}
	if sig.Results().Len() == 1 {
		assign := ":="
		if caller != "" {
			assign = "="
		}
		fmt.Fprintf(&b, "err %s %s\n", assign, call)
	} else {
		fmt.Fprintf(&b, "res, err := %s\n", call)
	}
	b.WriteString("if err != nil {\nreturn nil, err\n}\n")
	if none != "" {
		fmt.Fprintf(&b, "if res == nil {\nreturn %s, nil\n}\n", none)
	}
	b.WriteString(hooks)
	fmt.Fprintf(&b, "return %s, nil\n}\n", ret)
	err = g.reachable(b.String(), op)
	if err != nil {
		return nil, err
	}
	return &handler{name: name, src: b.String(), imports: g.imps}, nil
}

// allUsed refuses a request input that no argument takes.
func (g *gen) allUsed(op string) error {
	for _, s := range g.srcs {
		if !s.used {
			return fmt.Errorf("request input %s is not passed to Operations.%s", s.expr, op)
		}
	}
	return nil
}

// receiver is the type the handler is a method of.
func (g *gen) receiver() string {
	if g.own {
		return "Handlers"
	}
	return layout.HandlersType(g.fp.name)
}

// reachable refuses a handler that names something only the feature's own
// package can: it's written into another one.
func (g *gen) reachable(src, op string) error {
	if g.own {
		return nil
	}
	private := regexp.MustCompile(`\b` + g.fp.pkg.Types.Name() + `\.[a-z]\w*`).FindString(src)
	if private == "" {
		return nil
	}
	return fmt.Errorf("operations.%s uses %s, which only its own package can: export it, or move it to models", op, private)
}

// success is the operation's one 2xx response type. An operation may also
// have a 204 next to one 2xx with a body (a read that can find nothing);
// that 204 is empty, and the handler answers it when the result is nil.
func (w *world) success(name string) (success, empty types.Object, err error) {
	scope := w.api.Types.Scope()
	var all []types.Object
	for _, n := range scope.Names() {
		if rest, ok := strings.CutPrefix(n, name); ok && successRe.MatchString(rest) {
			all = append(all, scope.Lookup(n))
		}
	}
	switch len(all) {
	case 0:
		return nil, nil, errors.New("no 2xx response")
	case 1:
		return all[0], nil, nil
	case 2:
		for i, o := range all {
			other := all[1-i]
			if o.Name() == name+"204Response" && !emptyStruct(other.Type()) {
				return other, o, nil
			}
		}
	}
	return nil, nil, errors.New("more than one success response")
}

func emptyStruct(t types.Type) bool {
	st, ok := t.Underlying().(*types.Struct)
	return ok && st.NumFields() == 0
}

// nilable reports whether a result can be nil to stand for nothing found.
func nilable(t types.Type) bool {
	_, ok := t.(*types.Pointer)
	return ok
}

// signature is Operations.<op>, which must take a context first and return
// (T, error) or error.
func (g *gen) signature(op string) (*types.Signature, error) {
	obj, _, _ := types.LookupFieldOrMethod(g.fp.ops, true, g.fp.pkg.Types, op)
	fn, ok := obj.(*types.Func)
	if !ok {
		return nil, fmt.Errorf("no Operations.%s", op)
	}
	sig := fn.Type().(*types.Signature)
	if sig.Params().Len() == 0 || types.TypeString(sig.Params().At(0).Type(), nil) != "context.Context" {
		return nil, fmt.Errorf("operations.%s does not take a context first", op)
	}
	res := sig.Results()
	if res.Len() == 0 || res.Len() > 2 || types.TypeString(res.At(res.Len()-1).Type(), nil) != "error" {
		return nil, fmt.Errorf("operations.%s does not return (T, error) or error", op)
	}
	return sig, nil
}

// inputs lists the request's inputs: path parameters, query parameters,
// body fields and the body as a whole.
func (g *gen) inputs(name string) error {
	reqObj := g.w.api.Types.Scope().Lookup(name + "RequestObject")
	if reqObj == nil {
		return errors.New("no " + name + "RequestObject in gen/openapi")
	}
	for f := range reqObj.Type().Underlying().(*types.Struct).Fields() {
		switch f.Name() {
		case "Body":
			ptr, ok := f.Type().(*types.Pointer)
			if !ok {
				return errors.New("the body is not JSON")
			}
			g.whole = &source{expr: "*req.Body", typ: ptr.Elem()}
			body, ok := ptr.Elem().Underlying().(*types.Struct)
			if !ok {
				// An array or other non-object body has no fields to
				// spread; it can only be passed whole, and must be.
				g.srcs = append(g.srcs, g.whole)
				continue
			}
			for i := range body.NumFields() {
				b := body.Field(i)
				if reflect.StructTag(body.Tag(i)).Get("json") == "-" {
					continue // not the request's: fromPath fills it
				}
				g.srcs = append(g.srcs, &source{expr: "req.Body." + b.Name(), name: b.Name(), typ: b.Type()})
			}
		case "Params":
			for p := range f.Type().Underlying().(*types.Struct).Fields() {
				g.srcs = append(g.srcs, &source{expr: "req.Params." + p.Name(), name: p.Name(), typ: p.Type()})
			}
		default:
			g.srcs = append(g.srcs, &source{expr: "req." + f.Name(), name: f.Name(), typ: f.Type()})
		}
	}
	return nil
}

// args fills every parameter after the context from the request, and one
// named caller from the context: caller is then how to read it.
func (g *gen) args(sig *types.Signature, secured bool) (args []string, caller string, err error) {
	args = []string{"ctx"}
	for i := 1; i < sig.Params().Len(); i++ {
		p := sig.Params().At(i)
		t := p.Type()
		switch {
		case p.Name() == callerParam:
			caller, err = g.caller(t, secured)
			if err != nil {
				return nil, "", err
			}
			args = append(args, callerParam)
		case g.whole != nil && !g.whole.used && types.Identical(t, g.whole.typ):
			g.whole.used = true
			for _, s := range g.srcs {
				if strings.HasPrefix(s.expr, "req.Body.") {
					s.used = true
				}
			}
			g.fromPath(t)
			args = append(args, g.whole.expr)
		case g.w.isInput(t):
			var fields []string
			for f := range t.Underlying().(*types.Struct).Fields() {
				if !f.Exported() {
					continue
				}
				if e, ok := g.take(f.Name(), f.Type()); ok {
					fields = append(fields, f.Name()+": "+e)
				}
			}
			if len(fields) == 0 {
				return nil, "", fmt.Errorf("nothing in the request fills %s", types.TypeString(t, nil))
			}
			args = append(args, types.TypeString(t, g.qual)+"{\n"+strings.Join(fields, ",\n")+",\n}")
		default:
			e, ok := g.take(p.Name(), t)
			if !ok {
				return nil, "", fmt.Errorf("nothing in the request matches argument %s %s%s", p.Name(), types.TypeString(t, nil), g.hint(t))
			}
			args = append(args, e)
		}
	}
	return args, caller, nil
}

// fromPath fills the body's fields that no client sends (json:"-") from the
// request's path and query, like the FormID of a CreateStepInput.
func (g *gen) fromPath(t types.Type) {
	st, ok := t.Underlying().(*types.Struct)
	if !ok {
		return
	}
	for i := range st.NumFields() {
		f := st.Field(i)
		if !f.Exported() || reflect.StructTag(st.Tag(i)).Get("json") != "-" {
			continue
		}
		if e, ok := g.take(f.Name(), f.Type()); ok {
			g.pre = append(g.pre, "req.Body."+f.Name()+" = "+e)
		}
	}
}

// take uses the one unused input named name that fits t: as it is, by
// address (a request field is addressable, so *T takes &req.Field) or by
// conversion between named strings and numbers of the same kind
// (models.EmailTemplateKind(req.Kind)).
func (g *gen) take(name string, t types.Type) (string, bool) {
	var hit *source
	var how string
	for _, s := range g.srcs {
		if s.used || norm(s.name) != norm(name) {
			continue
		}
		h := fit(s.typ, t)
		if h == "" {
			continue
		}
		if hit != nil {
			return "", false
		}
		hit, how = s, h
	}
	if hit == nil {
		return "", false
	}
	hit.used = true
	switch how {
	case "addr":
		return "&" + hit.expr, true
	case "conv":
		typ := types.TypeString(t, g.qual)
		if strings.HasPrefix(typ, "*") {
			typ = "(" + typ + ")"
		}
		return typ + "(" + hit.expr + ")", true
	}
	return hit.expr, true
}

// fit says how a value of type from fills a t: "as", "addr", "conv" or ""
// when it doesn't.
func fit(from, t types.Type) string {
	switch {
	case types.AssignableTo(from, t):
		return "as"
	case types.AssignableTo(types.NewPointer(from), t):
		return "addr"
	case sameBasic(from, t):
		return "conv"
	}
	// An optional field: *string fills a *models.Role.
	fp, ok1 := from.(*types.Pointer)
	tp, ok2 := t.(*types.Pointer)
	if ok1 && ok2 && sameBasic(fp.Elem(), tp.Elem()) {
		return "conv"
	}
	return ""
}

// hint names the one unused input of t's type, for a parameter whose name
// matches nothing.
func (g *gen) hint(t types.Type) string {
	var cand []string
	for _, s := range g.srcs {
		if !s.used && fit(s.typ, t) != "" {
			cand = append(cand, s.expr)
		}
	}
	if len(cand) == 1 {
		return " (rename it after " + cand[0] + "?)"
	}
	return ""
}

// response wraps the operation's result in the success response.
func (g *gen) response(sig *types.Signature, success types.Object, op string) (string, error) {
	resp := types.TypeString(success.Type(), g.qual)
	if sig.Results().Len() == 1 {
		st, ok := success.Type().Underlying().(*types.Struct)
		if !ok || st.NumFields() != 0 {
			return "", errors.New("the response has a body but Operations." + op + " returns none")
		}
		return resp + "{}", nil
	}
	r := sig.Results().At(0).Type()
	ret, ok := convert(r, success.Type(), resp)
	if !ok {
		return "", fmt.Errorf("%s does not convert to %s", types.TypeString(r, nil), success.Name())
	}
	return ret, nil
}

// convert wraps a result of type r into the success response s. A
// one-field s is an envelope unless r has its very shape (a model with
// one field).
func convert(r, s types.Type, sName string) (string, bool) {
	if p, ok := r.(*types.Pointer); ok && types.ConvertibleTo(p.Elem(), s) && (!wrapper(s) || sameShape(p.Elem(), s)) {
		return sName + "(*res)", true
	}
	if types.ConvertibleTo(r, s) && (!wrapper(s) || sameShape(r, s)) {
		return sName + "(res)", true
	}
	if st, ok := s.Underlying().(*types.Struct); ok && st.NumFields() == 1 && types.AssignableTo(r, st.Field(0).Type()) {
		return sName + "{" + st.Field(0).Name() + ": res}", true
	}
	return "", false
}

// sameBasic reports whether a and b are both strings, or both the same
// kind of number, so one converts to the other without loss.
func sameBasic(a, b types.Type) bool {
	ba, ok1 := a.Underlying().(*types.Basic)
	bb, ok2 := b.Underlying().(*types.Basic)
	return ok1 && ok2 && ba.Kind() == bb.Kind() && ba.Info()&(types.IsString|types.IsInteger) != 0
}

// sameShape reports whether a and b are the same struct, field for field.
func sameShape(a, b types.Type) bool {
	return types.Identical(a.Underlying(), b.Underlying())
}

// wrapper reports whether s is a one-field envelope ({items: [...]}), which
// takes the result as its field rather than by conversion.
func wrapper(s types.Type) bool {
	st, ok := s.Underlying().(*types.Struct)
	return ok && st.NumFields() == 1
}

// isInput reports whether t is one of the Backend's own struct types, which
// the handler fills field by field (models.CreateProjectInput).
func (w *world) isInput(t types.Type) bool {
	n, ok := t.(*types.Named)
	if !ok || n.Obj().Pkg() == nil || w.module == "" {
		return false
	}
	if _, ok := n.Underlying().(*types.Struct); !ok {
		return false
	}
	path := n.Obj().Pkg().Path()
	return path == w.module || strings.HasPrefix(path, w.module+"/")
}

func (w *world) render(fp *featPkg, gens []*handler) ([]byte, error) {
	pkg := fp.pkg.Types
	fileImports := map[string]string{pkg.Path(): pkg.Name()}
	if len(gens) > 0 {
		fileImports["context"] = "context"
	}
	for _, g := range gens {
		maps.Copy(fileImports, g.imports)
	}

	var b bytes.Buffer
	b.WriteString("// Code generated by ts gen (gluegen). DO NOT EDIT.\n\n")
	b.WriteString("package server\n\n")
	paths := make([]string, 0, len(fileImports))
	for p := range fileImports {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	b.WriteString("import (\n")
	for _, p := range paths {
		if fileImports[p] != filepath.Base(p) {
			b.WriteString(fileImports[p] + " ")
		}
		fmt.Fprintf(&b, "%q\n", p)
	}
	b.WriteString(")\n\n")
	recv := layout.HandlersType(fp.name)
	fmt.Fprintf(&b, "// %s serves the routes of %s; every one only translates.\n", recv, fp.name)
	fmt.Fprintf(&b, "type %s struct {\nops *%s.Operations\n}\n\n", recv, pkg.Name())
	sort.Slice(gens, func(i, j int) bool { return gens[i].name < gens[j].name })
	for _, g := range gens {
		b.WriteString(g.src + "\n")
	}
	out, err := format.Source(b.Bytes())
	if err != nil {
		return nil, fmt.Errorf("%w\n%s", err, b.String())
	}
	return out, nil
}
