package main

import (
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/prompt"
	"github.com/TrieOH/ts/internal/scaffold"
)

// The values of options that lead to more questions.
const (
	optNew     = "_new"
	optOther   = "_other"
	optDefault = "_default"
	optPublic  = "_public"
)

// place is where ts runs: the Backend around the current folder, the
// Backends below it, and the workspace around it.
type place struct {
	cwd   string
	root  string              // the Backend around cwd, or ""
	below []string            // the Backends at or below cwd
	ws    *scaffold.Workspace // the go.work around cwd that uses the kit, or nil
	app   string              // the app around cwd (go.work and justfile), or ""
	infos map[string]*scaffold.Info
}

func here() (*place, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	p := &place{cwd: cwd, infos: map[string]*scaffold.Info{}}
	root, err := layout.FindRoot(cwd)
	if err == nil {
		p.root = root
	}
	p.ws, _ = scaffold.FindWorkspace(cwd)
	app, ok := scaffold.FindApp(cwd)
	if ok {
		p.app = app
	}
	p.below, _ = layout.FindBackends(cwd)
	if len(p.below) == 0 && p.app != "" && p.root == "" {
		// In an app folder that holds no backend (docs/, say): the app's.
		p.below, _ = layout.FindBackends(p.app)
	}
	return p, nil
}

func (p *place) info(root string) *scaffold.Info {
	i, ok := p.infos[root]
	if ok {
		return i
	}
	i, err := scaffold.Inspect(root)
	if err != nil {
		i = scaffold.Planned(nil)
	}
	p.infos[root] = i
	return i
}

func (p *place) rel(path string) string {
	r, err := filepath.Rel(p.cwd, path)
	if err != nil || strings.HasPrefix(r, "..") {
		return path
	}
	return r
}

