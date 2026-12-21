package main

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/TrieOH/ts/internal/gen"
	"github.com/TrieOH/ts/internal/gluegen"
	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/problemgen"
	"github.com/TrieOH/ts/internal/prompt"
	"github.com/TrieOH/ts/internal/runlog"
	"github.com/TrieOH/ts/internal/scaffold"
)

// op is one thing a flow does: what it will change, for the preview, and
// the steps that change it.
type op struct {
	title   string
	changes []change
	keep    []string // what to snapshot first, to put back on Ctrl+C or failure
	run     func(ctx context.Context) error
	next    []string        // the next step first, then at most two follow-ups
	later   func() []string // next, when it depends on what happened
	done    func() string   // what to say after "Done.", instead of "Next:"; next is then listed under it
	more    string          // the help topic for the rest (shown after ts status)
	notes   func() []string // printed after, like a part's lines to paste by hand
}

type change struct{ sym, path, note string }

func preview(p *place, ops []op) []string {
	lines := []string{"  " + prompt.Dim("Will write:")}
	for _, o := range ops {
		for _, c := range o.changes {
			sym := prompt.Yellow(c.sym)
			if c.sym == "+" {
				sym = prompt.Green(c.sym)
			}
			l := "  " + sym + " " + p.rel(c.path)
			if c.note != "" {
				l += "  " + prompt.Dim(c.note)
			}
			lines = append(lines, l)
		}
	}
	return append(lines, "")
}

// plan is what the answers ask for, as ops in order.
func (p *place) plan(f flowName, a *prompt.Answers) []op {
	f = resolve(f, a)
	switch f {
	case flowNewApp:
		return []op{p.newAppOp(a)}
	case flowNewBE:
		return []op{p.newBackendOp(p.newBackendDir(a), a.Str("nbName"), a.Str("nbModule"), a.Str("nbKit"), a.List("nbParts"))}
	}
	var ops []op
	if a.Str("be") == optNew {
		ops = append(ops, p.newBackendOp(p.newBackendDir(a), a.Str("nbName"), a.Str("nbModule"), a.Str("nbKit"), a.List("nbParts")))
	}
	root, info := p.target(a)
	switch f {
	case flowFeature:
		ops = append(ops, featureOp(root, a.Str("fName"), info))
	case flowRoute:
		if a.Str("rFeature") == optNew {
			ops = append(ops, featureOp(root, a.Str("rFeatName"), info))
		}
		if qop, ok := routeQueryOp(root, a); ok {
			ops = append(ops, qop)
		}
		ops = append(ops, routeOp(root, a, info))
	case flowQuery:
		q := scaffold.Query{Feature: a.Str("qFeature"), Name: a.Str("qName"), Kind: a.Str("qKind"), Table: a.Str("qTable")}
		ops = append(ops, queryOp(root, q))
		if a.Str("qRoute") == "yes" {
			ops = append(ops, routeOp(root, queryRouteAnswers(root, q, info), info))
		}
	case flowProblem:
		if a.Bool("pOn") {
			ops = append(ops, partsOp(root, []string{"problems"}))
		}
		ops = append(ops, problemOp(root, a))
	case flowMigration:
		if a.Bool("mOn") {
			ops = append(ops, partsOp(root, []string{"db"}))
		}
		n := info.Migrations + 1
		if a.Bool("mOn") {
			n = 1
		}
		name := a.Str("mName")
		migPath := filepath.Join(root, layout.MigrationsDir, fmt.Sprintf("%03d_%s.sql", n, name))
		ops = append(ops, op{
			title:   "migration " + name,
			changes: []change{{"+", migPath, "goose Up and Down"}},
			keep:    []string{root},
			run: func(ctx context.Context) error {
				return prompt.Spin(ctx, "Writing the migration", func() error {
					p, err := scaffold.Migration(root, name)
					if err != nil {
						return err
					}
					migPath = p
					return nil
				})
			},
			later: func() []string {
				return []string{"write -- +goose Up and Down in " + relOr(root, migPath), "ts gen", "just migrate " + layout.Name(root)}
			},
			more: "migrations",
		})
	case flowParts:
		ops = append(ops, partsOp(root, a.List("parts")))
	}
	return ops
}

