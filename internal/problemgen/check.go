package problemgen

import (
	"errors"
	"fmt"
	"go/types"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/kit/openapispec"

	"golang.org/x/tools/go/callgraph/cha"
	"golang.org/x/tools/go/callgraph/vta"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"
)

// check compares each operation's x-problems with what its handler can
// return (`problemgen check api-spec.yml`, after the Backend is
// generated). The list is written by hand; this only says where it and
// the code disagree: a problem the handler can answer that the list
// leaves out, or one the list names that nothing in the handler returns.
// Problems answered before the handler (auth, scope, binding, validation,
// a 500) are the spec's own and aren't checked here.
func check(specPath string) error {
	b, err := load(specPath)
	if err != nil {
		return err
	}
	dir := filepath.Dir(specPath)
	module, err := modulePath(dir)
	if err != nil {
		return err
	}
	b.module = module
	_, err = b.bundle()
	if err != nil {
		return err
	}
	if !b.problemsOn || (len(b.operations) == 0 && len(b.constraints) == 0) {
		return nil // no x-problems lists or constraints to check
	}
	slugOf := map[string]string{}
	for _, p := range b.problems {
		slugOf[p.Name] = p.Slug
	}

	pkgs, prog, workspace, err := loadBackend(dir)
	if err != nil {
		return err
	}

	rules, err := mapperRules(module, pkgs, slugOf)
	if err != nil {
		return err
	}
	db, err := newDBModel(module, dir, pkgs, prog)
	if err != nil {
		return err
	}

	handlers, err := handlerMethods(prog, module)
	if err != nil {
		return err
	}
	var roots []*ssa.Function
	for _, fn := range handlers {
		roots = append(roots, fn)
	}

	fns := ssautil.AllFunctions(prog)
	cg := vta.CallGraph(fns, cha.CallGraph(prog))
	analyzed := func(fn *ssa.Function) bool {
		if fn.Synthetic != "" && fn.Pkg == nil {
			return true
		}
		if o := fn.Origin(); o != nil {
			fn = o
		}
		return fn.Pkg != nil && workspace[fn.Pkg.Pkg.Path()]
	}
	f := newFlow(cg, analyzed, db)
	f.solve(roots)
	var problems []string
	for _, op := range b.operations {
		fn := handlers[openapispec.GeneratedID(op.ID)]
		if fn == nil {
			// A raw route (a websocket, a stream) writes its own answer.
			continue
		}
		problems = append(problems, compare(op, f.answered(fn, rules))...)
	}
	if len(problems) > 0 {
		return fmt.Errorf("x-problems and the code disagree:\n  %s", strings.Join(problems, "\n  "))
	}
	return nil
}

// loadBackend loads the Backend's packages and builds their SSA. workspace
// are the packages the analysis follows: those of the go.work modules, and
// the kit's, whose errors (an access check's insufficient-role) are the
// Backend's answers too, whether the kit is a workspace module or a
// downloaded release.
//
// Loading runs in two passes so we only parse, type-check from source, and
// build SSA for workspace packages (not the entire stdlib and third-party
// transitive graph, which flow analysis never enters).
func loadBackend(dir string) ([]*packages.Package, *ssa.Program, map[string]bool, error) {
	metaCfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedImports | packages.NeedDeps | packages.NeedModule,
		Dir:  dir,
	}
	meta, err := packages.Load(metaCfg, "./...")
	if err != nil {
		return nil, nil, nil, err
	}
	if packages.PrintErrors(meta) > 0 {
		return nil, nil, nil, errors.New("the Backend doesn't build")
	}
	workspace := map[string]bool{}
	var patterns []string
	packages.Visit(meta, nil, func(p *packages.Package) {
		if p.Module != nil && (p.Module.Main || p.Module.Path == layout.KitModule) {
			if !workspace[p.PkgPath] {
				workspace[p.PkgPath] = true
				patterns = append(patterns, p.PkgPath)
			}
		}
	})
	if len(patterns) == 0 {
		return nil, nil, nil, errors.New("no workspace packages found")
	}
	cfg := &packages.Config{
		Mode: packages.LoadSyntax | packages.NeedModule,
		Dir:  dir,
	}
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		return nil, nil, nil, err
	}
	if packages.PrintErrors(pkgs) > 0 {
		return nil, nil, nil, errors.New("the Backend doesn't build")
	}
	prog, _ := ssautil.Packages(pkgs, ssa.InstantiateGenerics)
	prog.Build()
	return pkgs, prog, workspace, nil
}

// answered are the problems fn's errors get from the mapper.
func (f *flow) answered(fn *ssa.Function, rules []rule) map[string]bool {
	out := map[string]bool{}
	sum := f.summaries[fn]
	if sum == nil {
		return out
	}
	for _, i := range errorResults(fn.Signature) {
		for _, a := range sum[i] {
			for _, slug := range answer(rules, a) {
				out[slug] = true
			}
		}
	}
	return out
}

// compare is where an operation's list and its handler disagree.
func compare(op operation, returned map[string]bool) []string {
	var missing, extra, out []string
	for slug := range returned {
		if !slices.Contains(op.Listed, slug) && !slices.Contains(op.Before, slug) {
			missing = append(missing, slug)
		}
	}
	for _, slug := range op.Listed {
		if !returned[slug] {
			extra = append(extra, slug)
		}
	}
	slices.Sort(missing)
	if len(missing) > 0 {
		out = append(out, fmt.Sprintf("%s (%s): the handler can answer %s, which x-problems doesn't list", op.Where, op.ID, strings.Join(missing, ", ")))
	}
	if len(extra) > 0 {
		out = append(out, fmt.Sprintf("%s (%s): x-problems lists %s, which nothing in the handler returns", op.Where, op.ID, strings.Join(extra, ", ")))
	}
	return out
}

// handlerMethods are the strict server's methods by name: the generated
// server type in internal/app, which embeds every feature's Handlers.
func handlerMethods(prog *ssa.Program, module string) (map[string]*ssa.Function, error) {
	app := prog.ImportedPackage(module + "/internal/app")
	if app == nil {
		return nil, fmt.Errorf("%s/internal/app isn't loaded", module)
	}
	obj, ok := app.Pkg.Scope().Lookup("server").(*types.TypeName)
	if !ok {
		return nil, fmt.Errorf("%s/internal/app has no server type: run strictmount first", module)
	}
	ptr := types.NewPointer(obj.Type())
	out := map[string]*ssa.Function{}
	mset := prog.MethodSets.MethodSet(ptr)
	for sel := range mset.Methods() {
		fn := prog.MethodValue(sel)
		if fn == nil {
			continue
		}
		// Promotion wrappers call the feature's own method.
		if fn.Synthetic != "" {
			if inner := wrapped(fn); inner != nil {
				fn = inner
			}
		}
		out[sel.Obj().Name()] = fn
	}
	return out, nil
}

// wrapped is the method a promotion wrapper calls.
func wrapped(fn *ssa.Function) *ssa.Function {
	for _, b := range fn.Blocks {
		for _, instr := range b.Instrs {
			if c, ok := instr.(ssa.CallInstruction); ok {
				if callee := c.Common().StaticCallee(); callee != nil {
					return callee
				}
			}
		}
	}
	return nil
}

// Check compares each operation's x-problems with the errors its handler
// can return, once the Backend at specPath's folder is generated.
func Check(specPath string) error { return check(specPath) }