func isBareBackendName(arg string) bool {
	return arg != "" && arg != "." && arg != ".." && !strings.ContainsAny(arg, `/\`)
}

func sanitizeBackendName(s string) string {
	n := regexp.MustCompile(`[^a-z0-9]`).ReplaceAllString(strings.ToLower(s), "")
	return strings.TrimLeft(n, "0123456789")
}

// newBackendDir is where a new Backend goes: api/<name> for a bare name (or
// <cwd>/<name> when already inside api/), or the exact path given when the
// argument contains a path separator or is "." / "..".
func (p *place) newBackendDir(a *prompt.Answers) string {
	arg := a.Str("nbArg")
	if arg != "" && !isBareBackendName(arg) {
		if filepath.IsAbs(arg) {
			return filepath.Clean(arg)
		}
		return filepath.Clean(filepath.Join(p.cwd, arg))
	}
	name := arg
	if name == "" {
		name = a.Str("nbName")
	}
	if filepath.Base(p.cwd) == "api" {
		return filepath.Join(p.cwd, name)
	}
	root := p.cwd
	if p.app != "" {
		root = p.app
	}
	return filepath.Join(root, "api", name)
}

// newAppDir is where the new app goes: the argument to ts new app, or the
// project's name in the current folder.
func (p *place) newAppDir(a *prompt.Answers) string {
	d := a.Str("appDir")
	if d != "" && filepath.Base(d) == a.Str("appName") {
		return d
	}
	return filepath.Join(p.cwd, a.Str("appName"))
}

// target is the Backend the answers act on, and its Info: the one around
// the current folder, the one picked, or one about to be made.
func (p *place) target(a *prompt.Answers) (string, *scaffold.Info) {
	switch be := a.Str("be"); be {
	case optNew:
		return p.newBackendDir(a), scaffold.Planned(a.List("nbParts"))
	case "":
		if p.root == "" {
			return "", scaffold.Planned(nil)
		}
		return p.root, p.info(p.root)
	default:
		return be, p.info(be)
	}
}

var partHints = map[string]string{
	"problems":   "errors as problem details",
	"db":         "Postgres: goose, sqlc",
	"auth":       "IdentityX tokens and API keys",
	"jobs":       "background jobs on a queue",
	"email":      "sending email",
	"cloudflare": "the Worker in front of the container",
}

func partsStep(id, label string, on *scaffold.Parts) prompt.Step {
	st := prompt.Step{ID: id, Label: label, Kind: prompt.Multi, Options: func(*prompt.Answers) []prompt.Option {
		opts := make([]prompt.Option, 0, len(scaffold.PartNames))
		for _, n := range scaffold.PartNames {
			o := prompt.Option{Value: n, Label: n, Hint: partHints[n]}
			if on != nil && on.On(n) {
				o.Disabled, o.Hint = true, "on"
			}
			opts = append(opts, o)
		}
		return opts
	}}
	if on != nil {
		st.Min = 1
	}
	return st
}

func def(v any) func(*prompt.Answers) any { return func(*prompt.Answers) any { return v } }

func hint(s string) func(*prompt.Answers) string { return func(*prompt.Answers) string { return s } }

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// The flows, by name.
type flowName = string

const (
	flowMenu      flowName = "menu"
	flowNew       flowName = "new"
	flowAdd       flowName = "add"
	flowNewApp    flowName = "new-app"
	flowNewBE     flowName = "new-backend"
	flowFeature   flowName = "add-feature"
	flowRoute     flowName = "add-route"
	flowProblem   flowName = "add-problem"
	flowMigration flowName = "add-migration"
	flowQuery     flowName = "add-query"
	flowParts     flowName = "add-parts"
	flowGen       flowName = "gen"
	flowHelp      flowName = "help"
)

// resolve follows the menu and the kind questions to the flow picked.
func resolve(f flowName, a *prompt.Answers) flowName {
	id := map[flowName]string{flowMenu: "menu", flowNew: "newKind", flowAdd: "addKind"}[f]
	v := a.Str(id)
	if id != "" && v != "" {
		return v
	}
	return f
}

func choice(id, label, required string, opts ...prompt.Option) prompt.Step {
	return prompt.Step{ID: id, Label: label, Kind: prompt.Select, Required: required, Options: func(*prompt.Answers) []prompt.Option { return opts }}
}

// menuStep asks which flow f is, when it's only a kind of one; nil for a
// flow picked already.
func (p *place) menuStep(f flowName) []prompt.Step {
	switch f {
	case flowMenu:
		return []prompt.Step{choice("menu", "What do you want to do?", "a command", p.menuOptions()...)}
	case flowNew:
		var opts []prompt.Option
		for _, o := range []prompt.Option{
			{Value: flowNewApp, Label: "An app", Hint: "a repo with its first backend"},
			{Value: flowNewBE, Label: "A backend", Hint: "in this app"},
		} {
			if p.allowed(o.Value.(string)) == nil {
				opts = append(opts, o)
			}
		}
		return []prompt.Step{choice("newKind", "Create what?", "what to create: ts new app or ts new backend", opts...)}
	case flowAdd:
		return []prompt.Step{choice("addKind", "Add what?", "what to add: feature, route, problem, migration or a part",
			prompt.Option{Value: flowFeature, Label: "A feature"},
			prompt.Option{Value: flowRoute, Label: "A route"},
			prompt.Option{Value: flowProblem, Label: "A problem"},
			prompt.Option{Value: flowMigration, Label: "A migration"},
			prompt.Option{Value: flowQuery, Label: "A query"},
			prompt.Option{Value: flowParts, Label: "Parts"})}
	}
	return nil
}

// addSteps is an add flow's questions about the Backend at root.
func (p *place) addSteps(f flowName, a *prompt.Answers) []prompt.Step {
	root, info := p.target(a)
	switch f {
	case flowFeature:
		return []prompt.Step{featureNameStep("fName", info)}
	case flowRoute:
		return p.routeSteps(a, root, info)
	case flowProblem:
		return problemSteps(a, info)
	case flowMigration:
		return migrationSteps(info)
	case flowQuery:
		return querySteps(a, root, info)
	case flowParts:
		if slices.ContainsFunc(scaffold.PartNames, func(n string) bool { return !info.Parts.On(n) }) {
			return []prompt.Step{partsStep("parts", "Parts to turn on", &info.Parts)}
		}
		return []prompt.Step{{ID: "allOn", Kind: prompt.Info, Label: "Every part is on already.", Final: true}}
	}
	return nil
}

// steps is every flow's questions, ending with the preview to confirm.
func (p *place) steps(f flowName, a *prompt.Answers) []prompt.Step {
	s := p.menuStep(f)
	if len(s) > 0 && !has(a, s[0].ID) {
		return s
	}
	f = resolve(f, a)
	switch f {
	case flowHelp, flowGen:
		return s
	case flowNewApp:
		s = append(s, p.appSteps()...)
	case flowNewBE:
		s = append(s, p.backendSteps()...)
	default:
		if p.root == "" {
			s = append(s, p.pickBackend())
			if !has(a, "be") {
				return s
			}
			if a.Str("be") == optNew {
				s = append(s, p.backendSteps()...)
			}
		}
		s = append(s, p.addSteps(f, a)...)
	}
	n := len(s)
	if n > 0 && s[n-1].Final {
		return s
	}
	label := "Write these changes?"
	if strings.HasPrefix(f, "new") || a.Str("be") == optNew {
		label = "Create it?"
	}
	return append(s, prompt.Step{ID: "go", Kind: prompt.Confirm, Label: label, Preview: func(a *prompt.Answers) []string {
		return preview(p, p.plan(f, a))
	}})
}

func has(a *prompt.Answers, id string) bool {
	_, ok := a.Get(id)
	return ok
}

// pickBackend asks which of the app's backends an add flow acts on, or to
// make a new one.
func (p *place) pickBackend() prompt.Step {
	return prompt.Step{ID: "be", Label: "Which backend?", Kind: prompt.Select, MissingErr: "which backend? run this inside a backend folder (one with " + layout.SpecFile + ")", Options: func(*prompt.Answers) []prompt.Option {
		var opts []prompt.Option
		for _, b := range p.below {
			opts = append(opts, prompt.Option{Value: b, Label: layout.Name(b), Hint: p.rel(b)})
		}
		h := ""
		if len(p.below) == 0 {
			h = "none here"
		}
		return append(opts, prompt.Option{Value: optNew, Label: "Create a new backend", Hint: h})
	}}
}

func (p *place) appSteps() []prompt.Step {
	return []prompt.Step{
		{ID: "appName", Label: "Project name", Kind: prompt.Text, Validate: func(v string, a *prompt.Answers) string {
			if !regexp.MustCompile(`^[a-z][a-z0-9_-]*$`).MatchString(v) {
				return "start with a lowercase letter, then lowercase letters, digits, - or _"
			}
			dir := p.newAppDir(prompt.NewAnswers(map[string]any{"appName": v, "appDir": a.Str("appDir")}))
			if exists(dir) {
				return p.rel(dir) + " already exists"
			}
			return ""
		}},
		{ID: "appBackend", Label: "First backend", Kind: prompt.Text, Default: func(a *prompt.Answers) any {
			n := sanitizeBackendName(a.Str("appName"))
			if n == "" || scaffold.CheckBackendName(n) != nil {
				n = "api"
			}
			return n
		}, Validate: backendNameErr, Hint: hint("it goes in api/<name>")},
		{ID: "appModule", Label: "Go module", Kind: prompt.Text, Default: func(a *prompt.Answers) any { return a.Str("appBackend") }, Validate: moduleErr, Hint: hint("the backend's module")},
		partsStep("appParts", "Parts", nil),
	}
}

func (p *place) backendSteps() []prompt.Step {
	return []prompt.Step{
		{ID: "nbName", Label: "Backend name", Kind: prompt.Text, Default: func(a *prompt.Answers) any {
			arg := a.Str("nbArg")
			if arg == "" {
				return nil
			}
			if arg == "." || arg == ".." {
				base := filepath.Base(p.newBackendDir(a))
				if scaffold.CheckBackendName(base) == nil {
					return base
				}
				clean := sanitizeBackendName(base)
				if clean != "" && scaffold.CheckBackendName(clean) == nil {
					return clean
				}
				return nil
			}
			return filepath.Base(arg)
		}, Validate: func(v string, a *prompt.Answers) string {
			e := backendNameErr(v, a)
			if e != "" {
				return e
			}
			a2 := prompt.NewAnswers(map[string]any{"nbName": v, "nbArg": a.Str("nbArg")})
			dir := p.newBackendDir(a2)
			r, err := filepath.Rel(p.app, dir)
			if p.app != "" && (err != nil || r == "." || strings.HasPrefix(r, "..")) {
				return "a backend goes in a folder of the app " + p.app + ", like api/" + v
			}
			if exists(filepath.Join(dir, layout.SpecFile)) {
				return layout.SpecFile + " already exists in " + p.rel(dir)
			}
			if exists(filepath.Join(dir, "go.mod")) {
				return "go.mod already exists in " + p.rel(dir)
			}
			return ""
		}, Hint: hint("one lowercase word; goes in api/<name> by default")},
		{ID: "nbModule", Label: "Go module", Kind: prompt.Text, Default: func(a *prompt.Answers) any { return a.Str("nbName") }, Validate: moduleErr},
		partsStep("nbParts", "Parts", nil),
	}
}

func backendNameErr(v string, _ *prompt.Answers) string {
	err := scaffold.CheckBackendName(v)
	if err != nil {
		return strings.TrimPrefix(err.Error(), fmt.Sprintf("backend name %q: ", v))
	}
	return ""
}

func moduleErr(v string, _ *prompt.Answers) string {
	if !regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._~/-]*$`).MatchString(v) || strings.HasSuffix(v, "/") {
		return "a Go module path, like github.com/you/shopd"
	}
	return ""
}

