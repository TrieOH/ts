package problemgen

import (
	"errors"
	"fmt"
	"go/types"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/schema"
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
	ms, err := Mismatches(specPath)
	if err != nil {
		return err
	}
	var problems []string
	for _, m := range ms {
		problems = append(problems, m.lines()...)
	}
	if len(problems) > 0 {
		return fmt.Errorf("x-problems and the code disagree:\n  %s\nts gen --fix proposes the fix (it shows the diff first)", strings.Join(problems, "\n  "))
	}
	return nil
}

// CheckConstraints refuses a constraint of the migrations that data can violate
// and no problem lists: the answer would be a 500. Only ts gen runs it. What
// adds to a backend mustn't, since it undoes its work when a check fails, and a
// new constraint has no problem yet.
func CheckConstraints(specPath string) error {
	b, err := load(specPath)
	if err != nil {
		return err
	}
	if !b.problemsOn {
		return nil
	}
	all, err := schema.Read(filepath.Join(filepath.Dir(specPath), layout.MigrationsDir))
	if err != nil {
		return err
	}
	for _, c := range b.constraints {
		delete(all, c.Name)
	}
	var missing []string
	for _, name := range slices.Sorted(maps.Keys(all)) {
		c := all[name]
		if !c.NeedsError() {
			continue
		}
		line := fmt.Sprintf("%s (%s on %s, %s)", name, c.Kind, c.Table, c.File)
		if c.Unnamed {
			line += ": Postgres chose this name, the migration gives none"
		}
		missing = append(missing, line)
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("no problem lists these constraints, so violating one answers 500:\n  %s\nts add problem <slug> --constraint <name> gives one its error", strings.Join(missing, "\n  "))
}

// Mismatch is where one operation's x-problems and its handler disagree:
// Missing is what the handler can answer that the list leaves out, Extra
// what the list names that nothing in the handler returns. check's error
// and ts gen --fix both come from it.
type Mismatch struct {
	OpID, Where    string
	Missing, Extra []string
}

func (m Mismatch) lines() []string {
	var out []string
	if len(m.Missing) > 0 {
		out = append(out, fmt.Sprintf("%s (%s): the handler can answer %s, which x-problems doesn't list", m.Where, m.OpID, strings.Join(m.Missing, ", ")))
	}
	if len(m.Extra) > 0 {
		out = append(out, fmt.Sprintf("%s (%s): x-problems lists %s, which nothing in the handler returns", m.Where, m.OpID, strings.Join(m.Extra, ", ")))
	}
	return out
}

// Mismatches is every operation whose x-problems and handler disagree, in
// the Backend at specPath's folder, once it is generated.
func Mismatches(specPath string) ([]Mismatch, error) {
	b, err := load(specPath)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(specPath)
	module, err := modulePath(dir)
	if err != nil {
		return nil, err
	}
	b.module = module
	_, err = b.bundle()
	if err != nil {
		return nil, err
	}
	if !b.problemsOn || (len(b.operations) == 0 && len(b.constraints) == 0) {
		return nil, nil // no x-problems lists or constraints to check
	}
	slugOf := map[string]string{}
	for _, p := range b.problems {
		slugOf[p.Name] = p.Slug
	}

	pkgs, prog, workspace, err := loadBackend(dir)
	if err != nil {
		return nil, err
	}

	rules, err := mapperRules(module, pkgs, slugOf)
	if err != nil {
		return nil, err
	}
	db, err := newDBModel(module, dir, pkgs, prog)
	if err != nil {
		return nil, err
	}

	handlers, err := handlerMethods(prog, module)
	if err != nil {
		return nil, err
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
	var out []Mismatch
	for _, op := range b.operations {
		fn := handlers[openapispec.GeneratedID(op.ID)]
		if fn == nil {
			// A raw route (a websocket, a stream) writes its own answer.
			continue
		}
		if m := compare(op, f.answered(fn, rules)); len(m.Missing)+len(m.Extra) > 0 {
			out = append(out, m)
		}
	}
	return out, nil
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
		return nil, nil, nil, errors.New("the backend doesn't build")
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
		return nil, nil, nil, errors.New("the backend doesn't build")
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
func compare(op operation, returned map[string]bool) Mismatch {
	m := Mismatch{OpID: op.ID, Where: op.Where}
	for slug := range returned {
		if !slices.Contains(op.Listed, slug) && !slices.Contains(op.Before, slug) {
			m.Missing = append(m.Missing, slug)
		}
	}
	for _, slug := range op.Listed {
		if !returned[slug] {
			m.Extra = append(m.Extra, slug)
		}
	}
	slices.Sort(m.Missing)
	return m
}

// handlerMethods are the strict server's methods by name: the generated
// Server of gen/server, which embeds every feature's handlers.
func handlerMethods(prog *ssa.Program, module string) (map[string]*ssa.Function, error) {
	server := prog.ImportedPackage(module + "/" + layout.ServerDir)
	if server == nil {
		return nil, fmt.Errorf("%s/%s isn't loaded", module, layout.ServerDir)
	}
	obj, ok := server.Pkg.Scope().Lookup("Server").(*types.TypeName)
	if !ok {
		return nil, fmt.Errorf("%s/%s has no Server type: run strictmount first", module, layout.ServerDir)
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