func (p *place) newAppOp(a *prompt.Answers) op {
	dir := p.newAppDir(a)
	backend := a.Str("appBackend")
	parts := a.List("appParts")
	be := filepath.Join(dir, "api", backend)
	inner := p.backendRun(be, backend, a.Str("appModule"), "", parts)
	next := []string{
		"cd " + p.rel(dir) + " and cp api/" + backend + "/.example.env api/" + backend + "/.env (fill it in)",
		"just run " + backend,
		"ts add feature",
	}
	if slices.Contains(parts, "cloudflare") {
		next[2] = pkgInstallCmd(dir) + ", for the Worker in api/" + backend + "/cloudflare/"
	}
	return op{
		title: "new app " + a.Str("appName"),
		changes: []change{
			{"+", dir + "/", "go.work, justfile, README.md, .gitignore"},
			{"+", be + "/", backendNote(parts)},
		},
		keep: []string{dir},
		run: func(ctx context.Context) error {
			err := prompt.Spin(ctx, "Writing the app", func() error {
				kit := a.Str("appKit")
				if kit != "" {
					kit = abs(kit)
				}
				_, err := scaffold.NewApp(dir, kit, backend)
				return err
			})
			if err != nil {
				return err
			}
			runlog.Relocate(dir)
			err = inner(ctx)
			if err != nil {
				return err
			}
			return prompt.Spin(ctx, "git init", func() error { return gitInit(ctx, dir) })
		},
		next: next,
		more: "env",
	}
}

func backendNote(parts []string) string {
	n := "a server with /health and /docs"
	if len(parts) > 0 {
		n += ", + " + strings.Join(parts, ", ")
	}
	return n
}

func (p *place) newBackendOp(dir, name, module, kit string, parts []string) op {
	if name == "" {
		name = filepath.Base(dir)
	}
	keep := []string{dir}
	if p.ws != nil {
		keep = append(keep, filepath.Join(p.ws.Root, "go.work"), filepath.Join(p.ws.Root, "go.work.sum"), filepath.Join(p.ws.Root, scaffold.ComposeFile))
		dockerfiles, _ := filepath.Glob(filepath.Join(p.ws.Root, "*", "*", "Dockerfile"))
		keep = append(keep, dockerfiles...)
	}
	envFile := p.rel(filepath.Join(dir, ".env"))
	next := []string{"cp " + p.rel(filepath.Join(dir, ".example.env")) + " " + envFile + " (fill it in)", "just run " + name, "ts add feature"}
	if slices.Contains(parts, "cloudflare") {
		wsRoot := dir
		if p.ws != nil {
			wsRoot = p.ws.Root
		}
		next[2] = pkgInstallCmd(wsRoot) + ", for the Worker in " + p.rel(filepath.Join(dir, layout.CloudflareDir)) + "/"
	}
	changes := []change{{"+", dir + "/", backendNote(parts)}}
	if p.ws != nil {
		compose := "+ " + name
		if slices.Contains(parts, "db") {
			compose += " and " + name + "-db"
		}
		changes = append(changes,
			change{"~", filepath.Join(p.ws.Root, "go.work"), "use ./" + filepath.ToSlash(p.relTo(p.ws.Root, dir))},
			change{"~", filepath.Join(p.ws.Root, scaffold.ComposeFile), compose})
	}
	return op{title: "new backend " + name, changes: changes, keep: keep, run: p.backendRun(dir, name, module, kit, parts), next: next, more: "env"}
}

func (p *place) relTo(base, path string) string {
	r, err := filepath.Rel(base, path)
	if err != nil {
		return path
	}
	return r
}

// backendRun writes the Backend at dir, joins it to the app's go.work, pins
// ts as its tool, then generates and tidies it.
func (p *place) backendRun(dir, name, module, kit string, names []string) func(context.Context) error {
	return func(ctx context.Context) error {
		var parts scaffold.Parts
		for _, n := range names {
			err := parts.Set(n)
			if err != nil {
				return err
			}
		}
		var w *scaffold.Workspace
		err := prompt.Spin(ctx, "Writing the backend", func() error {
			var err error
			w, err = scaffold.FindWorkspace(dir)
			if err != nil && !errors.Is(err, scaffold.ErrNoWorkspace) {
				return err
			}
			_, err = scaffold.NewBackend(w, dir, scaffold.BackendOptions{
				Name:   name,
				Module: module,
				Kit:    kit,
				Parts:  parts,
			})
			return err
		})
		if err != nil {
			return err
		}
		err = prompt.Spin(ctx, "Joining go.work and compose.yml", func() error {
			_, err := joinWorkspace(ctx, w, dir)
			if err != nil {
				return err
			}
			_, err = scaffold.AddToCompose(w.Root, dir, name, parts.DB)
			return err
		})
		if err != nil {
			return err
		}
		err = pinTool(ctx, dir)
		if err != nil {
			return err
		}
		return generate(ctx, dir)
	}
}