func featureNameStep(id string, info *scaffold.Info) prompt.Step {
	return prompt.Step{ID: id, Label: "Feature name", Kind: prompt.Text, Validate: func(v string, _ *prompt.Answers) string {
		err := scaffold.CheckFeatureName(v)
		if err != nil {
			return strings.TrimPrefix(err.Error(), fmt.Sprintf("feature name %q: ", v))
		}
		if slices.Contains(info.Features, v) {
			return "the feature " + v + " exists already"
		}
		return ""
	}, Hint: hint("lowercase words joined by _, like widgets, auth or api_keys")}
}

// --- ts add route ---

var methods = []string{"GET", "POST", "PUT", "PATCH", "DELETE"}

func featureOf(a *prompt.Answers) string {
	if a.Str("rFeature") == optNew {
		return a.Str("rFeatName")
	}
	return a.Str("rFeature")
}

// splitPath splits /widgets/{id}?page&q into the path and the query names.
func splitPath(s string) (string, []string) {
	path, query, _ := strings.Cut(s, "?")
	var names []string
	for n := range strings.SplitSeq(query, "&") {
		if n != "" {
			names = append(names, n)
		}
	}
	return path, names
}

// What a route with a response answers (rShape).
const (
	shapeOne      = "one"
	shapeList     = "list"
	shapeOptional = "optional"
)

var normParams = regexp.MustCompile(`\{[^}]*\}`)

func (p *place) routeSteps(a *prompt.Answers, root string, info *scaffold.Info) []prompt.Step {
	s := []prompt.Step{{ID: "rFeature", Label: "Feature", Kind: prompt.Select, Required: "the feature", Options: func(*prompt.Answers) []prompt.Option {
		var opts []prompt.Option
		for _, f := range info.Features {
			n := 0
			for _, r := range info.Routes {
				if r.Feature == f {
					n++
				}
			}
			opts = append(opts, prompt.Option{Value: f, Label: f, Hint: fmt.Sprintf("%d routes", n)})
		}
		return append(opts, prompt.Option{Value: optNew, Label: "New feature…"})
	}}}
	if a.Str("rFeature") == optNew {
		s = append(s, featureNameStep("rFeatName", info))
	}
	s = append(s, prompt.Step{ID: "rMethod", Label: "Method", Kind: prompt.Select, Required: "the method", Options: func(*prompt.Answers) []prompt.Option {
		opts := make([]prompt.Option, len(methods))
		for i, m := range methods {
			opts[i] = prompt.Option{Value: m, Label: m}
		}
		return opts
	}})
	s = append(s, prompt.Step{ID: "rPath", Label: "Path", Kind: prompt.Text, Default: func(a *prompt.Answers) any { return guessPath(a, info) },
		Validate: func(v string, a *prompt.Answers) string { return pathErr(v, a, info) },
		Hint:     hint("{name} for path params, ?name&other for query params, like /widgets/{widget_id}")})
	path, fromPath := splitPath(a.Str("rPath"))
	feature := featureOf(a)
	local := []string(nil)
	if root != "" && feature != "" {
		names, err := scaffold.Schemas(root, feature)
		if err == nil {
			local = names.Local
		}
	}
	if a.Str("rFeature") == optNew && feature != "" {
		local = append(local, scaffold.ModelType(feature))
	}
	s = append(s, paramSteps(a, path, fromPath, info, local)...)
	s = append(s, operationSteps(info)...)
	s = append(s, accessSteps(a, info)...)
	s = append(s, answerSteps(a, feature, info, local)...)
	if info.Parts.DB && feature != "" && a.Str("rFeature") != optNew {
		s = append(s, routeQuerySteps(a, root, feature)...)
	}
	return s
}

