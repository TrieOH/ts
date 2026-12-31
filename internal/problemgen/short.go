package problemgen

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// The markers are the short form of an operation's parameters, body and
// answers. Each stands for one OpenAPI block:
//
//	parameters: !path  the path's own, like {task_id}
//	requestBody: !body CreateTaskInput
//	responses:
//	  200: !list Task    { "items": [...] }
//	  201: !json Task
//	  204: !empty
//
// A route that needs anything else writes the block itself.
const (
	markPath  = "!path"
	markBody  = "!body"
	markJSON  = "!json"
	markList  = "!list"
	markEmpty = "!empty"
)

// expandMarkers turns every marker of the operations into its block. The
// bundle has none: clients read plain OpenAPI.
func (b *bundler) expandMarkers() error {
	var problems []error
	paths := get(b.root, "paths")
	for i := 0; i < len(paths.Content); i += 2 {
		item := paths.Content[i+1]
		if shared := get(item, "parameters"); shared != nil {
			err := stray(shared)
			if err != nil {
				problems = append(problems, fmt.Errorf("%s: %w", paths.Content[i].Value, err))
			}
		}
		for j := 0; j < len(item.Content); j += 2 {
			method, op := item.Content[j].Value, item.Content[j+1]
			if !slices.Contains(methods, method) {
				continue
			}
			err := b.expandPath(paths.Content[i].Value, item, op)
			if err == nil {
				err = b.expandOperation(op)
			}
			if err != nil {
				problems = append(problems, fmt.Errorf("%s %s: %w", strings.ToUpper(method), paths.Content[i].Value, err))
			}
		}
	}
	return errors.Join(problems...)
}

var pathParam = regexp.MustCompile(`\{(\w+)\}`)

// expandPath puts the parameters of the URL that nobody declared in the place
// of the operation's !path. An operation without the marker declares them all,
// so none is ever there without a sign.
func (b *bundler) expandPath(url string, item, op *yaml.Node) error {
	params := get(op, "parameters")
	if marker(params) == markPath {
		*params = yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{{Kind: params.Kind, Tag: markPath, Value: params.Value}}}
	}
	var missing []string
	for _, m := range pathParam.FindAllStringSubmatch(url, -1) {
		if !b.declares(params, m[1]) && !b.declares(get(item, "parameters"), m[1]) {
			missing = append(missing, m[1])
		}
	}
	at := -1
	if params != nil {
		at = slices.IndexFunc(params.Content, func(p *yaml.Node) bool { return marker(p) == markPath })
	}
	switch {
	case at < 0 && len(missing) == 0:
		return nil
	case at < 0:
		return fmt.Errorf("nothing declares {%s}: add parameters: %s", strings.Join(missing, "}, {"), markPath)
	case params.Content[at].Kind != yaml.ScalarNode || params.Content[at].Value != "":
		return fmt.Errorf("%s takes no name: it stands for every parameter of the path", markPath)
	case len(missing) == 0:
		return fmt.Errorf("%s has nothing to add: the path has no parameter that isn't declared", markPath)
	}
	blocks := make([]*yaml.Node, 0, len(missing))
	for _, name := range missing {
		block, err := b.pathParameter(url, name)
		if err != nil {
			return err
		}
		blocks = append(blocks, block)
	}
	params.Content = slices.Replace(params.Content, at, at+1, blocks...)
	return nil
}

// declares reports whether params has the path parameter name, itself or by
// reference.
func (b *bundler) declares(params *yaml.Node, name string) bool {
	return params != nil && slices.ContainsFunc(params.Content, func(p *yaml.Node) bool {
		if r := get(p, "$ref"); r != nil {
			p = get(get(get(b.root, "components"), "parameters"), r.Value[strings.LastIndex(r.Value, "/")+1:])
		}
		return isPathParameter(p, name)
	})
}

func isPathParameter(p *yaml.Node, name string) bool {
	n, in := get(p, "name"), get(p, "in")
	return n != nil && n.Value == name && in != nil && in.Value == "path"
}

