package scaffold

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/problemgen"

	"gopkg.in/yaml.v3"
)

// Route is what `ts add route` writes into a feature's spec.yml.
type Route struct {
	Feature  string
	Method   string // GET, POST, PUT, PATCH, DELETE
	Path     string // /widgets/{widget_id}
	Op       string // operationId; default from the method and the path
	Body     string // the request body's schema, by component name
	Response string // the success response's schema, by component name; none answers 204
	List     bool   // the response is {items: [Response]}, as list operations answer
	Optional bool   // the response may be nothing: a 204 next to it, which the handler answers for a nil result
	Status   int    // the success status; default 201 for a POST with a response, 200 with one, 204 without
	Tag      string // the docs tag; default the one most of the feature's operations have, or the feature

	Params      []Param  // path parameters' types, and the query parameters, in order
	Description string   // default: the summary
	Security    []string // the schemes that may call it (any one); none: the spec's default
	Public      bool     // anyone may call it: security: []
	Scope       string   // x-scope, checked by the scope checker of that name
	Cache       bool     // x-cache: shared, for a public GET
}

// Param is a path parameter's type, or a query parameter. A path parameter
// with no Param, or no Type, takes the shared parameter of its name when
// api-spec.yml declares one, else a string.
type Param struct {
	Name     string
	In       string // path or query
	Required bool   // a query parameter's; path parameters always are
	// Type is a Go type: string, int, int64, int32, float64, bool,
	// uuid.UUID, time.Time; []T for a list; schema:Name for a component
	// schema; param:Name for a shared parameter of api-spec.yml; any other
	// Go type is a string in the spec with x-go-type (and Import as its
	// x-go-type-import).
	Type   string
	Import string
}

// ParamTypes are the Go types a parameter can be without x-go-type.
var ParamTypes = []string{"string", "int", "int64", "int32", "float64", "bool", "uuid.UUID", "time.Time"}

var (
	queryPattern  = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	goTypePattern = regexp.MustCompile(`^(\[\])*\*?([A-Za-z_][A-Za-z0-9_]*\.)?[A-Za-z_][A-Za-z0-9_]*$`)
)

// CheckParam says what's wrong with p, or nil.
func CheckParam(p Param) error {
	if p.In != "path" && p.In != "query" {
		return fmt.Errorf("parameter %s: in path or query", p.Name)
	}
	if !queryPattern.MatchString(p.Name) {
		return fmt.Errorf("parameter %q: snake_case, like page_size", p.Name)
	}
	return CheckType(p.Type)
}

// CheckType says what's wrong with a parameter type (see Param.Type), or nil.
func CheckType(t string) error {
	elem := strings.TrimLeft(t, "[]")
	switch {
	case elem == "" && t != "":
		return errors.New("[]T needs a T")
	case strings.HasPrefix(t, "param:"), strings.HasPrefix(elem, "schema:"):
		if _, name, _ := strings.Cut(elem, ":"); name == "" {
			return fmt.Errorf("name the component after %q", strings.SplitAfter(elem, ":")[0])
		}
	case elem != "" && !goTypePattern.MatchString(elem):
		return fmt.Errorf("%q is not a Go type", t)
	}
	return nil
}

var (
	pathPattern  = regexp.MustCompile(`^(/([a-z0-9_.-]+|\{[a-z][a-z0-9_]*\})(:[a-z][a-z0-9_-]*)?)+$`)
	paramPattern = regexp.MustCompile(`\{([a-z][a-z0-9_]*)\}`)
	opPattern    = regexp.MustCompile(`^[a-z][A-Za-z0-9]*$`)
	methods      = []string{"get", "post", "put", "patch", "delete"}
)

// check says what's wrong with r, or nil.
func (r Route) check(method string) error {
	if !slices.Contains(methods, method) {
		return fmt.Errorf("method %q: one of GET, POST, PUT, PATCH, DELETE", r.Method)
	}
	if !pathPattern.MatchString(r.Path) {
		return fmt.Errorf("path %q: segments of lowercase words, or {snake_case} parameters, like /widgets/{widget_id} or /widgets/{code}:by-code", r.Path)
	}
	for _, p := range r.Params {
		err := CheckParam(p)
		if err != nil {
			return fmt.Errorf("parameter %s: %w", p.Name, err)
		}
		if p.In == "path" && !slices.Contains(PathParams(r.Path), p.Name) {
			return fmt.Errorf("parameter %s: not in the path %s", p.Name, r.Path)
		}
	}
	if r.Status != 0 && (r.Status < 200 || r.Status > 299 || r.Status == 204 && r.Response != "") {
		return fmt.Errorf("status %d: a 2xx, and not 204 with a response", r.Status)
	}
	if r.Optional && (r.Response == "" || r.List) {
		return errors.New("an optional response: one schema, not none or a list")
	}
	if r.Cache && (!r.Public || method != "get") {
		return errors.New("x-cache: shared is for a public GET")
	}
	if r.Public && r.Scope != "" {
		return errors.New("x-scope can't be used on a public route (security: [])")
	}
	return nil
}

