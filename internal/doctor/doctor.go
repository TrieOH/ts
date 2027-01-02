// Package doctor is ts doctor: what a Backend declares and nothing uses, and
// the shapes that make one do more work than it needs to. Unlike ts status,
// it type-checks the Backend, so what it says is certain enough to fail CI.
package doctor

import (
	"cmp"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/tools/go/packages"

	"github.com/TrieOH/ts/internal/jobgen"
	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/queries"
	"github.com/TrieOH/ts/kit/edgeroutes"
)

// What each finding is about.
const (
	// DeadConfig is a field of app.Config nothing reads: its variable is
	// asked for on every deploy and changes nothing.
	DeadConfig = "DEAD_CONFIG"
	// DeadDeps is a field of a Deps struct its package never uses.
	DeadDeps = "DEAD_DEPS"
	// DeadPort is a method of an interface nobody calls.
	DeadPort = "DEAD_PORT"
	// DeadSQL is a query no Go code outside tests runs.
	DeadSQL = "DEAD_SQL"
	// LeakedOpenAPI is hand-written code that uses the generated bindings,
	// which only the handlers and Build know.
	LeakedOpenAPI = "LEAKED_OPENAPI"
	// DoubleHop is an operation that only calls another one.
	DoubleHop = "DOUBLE_HOP"
	// NoClock is a job with a schedule that no cron of the Worker fires: it
	// never runs in production.
	NoClock = "NO_CLOCK"
	// StaleRoutes is a Worker whose route list isn't the spec's: it answers
	// 404 for a new path, or wakes the container for one that is gone.
	StaleRoutes = "STALE_ROUTES"
)

// Finding is one thing to fix.
type Finding struct {
	Check string `json:"check"`
	File  string `json:"file"` // relative to the Backend's root
	Line  int    `json:"line"`
	What  string `json:"what"`
	Fix   string `json:"fix"`
}

func (f Finding) String() string {
	return fmt.Sprintf("%s:%d: %s: %s", f.File, f.Line, f.Check, f.What)
}

// Check examines the generated Backend at root (after ts gen).
func Check(root string) ([]Finding, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	pkgs, err := packages.Load(&packages.Config{Mode: packages.LoadSyntax | packages.NeedModule, Dir: root}, "./...")
	if err != nil {
		return nil, err
	}
	var problems []error
	packages.Visit(pkgs, nil, func(p *packages.Package) {
		for _, e := range p.Errors {
			problems = append(problems, e)
		}
	})
	if len(problems) > 0 {
		return nil, fmt.Errorf("the backend doesn't build (ts gen first?): %w", problems[0])
	}
	if len(pkgs) == 0 || pkgs[0].Module == nil {
		return nil, errors.New("no Go packages here")
	}
	d := &doctor{root: root, module: pkgs[0].Module.Path, pkgs: pkgs, used: map[types.Object]bool{}, called: map[string]bool{}}
	for _, p := range pkgs {
		d.uses(p)
	}
	for _, p := range pkgs {
		d.declarations(p)
	}
	err = errors.Join(d.sql(), d.routes(), d.schedule(), d.tests())
	if err != nil {
		return nil, err
	}
	slices.SortFunc(d.found, func(a, b Finding) int {
		return cmp.Or(strings.Compare(a.File, b.File), a.Line-b.Line, strings.Compare(a.What, b.What))
	})
	return d.found, nil
}

type doctor struct {
	root, module string
	pkgs         []*packages.Package
	used         map[types.Object]bool // fields and methods some code reads or calls
	called       map[string]bool       // names of the methods called on an interface
	found        []Finding
}

func (d *doctor) add(check string, pos token.Position, what, fix string) {
	file, err := filepath.Rel(d.root, pos.Filename)
	if err != nil {
		file = pos.Filename
	}
	d.found = append(d.found, Finding{Check: check, File: filepath.ToSlash(file), Line: pos.Line, What: what, Fix: fix})
}

// uses records what a package's code reads and calls. Filling a field in, as a
// literal's key or in an assignment, isn't reading it.
func (d *doctor) uses(p *packages.Package) {
	for _, file := range p.Syntax {
		filled := map[*ast.Ident]bool{}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CompositeLit:
				for _, e := range n.Elts {
					if kv, ok := e.(*ast.KeyValueExpr); ok {
						if key, ok := kv.Key.(*ast.Ident); ok {
							filled[key] = true
						}
					}
				}
			case *ast.AssignStmt:
				if n.Tok != token.ASSIGN {
					break
				}
				for _, l := range n.Lhs {
					if sel, ok := l.(*ast.SelectorExpr); ok {
						filled[sel.Sel] = true
					}
				}
			case *ast.SelectorExpr:
				sel := p.TypesInfo.Selections[n]
				if sel == nil {
					break
				}
				if sel.Kind() != types.FieldVal && types.IsInterface(sel.Recv()) {
					d.called[sel.Obj().Name()] = true
				}
				// x.Field through an embedded struct reads that one too.
				d.through(sel)
			}
			return true
		})
		for id, obj := range p.TypesInfo.Uses {
			if !filled[id] && id.Pos() >= file.FileStart && id.Pos() < file.FileEnd {
				d.used[origin(obj)] = true
			}
		}
	}
}

