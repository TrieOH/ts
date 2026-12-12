package scaffold

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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
}

var (
	pathPattern  = regexp.MustCompile(`^(/([a-z0-9_.-]+|\{[a-z][a-z0-9_]*\}))+$`)
	paramPattern = regexp.MustCompile(`\{([a-z][a-z0-9_]*)\}`)
	opPattern    = regexp.MustCompile(`^[a-z][A-Za-z0-9]*$`)
	methods      = []string{"get", "post", "put", "patch", "delete"}
)

// AddRoute writes the operation into the feature's spec.yml, then bundles
// the spec to check it; when that fails, the file is put back as it was.
// It returns the operationId.
func AddRoute(root string, r Route) (string, error) {
	method := strings.ToLower(r.Method)
	if !slices.Contains(methods, method) {
		return "", fmt.Errorf("method %q: one of GET, POST, PUT, PATCH, DELETE", r.Method)
	}
	if !pathPattern.MatchString(r.Path) {
		return "", fmt.Errorf("path %q: segments of lowercase words, or {snake_case} parameters, like /widgets/{widget_id}", r.Path)
	}
	op := r.Op
	if op == "" {
		op = defaultOp(method, r.Path)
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
	shared, err := sharedParameters(filepath.Join(root, layout.SpecFile))
	if err != nil {
		return "", err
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

// sharedParameters maps each path parameter that api-spec.yml declares
// under components.parameters to its component name, so a route reuses it.
func sharedParameters(spec string) (map[string]string, error) {
	f, err := readYAML(spec)
	if err != nil {
		return nil, err
	}
	components, _ := child(f.root, "components")
	params, _ := child(components, "parameters")
	out := map[string]string{}
	if params == nil || params.Kind != yaml.MappingNode {
		return out, nil
	}
	for i := 0; i+1 < len(params.Content); i += 2 {
		name, _ := child(params.Content[i+1], "name")
		in, _ := child(params.Content[i+1], "in")
		if name != nil && in != nil && in.Value == "path" {
			out[name.Value] = params.Content[i].Value
		}
	}
	return out, nil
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
	for _, name := range []string{r.Body, r.Response} {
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
	if params := paramPattern.FindAllStringSubmatch(r.Path, -1); len(params) > 0 {
		lines = append(lines, at(1, "parameters:"))
		for _, p := range params {
			if component, ok := shared[p[1]]; ok {
				lines = append(lines, at(2, "- $ref: '../../../"+layout.SpecFile+"#/components/parameters/"+component+"'"))
				continue
			}
			lines = append(lines,
				at(2, "- name: "+p[1]),
				at(3, "in: path"),
				at(3, "required: true"),
				at(3, "description: "+summary(pascal(strings.ReplaceAll(p[1], "_", "-")))+"."),
				at(3, "schema:"),
				at(4, "type: string"),
			)
		}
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
	switch r.Response {
	case "":
		lines = append(lines, at(2, "'204':"), at(3, "description: Done"))
	default:
		status := "'200':"
		if method == "post" {
			status = "'201':"
		}
		lines = append(lines,
			at(2, status),
			at(3, "description: "+summary(op)),
			at(3, "content:"),
			at(4, "application/json:"),
			at(5, "schema:"),
			at(6, ref(r.Response)),
		)
	}
	return lines
}

// defaultOp names an operation after its method and its last literal path
// segment: GET /widgets → listWidgets, GET /widgets/{id} → getWidget,
// POST /widgets → createWidget, PUT or PATCH → updateWidget, DELETE →
// deleteWidget.
func defaultOp(method, path string) string {
	segs := strings.Split(strings.Trim(path, "/"), "/")
	last := ""
	for _, s := range segs {
		if !strings.HasPrefix(s, "{") {
			last = s
		}
	}
	plural := pascal(strings.NewReplacer("_", "-", ".", "-").Replace(last))
	single := strings.TrimSuffix(plural, "s")
	byParam := strings.HasPrefix(segs[len(segs)-1], "{")
	switch method {
	case "get":
		if byParam {
			return "get" + single
		}
		return "list" + plural
	case "post":
		return "create" + single
	case "delete":
		return "delete" + single
	}
	return "update" + single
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