// pathParameter is the parameter of url that a spec declares with that name,
// its own feature's first, or a UUID for an _id that none does.
func (b *bundler) pathParameter(url, name string) (*yaml.Node, error) {
	var found, own []string
	components := get(b.root, "components")
	if declared := get(components, "parameters"); declared != nil {
		for i := 0; i < len(declared.Content); i += 2 {
			if isPathParameter(declared.Content[i+1], name) {
				found = append(found, declared.Content[i].Value)
			}
		}
	}
	for _, c := range b.components["parameters"] {
		if slices.Contains(found, c.name) && get(get(b.files[c.file].root, "paths"), url) != nil {
			own = append(own, c.name)
		}
	}
	if len(own) > 0 {
		found = own
	}
	switch {
	case len(found) == 1:
		return ref("parameters", found[0]), nil
	case len(found) > 1:
		return nil, fmt.Errorf("%s: %s all declare {%s}: reference the one it is", markPath, strings.Join(found, ", "), name)
	case !strings.HasSuffix(name, "_id"):
		return nil, fmt.Errorf("%s: no spec declares {%s}, and only an _id is a UUID on its own", markPath, name)
	}
	schema := ref("schemas", "UUID")
	if get(get(components, "schemas"), "UUID") == nil {
		schema = mapping("type", "string", "format", "uuid", "x-go-type", "uuid.UUID", "x-go-type-import", mapping("path", "uuid"))
	}
	what := strings.ReplaceAll(strings.TrimSuffix(name, "_id"), "_", " ")
	return mapping("name", name, "in", "path", "required", true, "description", strings.ToUpper(what[:1])+what[1:]+" ID.", "schema", schema), nil
}

func (b *bundler) expandOperation(op *yaml.Node) error {
	if body := get(op, "requestBody"); marker(body) != "" {
		block, err := b.block(body, "")
		if err != nil {
			return fmt.Errorf("requestBody: %w", err)
		}
		*body = *block
	}
	responses := get(op, "responses")
	for i := 0; responses != nil && i+1 < len(responses.Content); i += 2 {
		status, answer := responses.Content[i], responses.Content[i+1]
		status.Tag, status.Style = "!!str", yaml.SingleQuotedStyle // 201 is a number in YAML, and a text in OpenAPI
		if marker(answer) == "" {
			continue
		}
		block, err := b.block(answer, describe(op, status.Value))
		if err != nil {
			return fmt.Errorf("responses %s: %w", status.Value, err)
		}
		*answer = *block
	}
	return stray(op)
}

// block is what a marker stands for. description is empty for a body.
func (b *bundler) block(n *yaml.Node, description string) (*yaml.Node, error) {
	mark, body := marker(n), description == ""
	if (mark == markBody) != body {
		return nil, misplaced(mark)
	}
	if mark == markEmpty {
		if n.Value != "" {
			return nil, fmt.Errorf("%s takes no type, and has %s", mark, n.Value)
		}
		return mapping("description", description), nil
	}
	if n.Kind != yaml.ScalarNode || n.Value == "" {
		return nil, fmt.Errorf("%s needs the name of a schema, like %s Task", mark, mark)
	}
	if get(get(get(b.root, "components"), "schemas"), n.Value) == nil {
		return nil, fmt.Errorf("%s %s: no spec declares a schema %s", mark, n.Value, n.Value)
	}
	schema := ref("schemas", n.Value)
	switch mark {
	case markList:
		schema = mapping("type", "object", "required", []string{"items"}, "properties", mapping("items", mapping("type", "array", "items", schema)))
	case markBody, markJSON:
	default:
		return nil, misplaced(mark)
	}
	content := mapping("application/json", mapping("schema", schema))
	if body {
		return mapping("required", true, "content", content), nil
	}
	return mapping("description", description, "content", content), nil
}

// describe is an answer's description, which OpenAPI asks for: the
// operation's summary.
func describe(op *yaml.Node, status string) string {
	if s := get(op, "summary"); s != nil && s.Value != "" {
		return s.Value
	}
	code, _ := strconv.Atoi(status)
	if text := http.StatusText(code); text != "" {
		return text
	}
	return "The answer"
}

// marker is a node's own tag, like !json, or "".
func marker(n *yaml.Node) string {
	if n == nil || !strings.HasPrefix(n.Tag, "!") || strings.HasPrefix(n.Tag, "!!") {
		return ""
	}
	return n.Tag
}

// stray refuses a marker left anywhere else in an operation, where it would
// mean nothing.
func stray(n *yaml.Node) error {
	if m := marker(n); m != "" {
		return misplaced(m)
	}
	for _, c := range n.Content {
		err := stray(c)
		if err != nil {
			return err
		}
	}
	return nil
}

func misplaced(mark string) error {
	return fmt.Errorf("%s means nothing here: use %s for parameters, %s for requestBody, and %s, %s or %s for an answer", mark, markPath, markBody, markJSON, markList, markEmpty)
}
