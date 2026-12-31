package problemgen

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"

	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/queries"
	"github.com/TrieOH/ts/internal/schema"
)

// dbModel is what a Backend's database can answer, read from its code and
// schema: which query can find no row (sqlc's :one), which tables a query
// writes, which constraints guard each table and the named error each
// registered constraint is answered with (problems.Constraints, ADR-0016).
// lib/database's ErrorHandler turns a query's error into those named
// errors; the analysis does the same with the query it was handed.
type dbModel struct {
	sqlcPkg string           // the Backend's sqlc package
	queries map[string]query // by sqlc method name
	// annotations are each query's, which name the errors of the generated
	// DB's method for it.
	annotations map[string]queries.Query
	errsPkg     string
	// guards are the registered constraints a write to a table can
	// violate; "-table" are the foreign keys a delete from it can.
	guards map[string][]guard
	// notFound are each repo's default not-found errors: the arguments of
	// the NewErrorHandler calls stored in a struct field.
	notFound map[fieldKey][]string
}

type query struct {
	one     bool                // :one, so it can find no row
	inserts []string            // tables it inserts into
	updates map[string][]string // tables it updates -> the columns it sets
	// sets are the columns an update sets to a string literal: table ->
	// column -> the literal.
	sets    map[string]map[string]string
	deletes []string // tables it deletes from
}

// guard is a registered constraint: its name, its named error and the words
// of its definition, which name the columns it reads. only is a partial unique
// index's predicate (column -> the literal it must equal), when it is a
// plain conjunction of such equalities.
type guard struct {
	name  string
	named string
	words map[string]bool
	only  map[string]string
}

// leaves reports whether an update that sets these literals moves every row
// it touches out of g's partial index: it sets a predicate column to
// another literal, so no row it writes is in the index to collide.
func (g guard) leaves(sets map[string]string) bool {
	for col, lit := range g.only {
		if v, ok := sets[col]; ok && v != lit {
			return true
		}
	}
	return false
}

var (
	sqlWhere   = regexp.MustCompile(`(?is)\bWHERE\b(.*)$`)
	sqlOrNot   = regexp.MustCompile(`(?i)\b(OR|NOT)\b`)
	sqlEqLit   = regexp.MustCompile(`(\w+)\s*=\s*'([^']*)'`)
	sqlSetLits = regexp.MustCompile(`(?:^|,)\s*(?:\w+\.)?(\w+)\s*=\s*'([^']*)'`)
)