// UndeclaredScopeError returns a clear actionable error when a route's x-scope
// isn't declared in api-spec.yml under x-before-handler.scopes.
func UndeclaredScopeError(scope string, declared []string) error {
	if len(declared) > 0 {
		return fmt.Errorf("scope %q is not declared in %s under x-before-handler.scopes (declared: %s); add it there first", scope, layout.SpecFile, strings.Join(declared, ", "))
	}
	return fmt.Errorf("scope %q is not declared in %s under x-before-handler.scopes; add it there first (e.g. `%s: [insufficient-role]`)", scope, layout.SpecFile, scope)
}

func declaredScopes(spec string) ([]string, error) {
	f, err := readYAML(spec)
	if err != nil {
		return nil, err
	}
	bh, _ := child(f.root, "x-before-handler")
	if bh == nil {
		return nil, nil
	}
	return keys(mustChild(bh, "scopes")), nil
}

// AddRoute writes the operation into the feature's spec.yml, then bundles
// the spec to check it; when that fails, the file is put back as it was.
// It returns the operationId.
func AddRoute(root string, r Route) (string, error) {
	method := strings.ToLower(r.Method)
	err := r.check(method)
	if err != nil {
		return "", err
	}
	op := r.Op
	if op == "" {
		op = defaultOp(method, r.Path, r.Optional)
	}
	if !opPattern.MatchString(op) {
		return "", fmt.Errorf("operationId %q: lowerCamelCase, like createWidget", op)
	}
	path := filepath.Join(root, layout.FeaturesDir, r.Feature, layout.FeatureSpec)
	f, err := readYAML(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("no feature %s: %s doesn't exist", r.Feature, path)
		}
		return "", err
	}
	original := f.bytes()
	problems, err := layout.HasProblems(root)
	if err != nil {
		return "", err
	}
	if problems && r.Scope != "" {
		scopes, err := declaredScopes(filepath.Join(root, layout.SpecFile))
		if err != nil {
			return "", err
		}
		if !slices.Contains(scopes, r.Scope) {
			return "", UndeclaredScopeError(r.Scope, scopes)
		}
	}
	shared, err := sharedParameters(filepath.Join(root, layout.SpecFile))
	if err != nil {
		return "", err
	}
	// The feature's own parameters, referenced locally (#), win over
	// api-spec.yml's.
	for k, v := range paramComponents(f.root) {
		shared[k] = "#" + v
	}
	err = f.addRoute(r, method, op, problems, shared)
	if err != nil {
		return "", err
	}
	err = os.WriteFile(path, f.bytes(), 0o644) //nolint:gosec // source, readable like the rest of the tree
	if err != nil {
		return "", err
	}
	err = problemgen.Run(filepath.Join(root, layout.SpecFile), filepath.Join(root, layout.BundleFile), filepath.Join(root, layout.ProblemsGoFile))
	if err != nil {
		restoreErr := os.WriteFile(path, original, 0o644) //nolint:gosec // putting the file back
		return "", errors.Join(fmt.Errorf("the spec doesn't bundle with it, so %s is unchanged: %w", path, err), restoreErr)
	}
	return op, nil
}

// PathParams lists the path's parameters, in order.
func PathParams(path string) []string {
	matches := paramPattern.FindAllStringSubmatch(path, -1)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		out = append(out, m[1])
	}
	return out
}

// SharedParameters is sharedParameters of the Backend at root.
func SharedParameters(root string) (map[string]string, error) {
	return sharedParameters(filepath.Join(root, layout.SpecFile))
}

// sharedParameters maps each parameter that api-spec.yml declares under
// components.parameters to its component name, so a route reuses it: a
// path parameter by its name, a query parameter by ?name.
func sharedParameters(spec string) (map[string]string, error) {
	f, err := readYAML(spec)
	if err != nil {
		return nil, err
	}
	return paramComponents(f.root), nil
}

