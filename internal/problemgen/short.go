package problemgen

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// The markers are the short form of an operation's body and answers. Each
// stands for one OpenAPI block, about the schema it names:
//
//	requestBody: !body CreateTaskInput
//	responses:
//	  200: !list Task    { "items": [...] }
//	  201: !json Task
//	  204: !empty
//
// A route that needs anything else writes the block itself.
const (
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
		for j := 0; j < len(item.Content); j += 2 {
			method, op := item.Content[j].Value, item.Content[j+1]
			if !slices.Contains(methods, method) {
				continue
			}
			err := b.expandOperation(op)
			if err != nil {
				problems = append(problems, fmt.Errorf("%s %s: %w", strings.ToUpper(method), paths.Content[i].Value, err))
			}
		}
	}
	return errors.Join(problems...)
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
	return fmt.Errorf("%s means nothing here: use %s for requestBody, and %s, %s or %s for an answer", mark, markBody, markJSON, markList, markEmpty)
}