// through marks the embedded fields a selection goes through as used.
func (d *doctor) through(sel *types.Selection) {
	t := sel.Recv()
	index := sel.Index()
	for _, i := range index[:len(index)-1] {
		if ptr, ok := t.Underlying().(*types.Pointer); ok {
			t = ptr.Elem()
		}
		st, ok := t.Underlying().(*types.Struct)
		if !ok {
			return
		}
		d.used[origin(st.Field(i))] = true
		t = st.Field(i).Type()
	}
}

// origin is the generic declaration of an instantiated field or method.
func origin(obj types.Object) types.Object {
	switch o := obj.(type) {
	case *types.Var:
		return o.Origin()
	case *types.Func:
		return o.Origin()
	}
	return obj
}

// declarations checks what a package's hand-written files declare.
func (d *doctor) declarations(p *packages.Package) {
	dir := strings.TrimPrefix(strings.TrimPrefix(p.PkgPath, d.module), "/")
	for _, file := range p.Syntax {
		if ast.IsGenerated(file) {
			continue
		}
		d.bindings(p, dir, file)
		for _, decl := range file.Decls {
			switch decl := decl.(type) {
			case *ast.GenDecl:
				for _, spec := range decl.Specs {
					if ts, ok := spec.(*ast.TypeSpec); ok {
						d.typeSpec(p, dir, ts)
					}
				}
			case *ast.FuncDecl:
				d.hop(p, decl)
			}
		}
	}
}

func (d *doctor) typeSpec(p *packages.Package, dir string, ts *ast.TypeSpec) {
	switch t := ts.Type.(type) {
	case *ast.StructType:
		switch {
		case ts.Name.Name == "Config" && dir == layout.AppDir:
			d.fields(p, t, func(name string, pos token.Position) {
				d.add(DeadConfig, pos, "Config."+name+" is never read", "delete it, its line in .example.env and wherever it is set")
			})
		case ts.Name.Name == "Deps":
			d.fields(p, t, func(name string, pos token.Position) {
				d.add(DeadDeps, pos, p.Name+".Deps."+name+" is never used", "delete it, and what Build opens only for it")
			})
		}
	case *ast.InterfaceType:
		for _, m := range t.Methods.List {
			for _, name := range m.Names {
				// By name: a value of this interface may be called through
				// another one with the same method.
				if !d.called[name.Name] {
					d.add(DeadPort, p.Fset.Position(name.Pos()), p.Name+"."+ts.Name.Name+"."+name.Name+" is never called", "delete it from the interface")
				}
			}
		}
	}
}

// fields calls dead with each named field of a struct that nothing reads.
func (d *doctor) fields(p *packages.Package, st *ast.StructType, dead func(name string, pos token.Position)) {
	for _, f := range st.Fields.List {
		for _, name := range f.Names {
			if obj := p.TypesInfo.Defs[name]; obj != nil && !d.used[obj] {
				dead(name.Name, p.Fset.Position(name.Pos()))
			}
		}
	}
}

// bindings finds a hand-written import of gen/openapi. Only Build, which
// mounts it, and a feature's own handlers.go, which stands in for a generated
// one, need it.
func (d *doctor) bindings(p *packages.Package, dir string, file *ast.File) {
	pos := p.Fset.Position(file.Package)
	if dir == layout.AppDir || strings.HasPrefix(dir, layout.FeaturesDir+"/") && filepath.Base(pos.Filename) == "handlers.go" {
		return
	}
	d.imports(p.Fset, file, "hand-written code imports "+layout.OpenAPIDir, "take and return models: the generated handler translates")
}

// tests finds a test that imports gen/openapi: the client has types of its own.
func (d *doctor) tests() error {
	fset := token.NewFileSet()
	return filepath.WalkDir(d.root, func(path string, _ fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(path, "_test.go") {
			return err
		}
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		d.imports(fset, file, "a test imports "+layout.OpenAPIDir, "use the types of "+layout.ClientDir)
		return nil
	})
}

func (d *doctor) imports(fset *token.FileSet, file *ast.File, what, fix string) {
	for _, imp := range file.Imports {
		if strings.Trim(imp.Path.Value, `"`) == d.module+"/"+layout.OpenAPIDir {
			d.add(LeakedOpenAPI, fset.Position(imp.Pos()), what, fix)
		}
	}
}