// FeatureParameters is sharedParameters of a feature's own spec.yml: the
// parameters only its routes use.
func FeatureParameters(root, feature string) (map[string]string, error) {
	f, err := readYAML(filepath.Join(root, layout.FeaturesDir, feature, layout.FeatureSpec))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	return paramComponents(f.root), nil
}

// paramComponents maps a file's components.parameters by where they go.
func paramComponents(root *yaml.Node) map[string]string {
	components, _ := child(root, "components")
	params, _ := child(components, "parameters")
	out := map[string]string{}
	if params == nil || params.Kind != yaml.MappingNode {
		return out
	}
	for i := 0; i+1 < len(params.Content); i += 2 {
		name, _ := child(params.Content[i+1], "name")
		in, _ := child(params.Content[i+1], "in")
		switch {
		case name == nil || in == nil:
		case in.Value == "path":
			out[name.Value] = params.Content[i].Value
		case in.Value == "query":
			out["?"+name.Value] = params.Content[i].Value
		}
	}
	return out
}

func (f *yamlFile) addRoute(r Route, method, op string, problems bool, shared map[string]string) error {
	paths, pathsKey := child(f.root, "paths")
	if paths == nil {
		at := 0
		for at < len(f.lines) && strings.HasPrefix(f.lines[at], "#") {
			at++
		}
		f.insertAfter(at, "paths:")
		return f.reparseThen(func() error { return f.addRoute(r, method, op, problems, shared) })
	}
	err := f.checkOpFree(paths, op)
	if err != nil {
		return err
	}
	switch tags := f.tags(); {
	case r.Tag != "":
		r.Feature = r.Tag
	case len(tags) > 0:
		r.Feature = tags[0]
	}
	item, itemKey := child(paths, r.Path)
	if item != nil {
		if existing, _ := child(item, method); existing != nil {
			return fmt.Errorf("%s already declares %s %s", f.path, strings.ToUpper(method), r.Path)
		}
		in := indentOf(itemKey, item)
		return f.appendToMapping(itemKey, item, false, operation(in, r, method, op, problems, f.declares(r), shared))
	}
	in := indentOf(pathsKey, paths)
	entry := append([]string{strings.Repeat(" ", in) + r.Path + ":"}, operation(in+2, r, method, op, problems, f.declares(r), shared)...)
	return f.appendToMapping(pathsKey, paths, true, entry)
}

// tags lists the tags the file's operations use, the most used first.
func (f *yamlFile) tags() []string {
	paths, _ := child(f.root, "paths")
	count := map[string]int{}
	var order []string
	for i := 1; paths != nil && paths.Kind == yaml.MappingNode && i < len(paths.Content); i += 2 {
		item := paths.Content[i]
		for j := 1; item.Kind == yaml.MappingNode && j < len(item.Content); j += 2 {
			if tags, _ := child(item.Content[j], "tags"); tags != nil && len(tags.Content) > 0 {
				t := tags.Content[0].Value
				if count[t] == 0 {
					order = append(order, t)
				}
				count[t]++
			}
		}
	}
	slices.SortStableFunc(order, func(a, b string) int { return count[b] - count[a] })
	return order
}

// checkOpFree refuses an operationId the feature already uses.
func (f *yamlFile) checkOpFree(paths *yaml.Node, op string) error {
	if paths.Kind != yaml.MappingNode {
		return nil
	}
	for i := 1; i < len(paths.Content); i += 2 {
		item := paths.Content[i]
		if item.Kind != yaml.MappingNode {
			continue
		}
		for j := 1; j < len(item.Content); j += 2 {
			if id, _ := child(item.Content[j], "operationId"); id != nil && id.Value == op {
				return fmt.Errorf("%s already has an operation %s (%s %s); pass --op to name this one", f.path, op, strings.ToUpper(item.Content[j-1].Value), paths.Content[i-1].Value)
			}
		}
	}
	return nil
}

// declares reports which of the route's schemas the feature's own
// components declare (referenced locally); the rest come from api-spec.yml.
func (f *yamlFile) declares(r Route) map[string]bool {
	components, _ := child(f.root, "components")
	schemas, _ := child(components, "schemas")
	out := map[string]bool{}
	names := make([]string, 0, 2+len(r.Params))
	names = append(names, r.Body, r.Response)
	for _, p := range r.Params {
		names = append(names, strings.TrimPrefix(strings.TrimLeft(p.Type, "[]"), "schema:"))
	}
	for _, name := range names {
		if s, _ := child(schemas, name); name != "" && s != nil {
			out[name] = true
		}
	}
	return out
}