// pinTool makes ts a tool of the Backend (go tool ts) when its go.mod
// doesn't pin it yet: a development build of ts pins the latest release.
func pinTool(ctx context.Context, dir string) error {
	pinned, err := scaffold.PinsTool(dir)
	if err != nil || pinned {
		return err
	}
	return prompt.Spin(ctx, "go get -tool ts", func() error {
		return run(ctx, dir, "go", "get", "-tool", scaffold.TSTool+"@latest")
	})
}

// generate is gen, tidy, and gen checked, each behind a spinner.
func generate(ctx context.Context, root string) error {
	err := prompt.Spin(ctx, "ts gen", func() error { return gen.Prepare(ctx, root) })
	if err != nil {
		return err
	}
	err = prompt.Spin(ctx, "go mod tidy", func() error { return run(ctx, root, "go", "mod", "tidy") })
	if err != nil {
		return err
	}
	return prompt.Spin(ctx, "problemgen check", func() error { return gen.Backend(ctx, root) })
}

func featureOp(root, name string, info *scaffold.Info) op {
	dir := filepath.Join(root, layout.FeaturesDir, name)
	modelType := scaffold.ModelType(name)
	specPath := filepath.Join(dir, layout.FeatureSpec)
	modelsPath := filepath.Join(root, "models", name+".go")
	migPath := filepath.Join(root, layout.MigrationsDir, fmt.Sprintf("%03d_create_%s.sql", info.Migrations+1, name))
	repoPath := filepath.Join(dir, "repo.go")
	portsPath := filepath.Join(root, "ports", name+".go")
	queriesPath := filepath.Join(root, layout.QueriesDir, name+".sql")

	changes := []change{
		{"+", specPath, "schema " + modelType},
		{"+", filepath.Join(dir, "operations.go"), ""},
		{"+", modelsPath, ""},
	}
	if info.Parts.DB {
		changes = append(changes,
			change{"+", filepath.Join(dir, "operations_test.go"), "testing against a fake port"},
			change{"+", migPath, ""},
			change{"+", repoPath, ""},
			change{"+", portsPath, ""},
			change{"+", queriesPath, ""})
		if info.Parts.Problems {
			changes = append(changes, change{"~", filepath.Join(root, layout.ProblemsFile), "x-shared-errors: Err" + modelType + "NotFound → not-found"})
		}
	}
	actualMigPath := migPath
	return op{
		title:   "feature " + name,
		changes: changes,
		keep:    []string{root},
		run: func(ctx context.Context) error {
			err := prompt.Spin(ctx, "Writing the feature", func() error {
				written, err := scaffold.AddFeature(root, name)
				if err != nil {
					return err
				}
				for _, relPath := range written {
					if filepath.Dir(relPath) == layout.MigrationsDir {
						actualMigPath = filepath.Join(root, relPath)
						break
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
			return generate(ctx, root)
		},
		later: func() []string {
			if info.Parts.DB {
				return []string{
					"write the table in " + relOr(root, actualMigPath),
					"a query in " + relOr(root, queriesPath) + ", ts gen",
					"ts add route " + name,
				}
			}
			return []string{
				fmt.Sprintf("add %s's fields in %s", modelType, relOr(root, modelsPath)),
				"ts add route " + name,
			}
		},
		more: "workflow",
	}
}

func routeQueryOp(root string, a *prompt.Answers) (op, bool) {
	if a.Str("rQuery") != "yes" && a.Str("rQueryAlt") == "" {
		return op{}, false
	}
	kind := scaffold.QueryOne
	switch {
	case a.Str("rShape") == shapeList:
		kind = scaffold.QueryMany
	case a.Str("rMethod") == "DELETE" || a.Str("rResp") == "":
		kind = scaffold.QueryExec
	}
	feat := featureOf(a)
	switch {
	case a.Str("rQueryAlt") != "":
		return queryOp(root, scaffold.Query{Feature: feat, Name: a.Str("rQueryAlt"), Kind: kind}), true
	case scaffold.HasQuery(root, feat, exported(a.Str("rOp"))):
		return wireQueryOp(root, scaffold.Query{Feature: feat, Name: exported(a.Str("rOp")), Kind: kind}), true
	default:
		return queryOp(root, scaffold.Query{Feature: feat, Name: exported(a.Str("rOp")), Kind: kind}), true
	}
}

// wireQueryOp adds the port and waiting repo methods for a query already
// declared in db/queries/<feature>.sql.
func wireQueryOp(root string, q scaffold.Query) op {
	return op{
		title: "wire query " + q.Name,
		changes: []change{
			{"~", filepath.Join(root, "ports", q.Feature+".go"), "+ " + q.Name},
			{"~", filepath.Join(root, layout.FeaturesDir, q.Feature, "repo.go"), "+ " + q.Name + ", waiting for ts gen --fix"},
		},
		keep: []string{root},
		run: func(ctx context.Context) error {
			err := prompt.Spin(ctx, "Wiring "+q.Name, func() error {
				_, err := scaffold.WireExistingQuery(root, q)
				return err
			})
			if err != nil {
				return err
			}
			return generate(ctx, root)
		},
		next: []string{"ts gen --fix (it wires the repo and the operation to " + q.Name + ")"},
		more: "queries",
	}
}

// queryOp writes a query's skeleton, its port method and the repo method
// waiting for it.
func queryOp(root string, q scaffold.Query) op {
	queries := filepath.Join(root, layout.QueriesDir, q.Feature+".sql")
	return op{
		title: "query " + q.Name,
		changes: []change{
			{"~", queries, "+ -- name: " + q.Name},
			{"~", filepath.Join(root, "ports", q.Feature+".go"), "+ " + q.Name},
			{"~", filepath.Join(root, layout.FeaturesDir, q.Feature, "repo.go"), "+ " + q.Name + ", waiting for the query"},
		},
		keep: []string{root},
		run: func(ctx context.Context) error {
			table := scaffold.ResolveQueryTable(root, q)
			if !scaffold.HasTable(root, table) {
				return fmt.Errorf("db/migrations creates no %s table, which the query's skeleton reads: write it first (ts help workflow)", table)
			}
			err := prompt.Spin(ctx, "Writing the query", func() error {
				_, err := scaffold.AddQuery(root, q)
				return err
			})
			if err != nil {
				return err
			}
			return generate(ctx, root)
		},
		next: []string{"write the SQL of " + q.Name + " in " + relOr(root, queries), "ts gen --fix (it wires the repo and the operation to it)"},
		more: "queries",
	}
}

// queryRouteAnswers are the answers of the route a query's name suggests.
func queryRouteAnswers(root string, q scaffold.Query, info *scaffold.Info) *prompt.Answers {
	table := scaffold.ResolveQueryTable(root, q)
	method, path, shape := queryRoute(table, q.Name)
	model := scaffold.ModelType(table)
	v := map[string]any{"rFeature": q.Feature, "rMethod": method, "rPath": path, "rOp": strings.ToLower(q.Name[:1]) + q.Name[1:], "rShape": shape}
	switch method {
	case "POST", "PATCH":
		v["rBody"], v["rResp"] = model, model
	case "GET":
		v["rResp"] = model
	}
	for _, n := range scaffold.PathParams(path) {
		v["rParam_"+n] = "uuid.UUID"
		if slices.Contains(info.Schemas, "UUID") {
			v["rParam_"+n] = "schema:UUID"
		}
	}
	return prompt.NewAnswers(v)
}

// route is the scaffold.Route the answers describe, and the schemas to
// declare first.
func route(a *prompt.Answers) (scaffold.Route, []string) {
	path, _ := splitPath(a.Str("rPath"))
	r := scaffold.Route{
		Feature:     featureOf(a),
		Method:      a.Str("rMethod"),
		Path:        path,
		Op:          a.Str("rOp"),
		Description: a.Str("rDesc"),
		Scope:       a.Str("rScope"),
		Cache:       a.Bool("rCache"),
		List:        a.Str("rShape") == shapeList,
		Optional:    a.Str("rShape") == shapeOptional,
		Tag:         a.Str("rTag"),
	}
	r.Status, _ = strconv.Atoi(a.Str("rStatus"))
	switch auth := a.Str("rAuth"); auth {
	case "", optDefault:
	case optPublic:
		r.Public = true
	default:
		r.Security = strings.Split(auth, ",")
	}
	var fresh []string
	r.Body = a.Str("rBody")
	if r.Body == optNew {
		r.Body = a.Str("rBodyNew")
		fresh = append(fresh, r.Body)
	}
	r.Response = a.Str("rResp")
	if r.Response == optNew {
		r.Response = a.Str("rRespNew")
		fresh = append(fresh, r.Response)
	}
	for _, n := range scaffold.PathParams(path) {
		t, imp := paramType(a, "rParam_"+n)
		r.Params = append(r.Params, scaffold.Param{Name: n, In: "path", Type: t, Import: imp})
	}
	for i := 0; ; i++ {
		id := "rQ" + strconv.Itoa(i)
		name := a.Str(id)
		if name == "" {
			break
		}
		t, imp := paramType(a, id+"t")
		r.Params = append(r.Params, scaffold.Param{Name: name, In: "query", Type: t, Import: imp, Required: a.Bool(id + "r")})
	}
	return r, fresh
}

func describeParams(r scaffold.Route) string {
	ps := make([]string, 0, len(r.Params))
	for _, p := range r.Params {
		t := strings.TrimPrefix(strings.TrimPrefix(p.Type, "schema:"), "param:")
		if t == "" {
			t = "string"
		}
		s := p.Name + ": " + t
		if p.In == "query" {
			s = "?" + s
			if !p.Required {
				s += ", optional"
			}
		}
		ps = append(ps, s)
	}
	if len(ps) == 0 {
		return ""
	}
	return " (" + strings.Join(ps, "; ") + ")"
}

// undeclaredSchemas returns any body or response schema names on r that aren't
// declared in the feature's spec.yml or root api-spec.yml, so routeOp can
// auto-stub them before adding the route.
func undeclaredSchemas(root string, r scaffold.Route, info *scaffold.Info, newFeature bool) []string {
	known := map[string]bool{}
	for _, sc := range info.Schemas {
		known[sc] = true
	}
	if root != "" && r.Feature != "" {
		names, err := scaffold.Schemas(root, r.Feature)
		if err == nil {
			for _, sc := range names.Local {
				known[sc] = true
			}
			for _, sc := range names.Shared {
				known[sc] = true
			}
		}
	}
	if newFeature && r.Feature != "" {
		known[scaffold.ModelType(r.Feature)] = true
	}
	var out []string
	for _, name := range []string{r.Body, r.Response} {
		if name != "" && !known[name] && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

func resolveFreshSchemas(root string, r scaffold.Route, info *scaffold.Info, newFeature bool, fresh []string) (all, autoStubbed []string) {
	all = fresh
	for _, s := range undeclaredSchemas(root, r, info, newFeature) {
		if !slices.Contains(all, s) {
			all = append(all, s)
			autoStubbed = append(autoStubbed, s)
		}
	}
	return all, autoStubbed
}

func stubbedSchemaNotes(root, spec, feature string, schemas []string) []string {
	notes := make([]string, 0, len(schemas))
	modelsPath := filepath.Join(root, "models", feature+".go")
	for _, s := range schemas {
		notes = append(notes, fmt.Sprintf("stubbed schema %s in %s and %s — add its fields", s, relOr(root, spec), relOr(root, modelsPath)))
	}
	return notes
}

func emptyModelTypes(modelsPath string, names []string) []string {
	if len(names) == 0 {
		return nil
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, modelsPath, nil, 0)
	if err != nil {
		return nil
	}
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	var empty []string
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.TYPE {
			continue
		}
		for _, spec := range gd.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok || !want[ts.Name.Name] {
				continue
			}
			st, ok := ts.Type.(*ast.StructType)
			if ok && (st.Fields == nil || len(st.Fields.List) == 0) {
				empty = append(empty, ts.Name.Name)
			}
		}
	}
	return empty
}

func emptyModelNotes(root, feature string, r scaffold.Route, autoStubbed []string) []string {
	var check []string
	for _, name := range []string{r.Body, r.Response} {
		if name != "" && !slices.Contains(autoStubbed, name) && !slices.Contains(check, name) {
			check = append(check, name)
		}
	}
	modelsPath := filepath.Join(root, "models", feature+".go")
	empty := emptyModelTypes(modelsPath, check)
	notes := make([]string, 0, len(empty))
	for _, name := range empty {
		notes = append(notes, fmt.Sprintf("model %s in %s is still empty — add its fields", name, relOr(root, modelsPath)))
	}
	return notes
}

func routeOp(root string, a *prompt.Answers, info *scaffold.Info) op {
	r, fresh := route(a)
	fresh, autoStubbed := resolveFreshSchemas(root, r, info, a.Str("rFeature") == optNew, fresh)
	spec := filepath.Join(root, layout.FeaturesDir, r.Feature, layout.FeatureSpec)
	ops := filepath.Join(root, layout.FeaturesDir, r.Feature, "operations.go")
	changes := []change{{"~", spec, "+ " + r.Method + " " + r.Path + " → " + r.Op + describeParams(r)}}
	for _, s := range fresh {
		changes = append(changes, change{"~", spec, "+ schema " + s}, change{"~", filepath.Join(root, "models", r.Feature+".go"), "+ type " + s})
	}
	changes = append(changes, change{"~", ops, "+ " + exported(r.Op) + ", a stub answering 501 until written"})
	first := !slices.ContainsFunc(info.Routes, func(x scaffold.RouteInfo) bool { return x.Feature == r.Feature })
	if first {
		changes = append(changes, change{"~", filepath.Join(root, layout.AppDir, "build.go"), "passes " + r.Feature + " to newServer"})
	}
	notes := stubbedSchemaNotes(root, spec, r.Feature, autoStubbed)
	stubbed := true
	o := op{
		title:   "route " + r.Op,
		changes: changes,
		keep:    []string{root},
		run: func(ctx context.Context) error {
			err := prompt.Spin(ctx, "Writing the route", func() error {
				for _, s := range fresh {
					desc := "What " + r.Op + " answers."
					if s == r.Body {
						desc = "The body of " + r.Op + "."
					}
					_, err := scaffold.AddSchema(root, r.Feature, s, desc)
					if err != nil {
						return err
					}
				}
				_, err := scaffold.AddRoute(root, r)
				return err
			})
			if err != nil {
				return err
			}
			for _, imp := range imports(r) {
				err = prompt.Spin(ctx, "go get "+imp, func() error { return run(ctx, root, "go", "get", imp) })
				if err != nil {
					return err
				}
			}
			err = prompt.Spin(ctx, "Stubbing "+exported(r.Op), func() error {
				err := gen.Prepare(ctx, root)
				if err != nil {
					return err
				}
				stubs, err := gluegen.Stub(root)
				if err != nil {
					return err
				}
				stubbed = len(stubs) > 0
				// Re-run only gluegen + strictmount for the stub's handler and
				// a new feature's newServer parameter (no need to re-run sqlc).
				err = gen.Handlers(root)
				if err != nil {
					return err
				}
				return wire(root)
			})
			if err != nil {
				return err
			}
			// The first route brings in oapi-codegen's runtime, as indirect.
			err = prompt.Spin(ctx, "go mod tidy", func() error { return run(ctx, root, "go", "mod", "tidy") })
			if err != nil {
				return err
			}
			// x-problems is written by hand: when Operations already had the
			// method, the check disagrees until it's fixed, which the route
			// itself doesn't need undone.
			checkErr := prompt.Spin(ctx, "problemgen check", func() error { return problemgen.Check(filepath.Join(root, layout.SpecFile)) })
			if errors.Is(checkErr, prompt.ErrCancelled) {
				return checkErr
			}
			notes = append(notes, checkNotes(checkErr, r.Op, relOr(root, spec))...)
			return nil
		},
		notes: func() []string {
			return append(slices.Clone(notes), emptyModelNotes(root, r.Feature, r, autoStubbed)...)
		},
	}
	o.more = "operations"
	o.done = func() string {
		if stubbed {
			return r.Method + " " + r.Path + " answers 501 Not Implemented until you write it:"
		}
		return ""
	}
	o.later = func() []string {
		if stubbed {
			return []string{relOr(root, ops) + "  " + exported(r.Op)}
		}
		return []string{"list what " + exported(r.Op) + " answers in its x-problems"}
	}
	return o
}

// checkNotes are the lines of a problemgen check error about operation op,
// as notes on its spec.
func checkNotes(err error, op, spec string) []string {
	if err == nil {
		return nil
	}
	var out []string
	for l := range strings.SplitSeq(err.Error(), "\n") {
		if strings.Contains(l, "("+op+")") {
			out = append(out, "x-problems in "+spec+": "+strings.TrimSpace(l))
		}
	}
	return out
}

// imports are the packages of the route's other Go types (x-go-type-import).
func imports(r scaffold.Route) []string {
	var out []string
	for _, p := range r.Params {
		if p.Import != "" && !slices.Contains(out, p.Import) {
			out = append(out, p.Import)
		}
	}
	return out
}

func exported(op string) string {
	if op == "" {
		return op
	}
	return strings.ToUpper(op[:1]) + op[1:]
}

func relOr(root, path string) string {
	cwd, _ := os.Getwd()
	r, err := filepath.Rel(cwd, path)
	if err == nil && !strings.HasPrefix(r, "..") {
		return r
	}
	return rel(root, path)
}

func problemOp(root string, a *prompt.Answers) op {
	p := scaffold.Problem{
		Slug:   a.Str("pSlug"),
		Title:  a.Str("pTitle"),
		Detail: a.Str("pDetail"),
		Error:  a.Str("pError"),
	}
	if c := a.Str("pConstraint"); c != "" {
		for part := range strings.SplitSeq(c, ",") {
			if name := strings.TrimSpace(part); name != "" {
				p.Constraints = append(p.Constraints, name)
			}
		}
	}
	file := filepath.Join(root, layout.ProblemsFile)
	note := ""
	switch a.Str("pWhere") {
	case "shared":
		p.Shared, p.Slug = true, a.Str("pShared")
		note = "x-shared-errors: " + p.Error + " → " + p.Slug
	case "feature":
		p.Feature = a.Str("pFeature")
		file = filepath.Join(root, layout.FeaturesDir, p.Feature, layout.FeatureSpec)
	}
	if !p.Shared {
		p.Status, _ = strconv.Atoi(a.Str("pStatus"))
		note = fmt.Sprintf("+ %s (%d %s), %s", p.Slug, p.Status, p.Title, p.Error)
	}
	return op{
		title:   "problem " + p.Slug,
		changes: []change{{"~", file, note}},
		keep:    []string{root},
		run: func(ctx context.Context) error {
			return prompt.Spin(ctx, "Writing the problem", func() error {
				_, err := scaffold.AddProblem(root, p)
				return err
			})
		},
		next: []string{"return " + p.Error + " from the operation", "ts gen --fix lists " + p.Slug + " in its x-problems"},
		more: "problems",
	}
}

func partsOp(root string, parts []string) op {
	changes := make([]change, 0, len(parts)+1)
	files := map[string]string{"problems": layout.ProblemsFile, "db": layout.DBDir + "/", "auth": "api-spec.yml securitySchemes", "jobs": "internal/jobs/", "email": "internal/config email settings", "cloudflare": layout.CloudflareDir + "/"}
	for _, n := range parts {
		changes = append(changes, change{"+", filepath.Join(root, files[n]), partHints[n]})
	}
	changes = append(changes, change{"~", filepath.Join(root, "cmd", "…", "main.go"), "internal/config, Build, api-spec.yml, .example.env"})
	keep := []string{root}
	if app, ok := scaffold.FindApp(root); ok && slices.Contains(parts, "db") {
		changes = append(changes, change{"~", filepath.Join(app, scaffold.ComposeFile), "+ " + layout.Name(root) + "-db"})
		keep = append(keep, filepath.Join(app, scaffold.ComposeFile))
	}
	var notes []string
	o := op{title: "parts " + strings.Join(parts, ", "), changes: changes, keep: keep, notes: func() []string { return notes }}
	o.run = func(ctx context.Context) error {
		for _, n := range parts {
			err := prompt.Spin(ctx, "Turning on "+n, func() error {
				res, err := scaffold.AddPart(root, n)
				if res != nil {
					for _, h := range res.ByHand {
						notes = append(notes, n+": "+h)
					}
				}
				return err
			})
			if err != nil {
				return err
			}
		}
		return generate(ctx, root)
	}
	o.more = "parts"
	o.later = func() []string {
		var next []string
		if slices.Contains(parts, "db") {
			next = append(next,
				fmt.Sprintf("copy the new Postgres variables from %s into %s", relOr(root, filepath.Join(root, ".example.env")), relOr(root, filepath.Join(root, ".env"))),
				"ts add feature (or ts add migration)",
			)
		}
		if slices.Contains(parts, "cloudflare") {
			next = append(next, pkgInstallCmd(root)+", for the Worker in "+relOr(root, filepath.Join(root, layout.CloudflareDir))+"/")
		}
		if len(next) == 0 {
			next = []string{"ts add feature"}
		}
		return next
	}
	return o
}

// pkgInstallCmd picks the JS package manager's install command for the repo
// containing dir (walking up for bun/pnpm/yarn/npm lockfiles), defaulting to
// pnpm install when none is present.
func pkgInstallCmd(dir string) string {
	cur := abs(dir)
	for {
		for _, f := range []string{"bun.lock", "bun.lockb", "bunfig.toml"} {
			if fileExists(filepath.Join(cur, f)) {
				return "bun install"
			}
		}
		if fileExists(filepath.Join(cur, "pnpm-lock.yaml")) {
			return "pnpm install"
		}
		if fileExists(filepath.Join(cur, "yarn.lock")) {
			return "yarn install"
		}
		if fileExists(filepath.Join(cur, "package-lock.json")) {
			return "npm install"
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return "pnpm install"
}

func fileExists(p string) bool {
	_, err := os.Stat(p) //nolint:gosec // checking for lockfiles in parent workspace directories
	return err == nil
}

// nextLines is what's printed after an op: one highlighted next step, at
// most two dim follow-ups, and where to find the rest (ts status, a help
// topic). An op that says something of its own (done) lists next under it.
func nextLines(o op, next []string) []string {
	var out []string
	head := ""
	if o.done != nil {
		head = o.done()
	}
	switch {
	case head != "":
		out = append(out, prompt.Green("Done.")+" "+head)
		for _, n := range next {
			out = append(out, "  "+prompt.Orange(n))
		}
	case len(next) > 0:
		out = append(out, prompt.Green("Done.")+" Next: "+prompt.Orange(next[0]))
		if then := next[1:min(3, len(next))]; len(then) > 0 {
			out = append(out, "  "+prompt.Dim("then:  "+strings.Join(then, ", ")))
		}
	default:
		out = append(out, prompt.Green("Done."))
	}
	more := "ts status"
	if o.more != "" {
		more += " · ts help " + o.more
	}
	return append(out, "  "+prompt.Dim("more:  "+more))
}

// logPlan records the confirmed plan in the run log.
func logPlan(ops []op) {
	runlog.Section("plan (confirmed)")
	for _, o := range ops {
		for _, c := range o.changes {
			runlog.Printf("%s %s  %s", c.sym, c.path, c.note)
		}
	}
}

// execute runs the ops behind spinners. On Ctrl+C or a failure it puts
// back everything they touched.
func execute(ops []op) error {
	if len(ops) == 0 {
		return nil
	}
	ctx, stop := interruptible()
	defer stop()
	var keep []string
	for _, o := range ops {
		keep = append(keep, o.keep...)
	}
	snap, err := takeSnapshot(keep)
	if err != nil {
		return err
	}
	defer snap.discard()
	logPlan(ops)
	fmt.Fprintln(os.Stderr)
	for i := range ops {
		if len(ops) > 1 {
			fmt.Fprintln(os.Stderr, prompt.Dim("— "+ops[i].title))
		}
		err := ops[i].run(ctx)
		if err != nil {
			restoreErr := snap.restore()
			if errors.Is(err, prompt.ErrCancelled) {
				fmt.Fprintln(os.Stderr, prompt.Red("✖ Cancelled.")+" Put everything back; nothing was written.")
				return errors.Join(prompt.ErrCancelled, restoreErr)
			}
			fmt.Fprintln(os.Stderr, prompt.Dim("Put everything back as it was."))
			return errors.Join(err, restoreErr)
		}
	}
	var notes []string
	for _, o := range ops {
		if o.notes != nil {
			notes = append(notes, o.notes()...)
		}
	}
	if len(notes) > 0 {
		fmt.Fprintln(os.Stderr, prompt.Yellow("By hand:"))
		for _, n := range notes {
			fmt.Fprintln(os.Stderr, "  "+strings.ReplaceAll(n, "\n", "\n    "))
		}
	}
	last := ops[len(ops)-1]
	next := last.next
	if last.later != nil {
		next = last.later()
	}
	if len(ops) > 1 && len(ops[0].next) > 0 && strings.HasPrefix(ops[0].next[0], "cd ") && (len(next) == 0 || !strings.HasPrefix(next[0], "cd ")) {
		cd, _, _ := strings.Cut(ops[0].next[0], " and ")
		next = append([]string{cd}, next...)
	}
	fmt.Fprintln(os.Stderr)
	for _, l := range nextLines(last, next) {
		fmt.Fprintln(os.Stderr, l)
	}
	return nil
}