// partialPredicate is a partial index's WHERE as column -> literal, or nil
// when it has none or is more than a conjunction of col = 'lit'.
func partialPredicate(text string) map[string]string {
	w := sqlWhere.FindStringSubmatch(text)
	if w == nil || sqlOrNot.MatchString(w[1]) {
		return nil
	}
	out := map[string]string{}
	for _, eq := range sqlEqLit.FindAllStringSubmatch(w[1], -1) {
		out[strings.ToLower(eq[1])] = eq[2]
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

type fieldKey struct {
	strct string // the struct's type id
	field int
}

const (
	databasePkg  = "github.com/TrieOH/ts/kit/database"
	notFoundType = "type:" + databasePkg + ".NotFoundError"
	violationTyp = "type:" + databasePkg + ".ViolationError"
	errNotFound  = "var:" + databasePkg + ".ErrNotFound"
	batchFailed  = "type:" + databasePkg + ".BatchError"
)

var (
	sqlcName  = regexp.MustCompile(`^-- name: (\w+) :(\w+)`)
	sqlInsert = regexp.MustCompile(`(?i)\bINSERT\s+INTO\s+(?:public\.)?(\w+)`)
	sqlUpdate = regexp.MustCompile(`(?is)\bUPDATE\s+(?:ONLY\s+)?(?:public\.)?(\w+)(?:\s+(?:AS\s+)?(\w+))?\s+SET\s+(.*?)(?:\bWHERE\b|\bRETURNING\b|\bFROM\b|;|$)`)
	sqlSetCol = regexp.MustCompile(`(?:^|,)\s*(?:\w+\.)?(\w+)\s*=`)
	sqlWord   = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)
	sqlDelete = regexp.MustCompile(`(?i)\bDELETE\s+FROM\s+(?:ONLY\s+)?(?:public\.)?(\w+)`)
)

func newDBModel(module, dir string, pkgs []*packages.Package, prog *ssa.Program) (*dbModel, error) {
	m := &dbModel{
		sqlcPkg:     module + "/" + layout.SQLCDir,
		errsPkg:     module + "/" + layout.ErrsDir,
		annotations: map[string]queries.Query{},
		queries:     map[string]query{},
		guards:      map[string][]guard{},
		notFound:    map[fieldKey][]string{},
	}
	var sqlcPkg, problemsPkg *packages.Package
	packages.Visit(pkgs, nil, func(p *packages.Package) {
		switch p.PkgPath {
		case m.sqlcPkg:
			sqlcPkg = p
		case module + "/" + layout.ProblemsDir:
			problemsPkg = p
		}
	})
	if sqlcPkg == nil {
		return m, nil
	}
	m.readQueries(sqlcPkg)
	annotated, err := queries.Read(dir)
	if err != nil {
		return nil, err
	}
	for _, q := range annotated {
		m.annotations[q.Name] = q
	}

	registry := registeredConstraints(problemsPkg)
	constraints, err := schema.Read(filepath.Join(dir, layout.MigrationsDir))
	if err != nil {
		return nil, err
	}
	for name, named := range registry {
		c, ok := constraints[name]
		if !ok {
			return nil, fmt.Errorf("the spec declares constraint %s, which no migration declares", name)
		}
		g := guard{name: name, named: named, words: words(c.Text), only: partialPredicate(c.Text)}
		m.guards[c.Table] = append(m.guards[c.Table], g)
		if c.References != "" {
			// Deleting a row another table still references violates
			// that table's foreign key.
			m.guards["-"+c.References] = append(m.guards["-"+c.References], g)
		}
	}
	m.readNotFound(prog)
	return m, nil
}

// readQueries reads sqlc's query constants: each is its name, its kind and
// its SQL.
func (m *dbModel) readQueries(p *packages.Package) {
	for _, f := range p.Syntax {
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, spec := range gd.Specs {
				vs := spec.(*ast.ValueSpec)
				for i, name := range vs.Names {
					c, ok := p.TypesInfo.Defs[name].(*types.Const)
					if !ok || i >= len(vs.Values) || c.Val().Kind() != constant.String {
						continue
					}
					name, q, ok := parseQuery(constant.StringVal(c.Val()))
					if ok {
						m.queries[name] = q
					}
				}
			}
		}
	}
}

// parseQuery reads one sqlc query: its name, whether it is :one, and the
// tables (and, for an update, the columns) it writes.
func parseQuery(sql string) (string, query, bool) {
	match := sqlcName.FindStringSubmatch(sql)
	if match == nil {
		return "", query{}, false
	}
	q := query{one: match[2] == "one", updates: map[string][]string{}, sets: map[string]map[string]string{}}
	for _, w := range sqlInsert.FindAllStringSubmatch(sql, -1) {
		q.inserts = append(q.inserts, strings.ToLower(w[1]))
	}
	for _, u := range sqlUpdate.FindAllStringSubmatch(sql, -1) {
		table := strings.ToLower(u[1])
		if table == "set" {
			continue // ON CONFLICT DO UPDATE: the insert's own table
		}
		for _, c := range sqlSetCol.FindAllStringSubmatch(u[3], -1) {
			q.updates[table] = append(q.updates[table], strings.ToLower(c[1]))
		}
		for _, c := range sqlSetLits.FindAllStringSubmatch(u[3], -1) {
			if q.sets[table] == nil {
				q.sets[table] = map[string]string{}
			}
			q.sets[table][strings.ToLower(c[1])] = c[2]
		}
	}
	for _, d := range sqlDelete.FindAllStringSubmatch(sql, -1) {
		q.deletes = append(q.deletes, strings.ToLower(d[1]))
	}
	return match[1], q, true
}

// registeredConstraints reads problems.Constraints, generated from the
// constraints the spec declares: constraint name -> the named error's id.
func registeredConstraints(p *packages.Package) map[string]string {
	out := map[string]string{}
	if p == nil {
		return out
	}
	for _, f := range p.Syntax {
		for _, decl := range f.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok || fd.Name.Name != "Constraints" || fd.Recv != nil {
				continue
			}
			ast.Inspect(fd, func(n ast.Node) bool {
				kv, ok := n.(*ast.KeyValueExpr)
				if !ok {
					return true
				}
				lit, ok := kv.Key.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				name := strings.Trim(lit.Value, "\"`")
				if v := errVar(p.TypesInfo, kv.Value); v != nil {
					out[name] = varID(v)
				}
				return false
			})
		}
	}
	return out
}