func routeQuerySteps(a *prompt.Answers, root, feature string) []prompt.Step {
	qName := exported(a.Str("rOp"))
	if !scaffold.HasQuery(root, feature, qName) {
		return []prompt.Step{{ID: "rQuery", Label: "Add a query for it?", Kind: prompt.Select, Default: func(a *prompt.Answers) any {
			// The skeleton reads the feature's table: offer it once it exists.
			if scaffold.FeatureTable(root, feature) && scaffold.QueryVerb(exported(a.Str("rOp"))) != "" {
				return "yes"
			}
			return "no"
		}, Options: func(a *prompt.Answers) []prompt.Option {
			n := exported(a.Str("rOp"))
			return []prompt.Option{
				{Value: "yes", Label: "Yes", Hint: n + " in db/queries/" + feature + ".sql, its port and repo methods; ts gen --fix wires them"},
				{Value: "no", Label: "No"},
			}
		}}}
	}
	s := []prompt.Step{{ID: "rQuery", Label: "Query " + qName + " already exists — wire it?", Kind: prompt.Select, Default: func(*prompt.Answers) any {
		if scaffold.HasPortMethod(root, feature, qName) {
			return "no"
		}
		return "yes"
	}, Options: func(*prompt.Answers) []prompt.Option {
		return []prompt.Option{
			{Value: "yes", Label: "Yes", Hint: "add " + qName + " to ports/" + feature + ".go and repo.go; ts gen --fix wires them"},
			{Value: "no", Label: "No", Hint: "pick another query name, or none"},
		}
	}}}
	if a.Str("rQuery") == "no" {
		s = append(s, prompt.Step{ID: "rQueryAlt", Label: "Another query", Kind: prompt.Text, Optional: true, Default: def(""),
			Validate: func(v string, _ *prompt.Answers) string {
				err := scaffold.CheckQueryName(v)
				if err != nil {
					return strings.TrimPrefix(err.Error(), fmt.Sprintf("query name %q: ", v))
				}
				if scaffold.HasQuery(root, feature, v) {
					return v + " is already declared in db/queries/" + feature + ".sql"
				}
				return ""
			},
			Hint: hint("name a new query for db/queries/" + feature + ".sql, or ⏎ for none")})
	}
	return s
}

// querySteps asks ts add query's questions: the feature, the name, the
// kind, and whether to add the route that calls it.
func querySteps(_ *prompt.Answers, root string, info *scaffold.Info) []prompt.Step {
	return []prompt.Step{
		{ID: "qFeature", Label: "Feature", Kind: prompt.Select, Required: "the feature", Options: func(*prompt.Answers) []prompt.Option {
			opts := make([]prompt.Option, 0, len(info.Features))
			for _, f := range info.Features {
				opts = append(opts, prompt.Option{Value: f, Label: f})
			}
			return opts
		}},
		{ID: "qName", Label: "Query name", Kind: prompt.Text, Validate: func(v string, a *prompt.Answers) string {
			err := scaffold.CheckQueryName(v)
			if err != nil {
				return strings.TrimPrefix(err.Error(), fmt.Sprintf("query name %q: ", v))
			}
			if f := a.Str("qFeature"); f != "" && scaffold.HasQuery(root, f, v) {
				return v + " is already declared in db/queries/" + f + ".sql"
			}
			return ""
		}, Hint: hint("Get…, List…, Create…, Update… or Delete… shape its skeleton, like ListTodos")},
		{ID: "qKind", Label: "Returns", Kind: prompt.Select, Default: func(a *prompt.Answers) any { return scaffold.DefaultQueryKind(a.Str("qName")) },
			Options: func(*prompt.Answers) []prompt.Option {
				return []prompt.Option{{Value: scaffold.QueryOne, Label: ":one", Hint: "a row"}, {Value: scaffold.QueryMany, Label: ":many", Hint: "rows"}, {Value: scaffold.QueryExec, Label: ":exec", Hint: "nothing"}}
			}},
		{ID: "qRoute", Label: "Add a route for it?", Kind: prompt.Select, Default: def("no"), Options: func(a *prompt.Answers) []prompt.Option {
			if scaffold.QueryVerb(a.Str("qName")) == "" {
				return []prompt.Option{{Value: "no", Label: "No", Hint: "only Get, List, Create, Update and Delete queries get one"}}
			}
			table := scaffold.ResolveQueryTable(root, scaffold.Query{Feature: a.Str("qFeature"), Name: a.Str("qName"), Table: a.Str("qTable")})
			m, path, _ := queryRoute(table, a.Str("qName"))
			return []prompt.Option{{Value: "yes", Label: "Yes", Hint: m + " " + path}, {Value: "no", Label: "No"}}
		}},
	}
}

// queryRoute is the route a query's name suggests: its method, path and
// shape.
func queryRoute(feature, name string) (method, path, shape string) {
	id := "{" + scaffold.Singular(feature) + "_id}"
	switch scaffold.QueryVerb(name) {
	case "get":
		return "GET", "/" + feature + "/" + id, shapeOne
	case "list":
		return "GET", "/" + feature, shapeList
	case "create":
		return "POST", "/" + feature, shapeOne
	case "update":
		return "PATCH", "/" + feature + "/" + id, shapeOne
	case "delete":
		return "DELETE", "/" + feature + "/" + id, ""
	}
	return "", "", ""
}

// paramSteps asks the path parameters' types, then the query parameters,
// one after another.
func paramSteps(a *prompt.Answers, path string, fromPath []string, info *scaffold.Info, local []string) []prompt.Step {
	var s []prompt.Step
	for _, n := range scaffold.PathParams(path) {
		s = append(s, typeSteps(a, "rParam_"+n, "Type of {"+n+"}", n, false, info, local)...)
	}
	used := map[string]bool{}
	for _, n := range scaffold.PathParams(path) {
		used[n] = true
	}
	for i := range 50 {
		id := "rQ" + strconv.Itoa(i)
		suggest := ""
		for _, fp := range fromPath {
			if !used[fp] {
				suggest = fp
				break
			}
		}
		taken := copySet(used)
		s = append(s, prompt.Step{ID: id, Label: "Query param", Kind: prompt.Text, Optional: true, Loop: true, Default: def(suggest),
			Validate: func(v string, _ *prompt.Answers) string {
				if !scaffold.ParamNamePattern.MatchString(v) {
					return "snake_case, like page_size"
				}
				if taken[v] {
					return v + " is a param already"
				}
				return ""
			}, Hint: hint(map[bool]string{true: "name one, or ⏎ on empty for none", false: "another, or ⏎ on empty to finish"}[i == 0])})
		name := a.Str(id)
		if name == "" {
			break
		}
		used[name] = true
		s = append(s, typeSteps(a, id+"t", "Type of ?"+name, name, true, info, local)...)
		s = append(s, prompt.Step{ID: id + "r", Label: "?" + name + " is", Kind: prompt.Select, Options: func(*prompt.Answers) []prompt.Option {
			return []prompt.Option{{Value: false, Label: "optional"}, {Value: true, Label: "required"}}
		}})
	}
	return s
}