// operation is the route's operation, its method key indented by in. A
// path parameter api-spec.yml declares (shared) is referenced; any other is
// a string, to be refined by hand.
func operation(in int, r Route, method, op string, problems bool, local map[string]bool, shared map[string]string) []string {
	at := func(depth int, s string) string { return strings.Repeat(" ", in+2*depth) + s }
	ref := func(name string) string {
		if local[name] {
			return "$ref: '#/components/schemas/" + name + "'"
		}
		return "$ref: '../../../" + layout.SpecFile + "#/components/schemas/" + name + "'"
	}
	lines := []string{
		at(0, method+":"),
		at(1, "tags: ["+r.Feature+"]"),
		at(1, "operationId: "+op),
		at(1, "summary: "+summary(op)),
	}
	desc := r.Description
	if desc == "" {
		desc = summary(op) + "."
	}
	lines = append(lines, at(1, "description: "+scalar(desc)))
	switch {
	case r.Public:
		lines = append(lines, at(1, "security: []"))
	case len(r.Security) > 0:
		lines = append(lines, at(1, "security:"))
		for _, s := range r.Security {
			lines = append(lines, at(2, "- "+s+": []"))
		}
	}
	if r.Scope != "" {
		lines = append(lines, at(1, "x-scope: "+r.Scope))
	}
	if r.Cache {
		lines = append(lines, at(1, "x-cache: shared"))
	}
	var params []string
	byName := map[string]Param{}
	for _, p := range r.Params {
		byName[p.In+":"+p.Name] = p
	}
	for _, name := range PathParams(r.Path) {
		p, ok := byName["path:"+name]
		if !ok {
			p = Param{Name: name, In: "path"}
		}
		params = append(params, parameter(at, ref, p, shared)...)
	}
	for _, p := range r.Params {
		if p.In == "query" {
			params = append(params, parameter(at, ref, p, shared)...)
		}
	}
	if len(params) > 0 {
		lines = append(lines, at(1, "parameters:"))
		lines = append(lines, params...)
	}
	if r.Body != "" {
		lines = append(lines,
			at(1, "requestBody:"),
			at(2, "required: true"),
			at(2, "content:"),
			at(3, "application/json:"),
			at(4, "schema:"),
			at(5, ref(r.Body)),
		)
	}
	if problems {
		// The stub answers not-implemented; once the operation is written,
		// problemgen check says to take it out.
		lines = append(lines, at(1, "x-problems: [not-implemented]"))
	}
	lines = append(lines, at(1, "responses:"))
	return append(lines, r.responses(at, ref, method, op)...)
}

// responses is what the operation answers when it succeeds, at depth 2.
func (r Route) responses(at func(int, string) string, ref func(string) string, method, op string) []string {
	var lines []string
	switch r.Response {
	case "":
		status := 204
		if r.Status != 0 {
			status = r.Status
		}
		lines = append(lines, at(2, "'"+strconv.Itoa(status)+"':"), at(3, "description: Done"))
	default:
		status := 200
		if method == "post" {
			status = 201
		}
		if r.Status != 0 {
			status = r.Status
		}
		lines = append(lines,
			at(2, "'"+strconv.Itoa(status)+"':"),
			at(3, "description: "+summary(op)),
			at(3, "content:"),
			at(4, "application/json:"),
			at(5, "schema:"),
		)
		if r.List {
			lines = append(lines,
				at(6, "type: object"),
				at(6, "required: [items]"),
				at(6, "properties:"),
				at(7, "items:"),
				at(8, "type: array"),
				at(8, "items:"),
				at(9, ref(r.Response)),
			)
		} else {
			lines = append(lines, at(6, ref(r.Response)))
		}
		if r.Optional {
			lines = append(lines, at(2, "'204':"), at(3, "description: Nothing to return"))
		}
	}
	return lines
}

// parameter is one entry of an operation's parameters, at depth 2.
func parameter(at func(int, string) string, ref func(string) string, p Param, shared map[string]string) []string {
	key := p.Name
	if p.In == "query" {
		key = "?" + p.Name
	}
	component, isShared := shared[key]
	if c, ok := strings.CutPrefix(p.Type, "param:"); ok {
		component, isShared = c, true
		for _, v := range shared {
			if v == "#"+c {
				component = v
			}
		}
	} else if p.Type != "" {
		isShared = false
	}
	if isShared {
		if local, ok := strings.CutPrefix(component, "#"); ok {
			return []string{at(2, "- $ref: '#/components/parameters/"+local+"'")}
		}
		return []string{at(2, "- $ref: '../../../"+layout.SpecFile+"#/components/parameters/"+component+"'")}
	}
	required := p.In == "path" || p.Required
	return slices.Concat([]string{
		at(2, "- name: "+p.Name),
		at(3, "in: "+p.In),
		at(3, "required: "+strconv.FormatBool(required)),
		at(3, "description: "+summary(pascal(strings.ReplaceAll(p.Name, "_", "-")))+"."),
		at(3, "schema:"),
	}, typeSchema(func(d int, s string) string { return at(4+d, s) }, ref, p.Type, p.Import))
}