// errVar is the package-level error var an expression names.
func errVar(info *types.Info, e ast.Expr) *types.Var {
	var id *ast.Ident
	switch x := e.(type) {
	case *ast.SelectorExpr:
		id = x.Sel
	case *ast.Ident:
		id = x
	default:
		return nil
	}
	v, ok := info.Uses[id].(*types.Var)
	if !ok || v.Parent() != v.Pkg().Scope() {
		return nil
	}
	return v
}

// words are the lowercase identifiers of a definition: the columns it
// reads, among keywords that name none.
func words(text string) map[string]bool {
	out := map[string]bool{}
	for _, w := range sqlWord.FindAllString(text, -1) {
		out[strings.ToLower(w)] = true
	}
	return out
}

// violations are the named errors q's writes can violate: every
// constraint on a table it inserts into, those reading a column it updates,
// and the foreign keys into a table it deletes from. renamed are the ones
// the query gives an error of its own (@conflict), by constraint.
func (m *dbModel) violations(q query, renamed map[string]string) []string {
	var out []string
	add := func(g guard) {
		named := g.named
		if own, ok := renamed[g.name]; ok {
			named = m.errID(own)
		}
		if !slices.Contains(out, named) {
			out = append(out, named)
		}
	}
	for _, t := range q.inserts {
		for _, g := range m.guards[t] {
			add(g)
		}
	}
	for t, cols := range q.updates {
		for _, g := range m.guards[t] {
			if g.leaves(q.sets[t]) {
				continue
			}
			for _, c := range cols {
				if g.words[c] {
					add(g)
					break
				}
			}
		}
	}
	for _, t := range q.deletes {
		for _, g := range m.guards["-"+t] {
			add(g)
		}
	}
	return out
}

// readNotFound finds every repo's default not-found error: a
// NewErrorHandler call stored in a struct field.
func (m *dbModel) readNotFound(prog *ssa.Program) {
	for fn := range ssautil.AllFunctions(prog) {
		for _, b := range fn.Blocks {
			for _, instr := range b.Instrs {
				st, ok := instr.(*ssa.Store)
				if !ok {
					continue
				}
				fa, ok := st.Addr.(*ssa.FieldAddr)
				if !ok {
					continue
				}
				call, ok := st.Val.(*ssa.Call)
				if !ok {
					continue
				}
				ids := newErrorHandlerArgs(call)
				if ids == nil {
					continue
				}
				key := fieldKey{strct: typeID(fa.X.Type()), field: fa.Field}
				for _, id := range ids {
					if !slices.Contains(m.notFound[key], id) {
						m.notFound[key] = append(m.notFound[key], id)
					}
				}
			}
		}
	}
}

// newErrorHandlerArgs is the not-found error a NewErrorHandler call names,
// or nil when call is something else.
func newErrorHandlerArgs(call *ssa.Call) []string {
	callee := call.Common().StaticCallee()
	if callee == nil || callee.Pkg == nil || callee.Pkg.Pkg.Path() != databasePkg || callee.Name() != "NewErrorHandler" {
		return nil
	}
	ids := []string{}
	if load, ok := call.Common().Args[0].(*ssa.UnOp); ok {
		if g, ok := load.X.(*ssa.Global); ok {
			if v, ok := g.Object().(*types.Var); ok {
				ids = append(ids, varID(v))
			}
		}
	}
	return ids
}

// call models the calls the database answers: a sqlc query, whose error
// is the query itself, and a repo's ErrorHandler, which turns a query's
// error into the not-found and constraint errors it can be.
func (m *dbModel) call(f *flow, fn *ssa.Function, c *ssa.CallCommon) (errValue, bool) {
	if callee := c.StaticCallee(); callee != nil && callee.Pkg != nil && callee.Pkg.Pkg.Path() == m.sqlcPkg {
		_, ok := m.queries[callee.Name()]
		generated := callee.Signature.Recv() != nil && typeID(callee.Signature.Recv().Type()) == "type:"+m.sqlcPkg+".DB"
		switch {
		case !ok && generated:
			return nil, false // WithTx: it returns what the function it's given does
		case !ok || callee.Signature.Recv() == nil:
			return errValue{}, true
		case generated:
			return m.named(callee.Name()), true
		}
		return single(queryID(callee.Name())), true
	}
	if !isErrorHandler(c.Value.Type()) || c.IsInvoke() {
		return nil, false
	}

	// A handler the function was handed (database.One): the caller's
	// handler applies, once the caller fills it in.
	if p, ok := c.Value.(*ssa.Parameter); ok {
		for i, fp := range fn.Params {
			if fp == p {
				out := errValue{}
				for _, a := range f.eval(fn, c.Args[0]) {
					out.add(a.with(handlerID(i)))
				}
				return out, true
			}
		}
	}

	notFound := m.overrides(c)
	if len(notFound) == 0 {
		notFound = m.defaults(c.Value)
	}
	out := errValue{}
	for _, a := range f.eval(fn, c.Args[0]) {
		out.union(m.handle(a, notFound))
	}
	return out, true
}