// operationSteps asks the operation's name and text.
func operationSteps(info *scaffold.Info) []prompt.Step {
	return []prompt.Step{{ID: "rOp", Label: "Operation", Kind: prompt.Text,
		Default: func(a *prompt.Answers) any {
			path, _ := splitPath(a.Str("rPath"))
			shape := a.Str("rShape")
			return scaffold.DefaultOp(a.Str("rMethod"), path, shape == shapeOptional || shape == shapeOne)
		},
		Validate: func(v string, _ *prompt.Answers) string {
			if !scaffold.OpPattern.MatchString(v) {
				return "lowerCamelCase, like createWidget"
			}
			for _, r := range info.Routes {
				if r.Op == v {
					return "used by " + r.Method + " " + r.Path + " already"
				}
			}
			return ""
		}, Hint: hint("the operationId; tab takes the suggestion")}, {ID: "rDesc", Label: "Description", Kind: prompt.Text, Optional: true, Default: def(""),
		Hint: func(a *prompt.Answers) string {
			return "for /docs, beyond the summary " + strconv.Quote(scaffold.Summary(a.Str("rOp"))) + "; ⏎ leaves it out"
		}}}
}

// accessSteps asks who can call the route: security, x-scope and x-cache.
func accessSteps(a *prompt.Answers, info *scaffold.Info) []prompt.Step {
	var s []prompt.Step
	if len(info.Schemes) == 0 {
		if a.Str("rScope") != "" {
			s = append(s, prompt.Step{ID: "rScope", Label: "Scope", Kind: prompt.Select,
				Validate: func(v string, _ *prompt.Answers) string {
					if v != "" {
						return "requires the auth part (no securitySchemes in " + layout.SpecFile + ")"
					}
					return ""
				},
				Options: func(*prompt.Answers) []prompt.Option {
					return withAnswer([]prompt.Option{{Value: "", Label: "none"}}, a.Str("rScope"))
				}})
		}
		return s
	}
	s = append(s, prompt.Step{ID: "rAuth", Label: "Who can call it?", Kind: prompt.Select, Default: def(optDefault), Options: func(*prompt.Answers) []prompt.Option {
		opts := []prompt.Option{{Value: optDefault, Label: "the spec's default", Hint: strings.Join(info.Default, " or ")}, {Value: optPublic, Label: "anyone", Hint: "security: []"}}
		for _, sc := range info.Schemes {
			opts = append(opts, prompt.Option{Value: sc, Label: sc})
		}
		if len(info.Schemes) > 1 {
			all := strings.Join(info.Schemes, ",")
			opts = append(opts, prompt.Option{Value: all, Label: strings.Join(info.Schemes, " or ")})
		}
		return withAnswer(opts, a.Str("rAuth"))
	}})
	if a.Str("rAuth") == optPublic && a.Str("rScope") != "" {
		s = append(s, prompt.Step{ID: "rScope", Label: "Scope", Kind: prompt.Select,
			Validate: func(v string, _ *prompt.Answers) string {
				if v != "" {
					return "can't be used on a public route (security: [])"
				}
				return ""
			},
			Options: func(*prompt.Answers) []prompt.Option {
				return withAnswer([]prompt.Option{{Value: "", Label: "none"}}, a.Str("rScope"))
			}})
	} else if a.Str("rAuth") != optPublic && (len(info.Scopes) > 0 || a.Str("rScope") != "") {
		s = append(s, prompt.Step{ID: "rScope", Label: "Scope", Kind: prompt.Select, Default: def(""),
			Validate: func(v string, _ *prompt.Answers) string {
				if v != "" && info.Parts.Problems && !slices.Contains(info.Scopes, v) {
					return strings.TrimPrefix(scaffold.UndeclaredScopeError(v, info.Scopes).Error(), fmt.Sprintf("scope %q ", v))
				}
				return ""
			},
			Options: func(*prompt.Answers) []prompt.Option {
				opts := make([]prompt.Option, 0, 1+len(info.Scopes))
				opts = append(opts, prompt.Option{Value: "", Label: "none"})
				for _, sc := range info.Scopes {
					opts = append(opts, prompt.Option{Value: sc, Label: sc, Hint: "x-scope"})
				}
				return withAnswer(opts, a.Str("rScope"))
			}})
	}
	if a.Str("rAuth") == optPublic && a.Str("rMethod") == "GET" {
		s = append(s, prompt.Step{ID: "rCache", Label: "Edge cache", Kind: prompt.Select, Default: def(false), Options: func(*prompt.Answers) []prompt.Option {
			return []prompt.Option{{Value: false, Label: "no"}, {Value: true, Label: "yes", Hint: "x-cache: shared"}}
		}})
	}
	return s
}

func schemaNameValidator(local []string, info *scaffold.Info) func(string, *prompt.Answers) string {
	return func(v string, _ *prompt.Answers) string {
		if v == "" || v == optNew || slices.Contains(local, v) || slices.Contains(info.Schemas, v) {
			return ""
		}
		if !scaffold.SchemaNamePattern.MatchString(v) {
			return "PascalCase, like NewWidget (undeclared schemas are stubbed in the feature's spec.yml)"
		}
		return ""
	}
}