// hop finds an operation whose whole body calls another one with what it was
// given: a second name for it, or the only way to a method that could be it.
func (d *doctor) hop(p *packages.Package, fn *ast.FuncDecl) {
	if fn.Recv == nil || !fn.Name.IsExported() || fn.Body == nil || len(fn.Body.List) != 1 || receiver(p, fn) != "Operations" {
		return
	}
	ret, ok := fn.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return
	}
	call, ok := ret.Results[0].(*ast.CallExpr)
	if !ok {
		return
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return
	}
	target, ok := p.TypesInfo.Uses[sel.Sel].(*types.Func)
	if !ok || target.Pkg() != p.Types || target.Signature().Recv() == nil || named(target.Signature().Recv().Type()) != "Operations" {
		return
	}
	for _, a := range call.Args {
		id, ok := a.(*ast.Ident)
		if !ok {
			return
		}
		if _, given := p.TypesInfo.Uses[id].(*types.Var); !given {
			return // a constant: it says which of two things to do
		}
	}
	if !target.Exported() && callers(p, target) > 1 {
		return // a helper of several operations
	}
	d.add(DoubleHop, p.Fset.Position(fn.Name.Pos()), fn.Name.Name+" only calls "+sel.Sel.Name, "keep one of the two, named after the operationId")
}

func callers(p *packages.Package, fn *types.Func) int {
	n := 0
	for _, obj := range p.TypesInfo.Uses {
		if obj == fn {
			n++
		}
	}
	return n
}

func receiver(p *packages.Package, fn *ast.FuncDecl) string {
	obj, ok := p.TypesInfo.Defs[fn.Name].(*types.Func)
	if !ok {
		return ""
	}
	return named(obj.Signature().Recv().Type())
}

// named is the name of t, or of what it points to.
func named(t types.Type) string {
	if ptr, ok := t.(*types.Pointer); ok {
		t = ptr.Elem()
	}
	if n, ok := t.(*types.Named); ok {
		return n.Obj().Name()
	}
	return ""
}

// sql finds the queries nothing runs, called or queued.
func (d *doctor) sql() error {
	qs, err := queries.Read(d.root)
	if err != nil || len(qs) == 0 {
		return err
	}
	ran := map[string]bool{}
	for _, p := range d.pkgs {
		if p.PkgPath == d.module+"/"+layout.SQLCDir {
			continue
		}
		for _, obj := range p.TypesInfo.Uses {
			if fn, ok := obj.(*types.Func); ok && fn.Pkg() != nil && fn.Pkg().Path() == d.module+"/"+layout.SQLCDir {
				ran[strings.TrimPrefix(fn.Name(), "Queue")] = true
				ran[fn.Name()] = true
			}
		}
	}
	for _, q := range qs {
		if !ran[q.Name] {
			d.add(DeadSQL, token.Position{Filename: filepath.Join(d.root, q.File), Line: q.Line}, q.Name+" is never run", "delete the query")
		}
	}
	return nil
}

// routes checks the committed route list of a Backend that has a Worker.
func (d *doctor) routes() error {
	on, err := layout.HasCloudflare(d.root)
	if err != nil || !on {
		return err
	}
	spec, err := os.ReadFile(filepath.Join(d.root, layout.BundleFile))
	if err != nil {
		return fmt.Errorf("the backend has no bundled spec (ts gen first?): %w", err)
	}
	err = edgeroutes.Verify(spec, d.root)
	if err != nil {
		d.add(StaleRoutes, token.Position{Filename: filepath.Join(d.root, edgeroutes.FileName), Line: 1}, err.Error(), "run ts gen, and commit the file")
	}
	return nil
}

var (
	workerSchedule = regexp.MustCompile(`(?s)\bSCHEDULE\b[^=]*=\s*\{(.*?)\}`)
	workerEntry    = regexp.MustCompile(`:\s*"([^"]+)"`)
)

// schedule checks that the Worker of a Backend that has one fires every
// interval its jobs run at.
func (d *doctor) schedule() error {
	on, err := layout.HasCloudflare(d.root)
	if err != nil || !on {
		return err
	}
	found, err := jobgen.Read(d.root)
	if err != nil {
		return err
	}
	worker, err := os.ReadFile(filepath.Join(d.root, layout.CloudflareDir, "src", "index.ts"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	fired := map[time.Duration]bool{}
	if m := workerSchedule.FindSubmatch(worker); m != nil {
		for _, e := range workerEntry.FindAllSubmatch(m[1], -1) {
			every, err := time.ParseDuration(string(e[1]))
			if err == nil {
				fired[every] = true
			}
		}
	}
	for _, j := range found {
		if j.Every > 0 && !fired[j.Every] {
			d.add(NoClock, j.Pos, j.Name+" runs "+j.When()+", and the Worker has no cron for that", fmt.Sprintf("add a cron to wrangler.jsonc, and to SCHEDULE in cloudflare/src/index.ts with %q", j.Every))
		}
	}
	return nil
}