// typeSchema is the schema of a parameter of Go type t (see Param.Type).
func typeSchema(at func(int, string) string, ref func(string) string, t, imp string) []string {
	if elem, ok := strings.CutPrefix(t, "[]"); ok {
		return append([]string{at(0, "type: array"), at(0, "items:")}, typeSchema(func(d int, s string) string { return at(d+1, s) }, ref, elem, imp)...)
	}
	switch t {
	case "", "string":
		return []string{at(0, "type: string")}
	case "int":
		return []string{at(0, "type: integer"), at(0, "x-go-type: int")}
	case "int64", "int32":
		return []string{at(0, "type: integer"), at(0, "format: "+t)}
	case "float64":
		return []string{at(0, "type: number"), at(0, "format: double")}
	case "bool":
		return []string{at(0, "type: boolean")}
	case "uuid.UUID":
		// Bound to the standard library's uuid: without x-go-type,
		// oapi-codegen falls back to openapi_types.UUID (github.com/google/uuid).
		return []string{at(0, "type: string"), at(0, "format: uuid"), at(0, "x-go-type: uuid.UUID"), at(0, "x-go-type-import:"), at(1, "path: uuid")}
	case "time.Time":
		return []string{at(0, "type: string"), at(0, "format: date-time")}
	}
	if name, ok := strings.CutPrefix(t, "schema:"); ok {
		return []string{at(0, ref(name))}
	}
	lines := []string{at(0, "type: string"), at(0, "x-go-type: "+t)}
	if imp != "" {
		lines = append(lines, at(0, "x-go-type-import:"), at(1, "path: "+imp))
	}
	return lines
}

// scalar writes s as a plain YAML scalar when it reads back the same, else
// double-quoted.
func scalar(s string) string {
	var back map[string]string
	if !strings.ContainsAny(s, "#\n\"'") && yaml.Unmarshal([]byte("k: "+s), &back) == nil && back["k"] == s {
		return s
	}
	return quote(s)
}

// defaultOp names an operation after its method and its last literal path
// segment: GET /widgets → listWidgets, GET /widgets/{id} → getWidget,
// POST /widgets → createWidget, PUT or PATCH → updateWidget, DELETE →
// deleteWidget. When singleItem is true (e.g. --one or --optional), GET
// without a trailing path parameter names get<Single> instead of list<Plural>.
// A :verb names it too: GET /widgets/{code}:by-code → getWidgetByCode,
// POST /widgets/{id}:archive → archiveWidget.
func defaultOp(method, path string, singleItem bool) string {
	segs := strings.Split(strings.Trim(path, "/"), "/")
	last, verb := "", ""
	for _, s := range segs {
		s, verb, _ = strings.Cut(s, ":")
		if !strings.HasPrefix(s, "{") {
			last = s
		}
	}
	norm := strings.NewReplacer("-", "_", ".", "_").Replace(last)
	plural := pascal(strings.ReplaceAll(norm, "_", "-"))
	single := pascal(strings.ReplaceAll(Singular(norm), "_", "-"))
	byParam := strings.HasPrefix(segs[len(segs)-1], "{")
	by := ""
	if v := pascal(strings.ReplaceAll(verb, "_", "-")); strings.HasPrefix(v, "By") {
		by = v
	} else if v != "" {
		return strings.ToLower(v[:1]) + v[1:] + single
	}
	switch method {
	case "get":
		if byParam || singleItem {
			return "get" + single + by
		}
		return "list" + plural
	case "post":
		return "create" + single + by
	case "delete":
		return "delete" + single + by
	}
	return "update" + single + by
}

// summary turns an operationId into a sentence: createWidget → Create
// widget.
func summary(op string) string {
	var b strings.Builder
	for i, r := range op {
		switch {
		case i == 0:
			b.WriteString(strings.ToUpper(string(r)))
		case r >= 'A' && r <= 'Z':
			b.WriteString(" " + strings.ToLower(string(r)))
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