// answerSteps asks the body, the response and how it's answered.
func answerSteps(a *prompt.Answers, feature string, info *scaffold.Info, local []string) []prompt.Step {
	var s []prompt.Step
	schemaErr := schemaNameValidator(local, info)
	if slices.Contains([]string{"POST", "PUT", "PATCH"}, a.Str("rMethod")) {
		s = append(s, prompt.Step{ID: "rBody", Label: "Request body", Kind: prompt.Select, Default: func(a *prompt.Answers) any { return guessBody(a, local) },
			Validate: schemaErr,
			Options: func(a *prompt.Answers) []prompt.Option {
				return append(schemaOptions(a, local, info, "rBody"), prompt.Option{Value: "", Label: "none"})
			}})
		if a.Str("rBody") == optNew {
			s = append(s, newSchemaStep("rBodyNew", "Body schema", "body", local, info))
		}
	}
	s = append(s, prompt.Step{ID: "rResp", Label: "Response", Kind: prompt.Select, Default: func(a *prompt.Answers) any { return guessResponse(a, local) },
		Validate: schemaErr,
		Options: func(a *prompt.Answers) []prompt.Option {
			return append([]prompt.Option{{Value: "", Label: "none", Hint: "204 No Content"}}, schemaOptions(a, local, info, "rResp")...)
		}})
	if a.Str("rResp") == optNew {
		s = append(s, newSchemaStep("rRespNew", "Response schema", "response", local, info))
	}
	tags := info.Tags[feature]
	if len(tags) > 1 || len(tags) == 1 && tags[0] != feature {
		s = append(s, prompt.Step{ID: "rTag", Label: "Docs tag", Kind: prompt.Select, Default: def(tags[0]), Options: func(*prompt.Answers) []prompt.Option {
			var opts []prompt.Option
			for _, t := range tags {
				opts = append(opts, prompt.Option{Value: t, Label: t})
			}
			if !slices.Contains(tags, feature) {
				opts = append(opts, prompt.Option{Value: feature, Label: feature, Hint: "the feature's name"})
			}
			return withAnswer(opts, a.Str("rTag"))
		}})
	}
	if a.Str("rResp") != "" {
		s = append(s, prompt.Step{ID: "rShape", Label: "Answers", Kind: prompt.Select, Default: func(a *prompt.Answers) any {
			if a.Str("rMethod") == "GET" && strings.HasPrefix(a.Str("rOp"), "list") {
				return shapeList
			}
			return shapeOne
		}, Options: func(a *prompt.Answers) []prompt.Option {
			n := responseName(a)
			return []prompt.Option{
				{Value: shapeOne, Label: "one " + n},
				{Value: shapeList, Label: "a list", Hint: "{items: [" + n + "]}"},
				{Value: shapeOptional, Label: "one " + n + " or nothing", Hint: "204 when Operations returns nil"},
			}
		}})
	}
	s = append(s, prompt.Step{ID: "rStatus", Label: "Status", Kind: prompt.Select, Default: func(a *prompt.Answers) any {
		switch {
		case a.Str("rResp") == "":
			return "204"
		case a.Str("rMethod") == "POST" && strings.HasPrefix(a.Str("rOp"), "create"):
			return "201"
		}
		return "200"
	}, Options: func(a *prompt.Answers) []prompt.Option {
		opts := []prompt.Option{{Value: "200", Label: "200", Hint: "OK"}, {Value: "201", Label: "201", Hint: "Created"}, {Value: "202", Label: "202", Hint: "Accepted"}}
		if a.Str("rResp") == "" {
			opts = append([]prompt.Option{{Value: "204", Label: "204", Hint: "No Content"}}, opts...)
			for i := range opts[1:] {
				opts[i+1].Hint += ", empty"
			}
		}
		return opts
	}})
	return s
}

func responseName(a *prompt.Answers) string {
	if a.Str("rResp") == optNew {
		return a.Str("rRespNew")
	}
	return a.Str("rResp")
}

func copySet(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	maps.Copy(out, m)
	return out
}

// withAnswer adds an answer given up front that no option has (a flag's
// value) as an option of its own, so it can be kept.
func withAnswer(opts []prompt.Option, v string) []prompt.Option {
	if v == "" || slices.ContainsFunc(opts, func(o prompt.Option) bool { return fmt.Sprint(o.Value) == v }) {
		return opts
	}
	return append(opts, prompt.Option{Value: v, Label: v, Hint: "from the flags"})
}

func guessPath(a *prompt.Answers, info *scaffold.Info) string {
	f := featureOf(a)
	if f == "" {
		return ""
	}
	col := "/" + strings.ReplaceAll(f, "_", "-")
	item := col + "/{" + scaffold.Singular(f) + "_id}"
	switch a.Str("rMethod") {
	case "POST":
		return col
	case "GET":
		for _, r := range info.Routes {
			if r.Method == http.MethodGet && r.Path == col {
				return item
			}
		}
		return col
	}
	return item
}

func pathErr(v string, a *prompt.Answers, info *scaffold.Info) string {
	path, query, hasQuery := strings.Cut(v, "?")
	if !scaffold.PathPattern.MatchString(path) {
		return "starts with /; segments are lowercase words or {snake_case} params, with a :verb if any"
	}
	if hasQuery {
		for n := range strings.SplitSeq(query, "&") {
			if !scaffold.ParamNamePattern.MatchString(n) {
				return "the query part is ?name or ?name&other, snake_case"
			}
		}
	}
	for _, r := range info.Routes {
		if r.Method == a.Str("rMethod") && normParams.ReplaceAllString(r.Path, "{}") == normParams.ReplaceAllString(path, "{}") {
			return fmt.Sprintf("%s %s exists already (%s, in %s)", r.Method, r.Path, r.Op, r.Feature)
		}
	}
	return ""
}

