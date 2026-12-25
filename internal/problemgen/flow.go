package problemgen

import (
	"go/types"
	"slices"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/tools/go/callgraph"
	"golang.org/x/tools/go/ssa"
)

// The error flow analysis behind `problemgen check`: which errors can a
// handler return? It follows error values, not calls: an error only counts
// when it can reach the handler's error result, so an error a service
// compares (errors.Is) or only logs is not one the handler answers.
//
// An abstract error value is a set of alternatives, each the set of
// identities one concrete error carries: the named error var (errs.ErrX),
// its type (*errs.XError), and what it wraps (a NotFoundError carries its
// Named error). The mapper picks a problem from those identities the way
// errors.Is and errors.As would. Placeholders stand for what a function
// can't know alone (its parameters, its free variables, what a function it
// was handed returns) and are filled in at each call site.

const maxAlts = 512

// alt is one concrete error's identities, sorted.
type alt []string

func (a alt) key() string { return strings.Join(a, "|") }

func (a alt) with(ids ...string) alt {
	out := slices.Clone(a)
	for _, id := range ids {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// errValue is an abstract error value: its alternatives by key.
type errValue map[string]alt

func single(ids ...string) errValue {
	v := errValue{}
	v.add(alt(nil).with(ids...))
	return v
}

func (v errValue) add(a alt) {
	if len(a) == 0 || len(v) >= maxAlts {
		return
	}
	v[a.key()] = a
}

func (v errValue) union(o errValue) {
	for _, a := range o {
		v.add(a)
	}
}

func (v errValue) equal(o errValue) bool {
	if len(v) != len(o) {
		return false
	}
	for k := range v {
		if _, ok := o[k]; !ok {
			return false
		}
	}
	return true
}

// wrap is every alternative of inner carried by base: a struct error whose
// field holds inner matches both.
func wrap(base alt, inner errValue) errValue {
	out := errValue{}
	if len(inner) == 0 {
		out.add(base)
		return out
	}
	for _, a := range inner {
		out.add(base.with(a...))
	}
	return out
}

// Identities.
func varID(obj *types.Var) string { return "var:" + obj.Pkg().Path() + "." + obj.Name() }

func typeID(t types.Type) string {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	n, ok := types.Unalias(t).(*types.Named)
	if !ok || n.Obj().Pkg() == nil {
		return ""
	}
	return "type:" + n.Obj().Pkg().Path() + "." + n.Obj().Name()
}

func queryID(name string) string { return "query:" + name }

// handlerID marks an error that goes through the ErrorHandler in
// parameter i: the caller's handler turns it into the database's errors.
func handlerID(i int) string { return "handler:" + strconv.Itoa(i) }
func paramID(i int) string   { return "param:" + strconv.Itoa(i) }
func freeID(i int) string    { return "free:" + strconv.Itoa(i) }

// callParamID is what calling the function in parameter i returns.
func callParamID(i int) string { return "callparam:" + strconv.Itoa(i) }

// funcValue is a function value resolved at a call site: the function and
// the bindings of its free variables, evaluated in the function that made
// the closure.
type funcValue struct {
	fn       *ssa.Function
	bindings []errValue
}

// flow computes the functions' summaries: the abstract value each one's
// error results take, in terms of its placeholders.
type flow struct {
	cg      *callgraph.Graph
	callees map[ssa.CallInstruction][]*ssa.Function
	// analyzed reports whether a function's body is followed: the
	// workspace's own code. Other code returns no error the mapper knows.
	analyzed func(*ssa.Function) bool
	// db models lib/database: the query calls and the error handler.
	db *dbModel

	summaries map[*ssa.Function][]errValue
	changed   bool
	// evaluating guards against cycles through phis and stores.
	evaluating map[ssa.Value]bool
}

func newFlow(cg *callgraph.Graph, analyzed func(*ssa.Function) bool, db *dbModel) *flow {
	f := &flow{
		cg:         cg,
		callees:    map[ssa.CallInstruction][]*ssa.Function{},
		analyzed:   analyzed,
		db:         db,
		summaries:  map[*ssa.Function][]errValue{},
		evaluating: map[ssa.Value]bool{},
	}
	for fn, node := range cg.Nodes {
		if fn == nil {
			continue
		}
		for _, e := range node.Out {
			if e.Site != nil {
				f.callees[e.Site] = append(f.callees[e.Site], e.Callee.Func)
			}
		}
	}
	return f
}

// solve iterates the summaries of every function reachable from roots to
// a fixed point.
func (f *flow) solve(roots []*ssa.Function) {
	var fns []*ssa.Function
	seen := map[*ssa.Function]bool{}
	var visit func(*ssa.Function)
	visit = func(fn *ssa.Function) {
		if fn == nil || seen[fn] {
			return
		}
		seen[fn] = true
		fns = append(fns, fn)
		node := f.cg.Nodes[fn]
		if node == nil {
			return
		}
		for _, e := range node.Out {
			if _, isGo := e.Site.(*ssa.Go); isGo {
				continue
			}
			visit(e.Callee.Func)
		}
		for _, anon := range fn.AnonFuncs {
			visit(anon)
		}
	}
	for _, r := range roots {
		visit(r)
	}
	// Callees before callers converges faster.
	slices.Reverse(fns)
	for range 50 {
		f.changed = false
		for _, fn := range fns {
			f.summarize(fn)
		}
		if !f.changed {
			return
		}
	}
}

func errorResults(sig *types.Signature) []int {
	var idx []int
	for i := range sig.Results().Len() {
		if isError(sig.Results().At(i).Type()) {
			idx = append(idx, i)
		}
	}
	return idx
}

var errorType = types.Universe.Lookup("error").Type().Underlying().(*types.Interface)

func isError(t types.Type) bool {
	if types.IsInterface(t) {
		return types.Identical(t.Underlying(), errorType)
	}
	return false
}

func implementsError(t types.Type) bool {
	return types.Implements(t, errorType) || types.Implements(types.NewPointer(t), errorType)
}

func (f *flow) summarize(fn *ssa.Function) {
	if !f.analyzed(fn) || fn.Blocks == nil {
		return
	}
	results := fn.Signature.Results()
	out := make([]errValue, results.Len())
	for i := range out {
		out[i] = errValue{}
	}
	for _, b := range fn.Blocks {
		ret, ok := b.Instrs[len(b.Instrs)-1].(*ssa.Return)
		if !ok {
			continue
		}
		for _, i := range errorResults(fn.Signature) {
			v := f.eval(fn, ret.Results[i])
			excluded := exclusions(b, ret.Results[i])
			for k, a := range v {
				if slices.ContainsFunc(a, func(id string) bool { return excluded[id] }) {
					delete(v, k)
				}
			}
			out[i].union(v)
		}
	}
	old := f.summaries[fn]
	same := old != nil
	for i := range out {
		if !same || !out[i].equal(old[i]) {
			same = false
		}
	}
	if !same {
		f.summaries[fn] = out
		f.changed = true
	}
}

// eval is the abstract error value v takes in fn.
func (f *flow) eval(fn *ssa.Function, v ssa.Value) errValue {
	if f.evaluating[v] {
		return errValue{}
	}
	f.evaluating[v] = true
	defer delete(f.evaluating, v)

	switch v := v.(type) {
	case *ssa.Parameter:
		for i, p := range fn.Params {
			if p == v {
				return single(paramID(i))
			}
		}
	case *ssa.FreeVar:
		for i, fv := range fn.FreeVars {
			if fv == v {
				return single(freeID(i))
			}
		}
	case *ssa.Phi:
		out := errValue{}
		for _, e := range v.Edges {
			out.union(f.eval(fn, e))
		}
		return out
	case *ssa.MakeInterface, *ssa.ChangeInterface, *ssa.ChangeType, *ssa.Convert, *ssa.TypeAssert:
		if x := converted(v); x != nil {
			return f.eval(fn, x)
		}
	case *ssa.Extract:
		switch t := v.Tuple.(type) {
		case *ssa.Call:
			return f.call(fn, t, v.Index)
		case *ssa.TypeAssert:
			if v.Index == 0 {
				return f.eval(fn, t.X)
			}
		}
	case *ssa.Call:
		return f.call(fn, v, 0)
	case *ssa.UnOp:
		if v.Op.String() == "*" {
			return f.load(fn, v.X)
		}
	case *ssa.Alloc:
		return f.structError(fn, v, v.Type())
	}
	return errValue{}
}

// converted is the value a conversion carries, or nil.
func converted(v ssa.Value) ssa.Value {
	switch v := v.(type) {
	case *ssa.MakeInterface:
		return v.X
	case *ssa.ChangeInterface:
		return v.X
	case *ssa.ChangeType:
		return v.X
	case *ssa.Convert:
		return v.X
	case *ssa.TypeAssert:
		if !v.CommaOk {
			return v.X
		}
	}
	return nil
}

// load is the value read through a pointer: a package-level error var, a
// struct error, or a local variable's stores (a named result a deferred
// func can set, a variable a closure captures).
func (f *flow) load(fn *ssa.Function, addr ssa.Value) errValue {
	switch a := addr.(type) {
	case *ssa.Global:
		if obj, ok := a.Object().(*types.Var); ok && implementsError(a.Type().(*types.Pointer).Elem()) {
			return single(varID(obj))
		}
		return errValue{}
	case *ssa.Alloc:
		elem := a.Type().(*types.Pointer).Elem()
		if !types.IsInterface(elem) {
			return f.structError(fn, a, elem)
		}
		out := f.stores(fn, a)
		// A closure that captures the variable can set it too.
		for _, ref := range *a.Referrers() {
			mc, ok := ref.(*ssa.MakeClosure)
			if !ok {
				continue
			}
			closure := mc.Fn.(*ssa.Function)
			for i, b := range mc.Bindings {
				if b == a && i < len(closure.FreeVars) {
					out.union(f.stores(closure, closure.FreeVars[i]))
				}
			}
		}
		return out
	case *ssa.FreeVar:
		// A captured variable: what the closure itself stores in it. What
		// its maker stores is out of reach here.
		return f.stores(fn, a)
	}
	return errValue{}
}

// stores is every error fn stores through addr.
func (f *flow) stores(fn *ssa.Function, addr ssa.Value) errValue {
	out := errValue{}
	for _, ref := range *addr.Referrers() {
		if st, ok := ref.(*ssa.Store); ok && st.Addr == addr {
			out.union(f.eval(fn, st.Val))
		}
	}
	return out
}

// structError is a struct allocation that is an error, carrying the
// errors stored in its fields.
func (f *flow) structError(fn *ssa.Function, a *ssa.Alloc, t types.Type) errValue {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	id := typeID(t)
	if id == "" || !implementsError(t) {
		return errValue{}
	}
	out := single(id)
	for _, ref := range *a.Referrers() {
		fa, ok := ref.(*ssa.FieldAddr)
		if !ok || fa.X != a {
			continue
		}
		for _, fref := range *fa.Referrers() {
			st, ok := fref.(*ssa.Store)
			if !ok || st.Addr != fa {
				continue
			}
			inner := f.eval(fn, st.Val)
			if len(inner) == 0 {
				continue
			}
			next := errValue{}
			for _, base := range out {
				next.union(wrap(base, inner))
			}
			out = next
		}
	}
	return out
}

// call is result index of the call site in fn.
func (f *flow) call(fn *ssa.Function, site *ssa.Call, index int) errValue {
	c := site.Common()
	sig := c.Signature()
	if index >= sig.Results().Len() || !isError(sig.Results().At(index).Type()) {
		return errValue{}
	}

	if out, ok := f.db.call(f, fn, c); ok {
		return out
	}

	// A call of a function the caller was handed: filled in by the caller.
	if !c.IsInvoke() {
		if p, ok := c.Value.(*ssa.Parameter); ok {
			for i, fp := range fn.Params {
				if fp == p {
					return single(callParamID(i))
				}
			}
		}
	}

	var targets []funcValue
	switch callee := c.Value.(type) {
	case *ssa.Function:
		targets = []funcValue{{fn: callee}}
	case *ssa.MakeClosure:
		fv := funcValue{fn: callee.Fn.(*ssa.Function)}
		for _, b := range callee.Bindings {
			fv.bindings = append(fv.bindings, f.eval(fn, b))
		}
		targets = []funcValue{fv}
	default:
		for _, t := range f.callees[site] {
			targets = append(targets, funcValue{fn: t})
		}
	}

	// The callee's parameters: the receiver first for an interface call.
	args := c.Args
	if c.IsInvoke() {
		args = append([]ssa.Value{c.Value}, c.Args...)
	}

	out := errValue{}
	for _, t := range targets {
		if special, ok := f.stdlib(fn, t.fn, args); ok {
			out.union(special)
			continue
		}
		if !f.analyzed(t.fn) {
			continue
		}
		sum := f.summaries[t.fn]
		if sum == nil || index >= len(sum) {
			continue
		}
		out.union(f.subst(fn, sum[index], args, t.bindings))
	}
	return out
}

// The kit's packages with a function that returns what the one it's given does.
const (
	kitCachePkg = "github.com/TrieOH/ts/kit/cache"
	kitAuditPkg = "github.com/TrieOH/ts/kit/audit"
)

// stdlib models the calls of other modules that carry errors through: the
// standard library's, and the kit's.
func (f *flow) stdlib(fn *ssa.Function, callee *ssa.Function, args []ssa.Value) (errValue, bool) {
	if callee.Pkg == nil {
		// An instantiation's origin is in a package.
		if o := callee.Origin(); o != nil && o.Pkg != nil {
			callee = o
		} else {
			return nil, false
		}
	}
	switch callee.Pkg.Pkg.Path() + "." + callee.Name() {
	case "fmt.Errorf", "errors.Join":
		out := errValue{}
		for _, a := range args {
			for _, e := range sliceElems(a) {
				out.union(f.eval(fn, e))
			}
		}
		return out, true
	case kitCachePkg + ".Get", kitAuditPkg + ".Change", databasePkg + ".InTx":
		return f.callArg(fn, args[len(args)-1]), true
	}
	return nil, false
}

// sliceElems are the values a variadic call stores in its slice.
func sliceElems(v ssa.Value) []ssa.Value {
	s, ok := v.(*ssa.Slice)
	if !ok {
		return nil
	}
	arr, ok := s.X.(*ssa.Alloc)
	if !ok {
		return nil
	}
	var out []ssa.Value
	for _, ref := range *arr.Referrers() {
		ia, ok := ref.(*ssa.IndexAddr)
		if !ok {
			continue
		}
		for _, r := range *ia.Referrers() {
			if st, ok := r.(*ssa.Store); ok && st.Addr == ia {
				out = append(out, st.Val)
			}
		}
	}
	return out
}

// subst fills a summary's placeholders in with what the call site passes.
// A placeholder the site can't fill drops out; an alternative left with
// no identity at all is an error nothing maps.
func (f *flow) subst(fn *ssa.Function, sum errValue, args []ssa.Value, bindings []errValue) errValue {
	out := errValue{}
	for _, a := range sum {
		var fixed alt
		var fills []errValue
		handler := -1
		for _, id := range a {
			kind, n, ok := placeholderOf(id)
			if !ok {
				fixed = append(fixed, id)
				continue
			}
			var fill errValue
			switch kind {
			case "handler":
				handler = n
			case "param":
				if n < len(args) {
					fill = f.eval(fn, args[n])
				}
			case "free":
				if n < len(bindings) {
					fill = bindings[n]
				}
			case "callparam":
				if n < len(args) {
					fill = f.callArg(fn, args[n])
				}
			}
			if len(fill) > 0 {
				fills = append(fills, fill)
			}
		}
		acc := []alt{fixed}
		for _, fill := range fills {
			var next []alt
			for _, base := range acc {
				for _, inner := range fill {
					next = append(next, base.with(inner...))
				}
			}
			acc = next
			if len(acc) > maxAlts {
				acc = acc[:maxAlts]
			}
		}
		for _, x := range acc {
			filled := alt(nil).with(x...)
			if handler >= 0 && handler < len(args) {
				out.union(f.db.through(fn, args[handler], filled))
				continue
			}
			out.add(filled)
		}
	}
	return out
}

func placeholderOf(id string) (string, int, bool) {
	kind, n, ok := strings.Cut(id, ":")
	if !ok {
		return "", 0, false
	}
	switch kind {
	case "param", "free", "callparam", "handler":
		i, err := strconv.Atoi(n)
		return kind, i, err == nil
	}
	return "", 0, false
}

// callArg is what calling the function value arg returns.
func (f *flow) callArg(fn *ssa.Function, arg ssa.Value) errValue {
	switch a := arg.(type) {
	case *ssa.Function:
		if sum := f.summaries[a]; len(sum) > 0 {
			return f.lastError(a, sum, nil, nil, fn)
		}
	case *ssa.MakeClosure:
		callee := a.Fn.(*ssa.Function)
		var bindings []errValue
		for _, b := range a.Bindings {
			bindings = append(bindings, f.eval(fn, b))
		}
		if sum := f.summaries[callee]; len(sum) > 0 {
			return f.lastError(callee, sum, nil, bindings, fn)
		}
	case *ssa.Parameter:
		for i, p := range fn.Params {
			if p == a {
				return single(callParamID(i))
			}
		}
	}
	return errValue{}
}

// lastError is a function's last error result, its free variables bound.
// Its parameters are the callee's own: nothing the caller can fill.
func (f *flow) lastError(callee *ssa.Function, sum []errValue, args []ssa.Value, bindings []errValue, in *ssa.Function) errValue {
	idx := errorResults(callee.Signature)
	if len(idx) == 0 {
		return errValue{}
	}
	return f.subst(in, sum[idx[len(idx)-1]], args, bindings)
}

// exclusions are the errors a returned value can't be in block b: every
// errors.Is(v, ErrX), errors.As(v, &x) or v == ErrX test on the same value
// whose false branch b is under. `if errors.Is(err, X) { return Y }; return
// err` returns Y for X, never X.
func exclusions(b *ssa.BasicBlock, v ssa.Value) map[string]bool {
	out := map[string]bool{}
	root := underlying(v)
	for d := b.Idom(); d != nil; d = d.Idom() {
		ifs, ok := d.Instrs[len(d.Instrs)-1].(*ssa.If)
		if !ok || len(d.Succs) != 2 {
			continue
		}
		id, tested, negated := errorTest(ifs.Cond)
		if id == "" || underlying(tested) != root {
			continue
		}
		falseSucc := d.Succs[1]
		if negated {
			falseSucc = d.Succs[0]
		}
		if len(falseSucc.Preds) == 1 && falseSucc.Dominates(b) {
			out[id] = true
		}
	}
	return out
}

func underlying(v ssa.Value) ssa.Value {
	for {
		switch x := v.(type) {
		case *ssa.MakeInterface:
			v = x.X
		case *ssa.ChangeInterface:
			v = x.X
		case *ssa.ChangeType:
			v = x.X
		default:
			return v
		}
	}
}

// errorTest reads a condition that tests an error's identity: the
// identity, the error tested, and whether the test is negated.
func errorTest(cond ssa.Value) (string, ssa.Value, bool) {
	switch c := cond.(type) {
	case *ssa.UnOp:
		if c.Op.String() == "!" {
			id, v, neg := errorTest(c.X)
			return id, v, !neg
		}
	case *ssa.BinOp:
		op := c.Op.String()
		if op != "==" && op != "!=" {
			return "", nil, false
		}
		for _, pair := range [][2]ssa.Value{{c.X, c.Y}, {c.Y, c.X}} {
			if id := globalErr(pair[1]); id != "" {
				return id, pair[0], op == "!="
			}
		}
	case *ssa.Call:
		callee := c.Common().StaticCallee()
		if callee == nil || callee.Pkg == nil || callee.Pkg.Pkg.Path() != "errors" || len(c.Common().Args) != 2 {
			return "", nil, false
		}
		args := c.Common().Args
		switch callee.Name() {
		case "Is":
			if id := globalErr(args[1]); id != "" {
				return id, args[0], false
			}
		case "As":
			if mi, ok := args[1].(*ssa.MakeInterface); ok {
				if ptr, ok := mi.X.Type().(*types.Pointer); ok {
					if id := typeID(ptr.Elem()); id != "" {
						return id, args[0], false
					}
				}
			}
		}
	}
	return "", nil, false
}

// globalErr is the id of a package-level error var v loads.
func globalErr(v ssa.Value) string {
	v = underlying(v)
	load, ok := v.(*ssa.UnOp)
	if !ok || load.Op.String() != "*" {
		return ""
	}
	g, ok := load.X.(*ssa.Global)
	if !ok {
		return ""
	}
	if obj, ok := g.Object().(*types.Var); ok {
		return varID(obj)
	}
	return ""
}