// named is what the generated DB's method for a query returns: the errors
// its annotations name, on top of the registered constraints'.
func (m *dbModel) named(name string) errValue {
	q, a := m.queries[name], m.annotations[name]
	if a.Kind == "batchexec" {
		return single(batchFailed) // its items' errors are inside
	}
	out := single(queryID(name))
	switch {
	case a.Optional, a.Always:
	case a.NotFound != "":
		out.add(alt(nil).with(notFoundType, errNotFound, m.errID(a.NotFound)))
	case q.one:
		out.add(alt(nil).with(notFoundType, errNotFound))
	}
	for _, named := range m.violations(q, a.Conflicts) {
		out.add(alt(nil).with(violationTyp, named))
	}
	return out
}

// errID is the identity of a named error of the Backend's own.
func (m *dbModel) errID(name string) string { return "var:" + m.errsPkg + "." + name }

// handle is what an ErrorHandler makes of one error: the error as it is
// (anything it doesn't know), and, for a query's error, the not-found
// error when the query finds one row and the named error of every
// registered constraint its writes can violate.
func (m *dbModel) handle(a alt, notFound []string) errValue {
	out := errValue{}
	out.add(a)
	for _, id := range a {
		name, ok := strings.CutPrefix(id, "query:")
		if !ok {
			continue
		}
		q := m.queries[name]
		if q.one {
			for _, nf := range notFound {
				out.add(alt(nil).with(notFoundType, errNotFound, nf))
			}
		}
		for _, named := range m.violations(q, nil) {
			out.add(alt(nil).with(violationTyp, named))
		}
	}
	return out
}

func isErrorHandler(t types.Type) bool {
	n, ok := types.Unalias(t).(*types.Named)
	return ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == databasePkg && n.Obj().Name() == "ErrorHandler"
}

// overrides is the not-found error a call names instead of its handler's.
func (m *dbModel) overrides(c *ssa.CallCommon) []string {
	if len(c.Args) < 2 {
		return nil
	}
	var ids []string
	for _, e := range sliceElems(c.Args[1]) {
		if mi, ok := e.(*ssa.MakeInterface); ok {
			e = mi.X
		}
		if load, ok := e.(*ssa.UnOp); ok {
			if g, ok := load.X.(*ssa.Global); ok {
				if v, ok := g.Object().(*types.Var); ok {
					ids = append(ids, varID(v))
				}
			}
		}
	}
	return ids
}

// defaults is the not-found error of the handler a call goes through:
// the one stored in the repo's field, or the one a local handler was built
// with.
func (m *dbModel) defaults(v ssa.Value) []string {
	switch x := v.(type) {
	case *ssa.Call:
		return newErrorHandlerArgs(x)
	case *ssa.UnOp:
		if fa, ok := x.X.(*ssa.FieldAddr); ok {
			return m.notFound[fieldKey{strct: typeID(fa.X.Type()), field: fa.Field}]
		}
	case *ssa.Field:
		return m.notFound[fieldKey{strct: typeID(x.X.Type()), field: x.Field}]
	}
	return []string{errNotFound}
}

// through is an error passed through the ErrorHandler value h, which a
// callee was handed: the handler's own errors, or a mark for the caller
// when h is the caller's own parameter.
func (m *dbModel) through(fn *ssa.Function, h ssa.Value, a alt) errValue {
	if p, ok := h.(*ssa.Parameter); ok {
		for i, fp := range fn.Params {
			if fp == p {
				out := errValue{}
				out.add(a.with(handlerID(i)))
				return out
			}
		}
	}
	return m.handle(a, m.defaults(h))
}