// typeSteps asks a parameter's type: the shared parameter of its name,
// the Go types the spec knows, the schemas, or any other Go type.
func typeSteps(a *prompt.Answers, id, label, name string, query bool, info *scaffold.Info, local []string) []prompt.Step {
	key := name
	if query {
		key = "?" + name
	}
	shared, isShared := info.Params[key]
	sharedHint := "shared parameter"
	c, ok := info.FeatureParams[featureOf(a)][key]
	if ok {
		shared, isShared, sharedHint = c, true, "the feature's parameter"
	}
	s := []prompt.Step{{ID: id, Label: label, Kind: prompt.Select,
		Default: func(*prompt.Answers) any {
			switch {
			case isShared:
				return "param:" + shared
			case name == "id" || strings.HasSuffix(name, "_id"):
				if slices.Contains(info.Schemas, "UUID") {
					return "schema:UUID"
				}
				return "uuid.UUID"
			case slices.Contains([]string{"page", "limit", "offset", "size", "page_size", "count"}, name):
				return "int"
			}
			return "string"
		},
		Options: func(*prompt.Answers) []prompt.Option {
			var opts []prompt.Option
			if isShared {
				opts = append(opts, prompt.Option{Value: "param:" + shared, Label: shared, Hint: sharedHint})
			}
			for _, t := range scaffold.ParamTypes {
				opts = append(opts, prompt.Option{Value: t, Label: t})
			}
			for _, sc := range local {
				opts = append(opts, prompt.Option{Value: "schema:" + sc, Label: sc, Hint: "feature schema"})
			}
			for _, sc := range info.Schemas {
				opts = append(opts, prompt.Option{Value: "schema:" + sc, Label: sc, Hint: "api-spec.yml schema"})
			}
			opts = append(opts, prompt.Option{Value: optOther, Label: "Other Go type…", Hint: "[]T, uint16, slug.Slug"})
			return withAnswer(opts, a.Str(id))
		}}}
	if a.Str(id) == optOther {
		s = append(s, prompt.Step{ID: id + "_go", Label: label + ", Go type", Kind: prompt.Text, Validate: func(v string, _ *prompt.Answers) string {
			err := scaffold.CheckType(v)
			if err != nil {
				return err.Error()
			}
			return ""
		}, Hint: hint("any Go type the param parses into, like uint16, []string or slug.Slug")})
		t := strings.TrimLeft(a.Str(id+"_go"), "[]*")
		if strings.Contains(t, ".") && !slices.Contains(scaffold.ParamTypes, t) && !strings.Contains(t, ":") {
			pkg, _, _ := strings.Cut(t, ".")
			s = append(s, prompt.Step{ID: id + "_imp", Label: "Import path of " + pkg, Kind: prompt.Text, Validate: moduleErr, Hint: hint("like github.com/you/shopd/" + pkg)})
		}
	}
	return s
}

// paramType is the answered type of the parameter asked as id.
func paramType(a *prompt.Answers, id string) (string, string) {
	t := a.Str(id)
	if t == optOther {
		return a.Str(id + "_go"), a.Str(id + "_imp")
	}
	return t, ""
}

func schemaOptions(a *prompt.Answers, local []string, info *scaffold.Info, id string) []prompt.Option {
	opts := make([]prompt.Option, 0, len(local)+1+len(info.Schemas))
	for _, sc := range local {
		opts = append(opts, prompt.Option{Value: sc, Label: sc})
	}
	opts = append(opts, prompt.Option{Value: optNew, Label: "New schema…"})
	for _, sc := range info.Schemas {
		opts = append(opts, prompt.Option{Value: sc, Label: sc, Hint: "api-spec.yml"})
	}
	v := a.Str(id)
	if v != "" && !slices.ContainsFunc(opts, func(o prompt.Option) bool { return fmt.Sprint(o.Value) == v }) {
		return append(opts, prompt.Option{Value: v, Label: v, Hint: "new — will stub in spec.yml"})
	}
	return opts
}

func newSchemaStep(id, label, which string, local []string, info *scaffold.Info) prompt.Step {
	return prompt.Step{ID: id, Label: label + " name", Kind: prompt.Text,
		Default: func(a *prompt.Answers) any { return suggestSchema(a, which) },
		Validate: func(v string, a *prompt.Answers) string {
			if !scaffold.SchemaNamePattern.MatchString(v) {
				return "PascalCase, like NewWidget"
			}
			if slices.Contains(local, v) || slices.Contains(info.Schemas, v) {
				return v + " exists already"
			}
			if id == "rRespNew" && a.Str("rBody") == optNew && a.Str("rBodyNew") == v {
				return v + " is the new body schema already"
			}
			return ""
		}, Hint: hint("an object schema in the feature's spec.yml; oapi-codegen writes its Go type")}
}

func suggestSchema(a *prompt.Answers, which string) string {
	t := scaffold.ModelType(featureOf(a))
	if which == "response" {
		return t
	}
	switch a.Str("rMethod") {
	case "POST":
		return "New" + t
	case "PATCH":
		return t + "Patch"
	}
	return t + "Input"
}

func guessBody(a *prompt.Answers, local []string) any {
	s := suggestSchema(a, "body")
	if slices.Contains(local, s) {
		return s
	}
	return optNew
}

func guessResponse(a *prompt.Answers, local []string) any {
	if a.Str("rMethod") == "DELETE" {
		return ""
	}
	t := scaffold.ModelType(featureOf(a))
	if slices.Contains(local, t) {
		return t
	}
	return optNew
}

// --- ts add problem ---

var statuses = [][2]string{{"400", "Bad Request"}, {"401", "Unauthorized"}, {"403", "Forbidden"}, {"404", "Not Found"}, {"409", "Conflict"}, {"410", "Gone"}, {"422", "Unprocessable Content"}, {"429", "Too Many Requests"}, {"500", "Internal Server Error"}, {"502", "Bad Gateway"}, {"503", "Service Unavailable"}}

func guessStatus(slug string) string {
	switch {
	case regexp.MustCompile(`not-found|missing`).MatchString(slug):
		return "404"
	case regexp.MustCompile(`taken|exists|conflict|duplicate|closed|already|sold-out`).MatchString(slug):
		return "409"
	case regexp.MustCompile(`invalid|too-`).MatchString(slug):
		return "422"
	case regexp.MustCompile(`forbidden|not-allowed|insufficient`).MatchString(slug):
		return "403"
	case regexp.MustCompile(`unauth`).MatchString(slug):
		return "401"
	}
	return "400"
}

func problemSteps(a *prompt.Answers, info *scaffold.Info) []prompt.Step {
	var s []prompt.Step
	if !info.Parts.Problems {
		s = append(s, prompt.Step{ID: "pOn", Kind: prompt.Confirm, Label: "The problems part is off. Turn it on first?"})
	}
	s = append(s, choice("pWhere", "Where", "",
		prompt.Option{Value: "repo", Label: "In the backend", Hint: "problems.yml"},
		prompt.Option{Value: "feature", Label: "In a feature", Hint: "its spec.yml"},
		prompt.Option{Value: "shared", Label: "Answer a named error with a shared problem", Hint: "x-shared-errors"}))
	errStep := prompt.Step{ID: "pError", Label: "Named error", Kind: prompt.Text, Default: func(a *prompt.Answers) any {
		if a.Str("pWhere") == "shared" {
			return ""
		}
		return "Err" + scaffold.Pascal(a.Str("pSlug"))
	}, Validate: func(v string, _ *prompt.Answers) string {
		if !scaffold.ErrorNamePattern.MatchString(v) {
			return "like ErrWidgetSoldOut"
		}
		return ""
	}, Hint: hint("what the service returns")}
	detail := prompt.Step{ID: "pDetail", Label: "Detail", Kind: prompt.Text, Validate: func(v string, a *prompt.Answers) string {
		title := a.Str("pTitle")
		if a.Str("pWhere") == "shared" {
			title = scaffold.TitleCase(a.Str("pShared"))
		}
		err := scaffold.CheckProblemDetail(v, title)
		if err != nil {
			return err.Error()
		}
		return ""
	}, Hint: hint(`lowercase, no trailing punctuation, like "widget is archived"`)}
	if a.Str("pWhere") == "shared" {
		s = append(s, prompt.Step{ID: "pShared", Label: "Shared problem", Kind: prompt.Select, Required: "the shared problem's slug", Options: func(*prompt.Answers) []prompt.Option {
			var opts []prompt.Option
			for _, slug := range info.Shared {
				opts = append(opts, prompt.Option{Value: slug, Label: slug})
			}
			if len(opts) == 0 {
				opts = append(opts, prompt.Option{Value: "", Label: "no shared problems (../problems.yml)", Disabled: true})
			}
			return withAnswer(opts, a.Str("pShared"))
		}})
		errStep.Required = "--error"
		return append(s, errStep, detail)
	}
	if a.Str("pWhere") == "feature" {
		s = append(s, prompt.Step{ID: "pFeature", Label: "Feature", Kind: prompt.Select, Required: "--feature", Options: func(*prompt.Answers) []prompt.Option {
			var opts []prompt.Option
			for _, f := range info.Features {
				opts = append(opts, prompt.Option{Value: f, Label: f})
			}
			if len(opts) == 0 {
				opts = append(opts, prompt.Option{Value: "", Label: "no features yet", Disabled: true})
			}
			return withAnswer(opts, a.Str("pFeature"))
		}})
	}
	s = append(s,
		prompt.Step{ID: "pSlug", Label: "Slug", Kind: prompt.Text, Validate: func(v string, _ *prompt.Answers) string {
			if !scaffold.SlugPattern.MatchString(v) {
				return "lowercase words joined by -, like widget-sold-out"
			}
			st, ok := info.Problems[v]
			if ok {
				return fmt.Sprintf("%s is declared already (%d)", v, st)
			}
			return ""
		}},
		prompt.Step{ID: "pStatus", Label: "Status", Kind: prompt.Select, Default: func(a *prompt.Answers) any { return guessStatus(a.Str("pSlug")) }, Options: func(*prompt.Answers) []prompt.Option {
			opts := make([]prompt.Option, len(statuses))
			for i, st := range statuses {
				opts[i] = prompt.Option{Value: st[0], Label: st[0], Hint: st[1]}
			}
			return withAnswer(opts, a.Str("pStatus"))
		}},
		prompt.Step{ID: "pTitle", Label: "Title", Kind: prompt.Text, Default: func(a *prompt.Answers) any { return scaffold.TitleCase(a.Str("pSlug")) }},
		detail, errStep)
	if info.Parts.DB {
		s = append(s, prompt.Step{ID: "pConstraint", Label: "Database constraint", Kind: prompt.Text, Optional: true, Validate: func(v string, _ *prompt.Answers) string {
			for part := range strings.SplitSeq(v, ",") {
				c := strings.TrimSpace(part)
				if !regexp.MustCompile(`^[a-z][a-z0-9_]*$`).MatchString(c) {
					return "a constraint's name, like widgets_name_key"
				}
			}
			return ""
		}, Hint: hint("whose violation surfaces as the error; ⏎ on empty for none")})
	}
	return s
}

// --- ts add migration ---

func migrationSteps(info *scaffold.Info) []prompt.Step {
	var s []prompt.Step
	if !info.Parts.DB {
		s = append(s, prompt.Step{ID: "mOn", Kind: prompt.Confirm, Label: "The db part is off. Turn it on first?"})
	}
	return append(s, prompt.Step{ID: "mName", Label: "Migration name", Kind: prompt.Text, Validate: func(v string, _ *prompt.Answers) string {
		if !scaffold.MigrationPattern.MatchString(v) {
			return "lowercase words joined by _, like add_widget_notes"
		}
		return ""
	}, Hint: hint(fmt.Sprintf("it becomes db/migrations/%03d_<name>.sql", info.Migrations+1))})
}
