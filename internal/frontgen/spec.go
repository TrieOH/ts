package frontgen

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"
)

// operation is what a query needs of one operation of the spec.
type operation struct {
	id, method, summary string
	// feature is its first tag. A write refreshes the reads of its feature.
	feature string
	path    []param
	// query is whether it takes query parameters, and queryRequired whether
	// one of them has to be there.
	query, queryRequired bool
	// body is the client's name of the type it is sent, if any.
	body         string
	bodyRequired bool
	// items is whether it answers a list and nothing else.
	items bool
	// public is whether it takes no caller.
	public bool
}

type param struct{ name, typ string }

type schema struct {
	Ref        string             `yaml:"$ref"`
	Type       any                `yaml:"type"`
	Enum       []string           `yaml:"enum"`
	Properties map[string]*schema `yaml:"properties"`
}

type specParam struct {
	Ref      string  `yaml:"$ref"`
	Name     string  `yaml:"name"`
	In       string  `yaml:"in"`
	Required bool    `yaml:"required"`
	Schema   *schema `yaml:"schema"`
}

type content map[string]struct {
	Schema *schema `yaml:"schema"`
}

type response struct {
	Ref     string  `yaml:"$ref"`
	Content content `yaml:"content"`
}

type requestBody struct {
	Ref      string  `yaml:"$ref"`
	Required bool    `yaml:"required"`
	Content  content `yaml:"content"`
}

type specOp struct {
	OperationID string              `yaml:"operationId"`
	Summary     string              `yaml:"summary"`
	Tags        []string            `yaml:"tags"`
	Security    *[]map[string]any   `yaml:"security"`
	Parameters  []specParam         `yaml:"parameters"`
	Body        *requestBody        `yaml:"requestBody"`
	Responses   map[string]response `yaml:"responses"`
}

type spec struct {
	Security   []map[string]any                `yaml:"security"`
	Paths      map[string]map[string]yaml.Node `yaml:"paths"`
	Components struct {
		Schemas       map[string]*schema     `yaml:"schemas"`
		Parameters    map[string]specParam   `yaml:"parameters"`
		Responses     map[string]response    `yaml:"responses"`
		RequestBodies map[string]requestBody `yaml:"requestBodies"`
	} `yaml:"components"`
}

// systemTag is the tag of the routes every Backend has, like /health, which
// no screen reads.
const systemTag = "system"

var pathParam = regexp.MustCompile(`\{([^}]+)\}`)

// readOperations reads the operations of a bundled spec, by feature and name.
func readOperations(raw []byte) ([]operation, error) {
	var s spec
	err := yaml.Unmarshal(raw, &s)
	if err != nil {
		return nil, err
	}
	var out []operation
	for route, item := range s.Paths {
		var shared []specParam
		if node, ok := item["parameters"]; ok {
			err = node.Decode(&shared)
			if err != nil {
				return nil, fmt.Errorf("%s: parameters: %w", route, err)
			}
		}
		for method, node := range item {
			if !slices.Contains([]string{"get", "post", "put", "patch", "delete"}, method) {
				continue
			}
			var o specOp
			err = node.Decode(&o)
			if err != nil {
				return nil, fmt.Errorf("%s %s: %w", strings.ToUpper(method), route, err)
			}
			if o.OperationID == "" || len(o.Tags) == 0 || o.Tags[0] == systemTag {
				continue
			}
			o.Parameters = append(shared, o.Parameters...)
			out = append(out, s.operation(route, method, o))
		}
	}
	slices.SortFunc(out, func(a, b operation) int {
		return cmp.Or(strings.Compare(a.feature, b.feature), strings.Compare(a.id, b.id))
	})
	return out, nil
}

func (s *spec) operation(route, method string, o specOp) operation {
	op := operation{
		id: o.OperationID, method: method, summary: strings.Join(strings.Fields(o.Summary), " "),
		feature: o.Tags[0], public: len(s.Security) == 0,
	}
	if o.Security != nil {
		op.public = len(*o.Security) == 0
	}
	types := map[string]string{}
	for _, p := range o.Parameters {
		if p.Ref != "" {
			p = s.Components.Parameters[refName(p.Ref)]
		}
		switch p.In {
		case "path":
			types[p.Name] = s.paramType(p.Schema)
		case "query":
			op.query = true
			op.queryRequired = op.queryRequired || p.Required
		}
	}
	// The client takes them in the order of the URL.
	for _, m := range pathParam.FindAllStringSubmatch(route, -1) {
		op.path = append(op.path, param{name: camel(m[1]), typ: cmp.Or(types[m[1]], "string")})
	}
	if o.Body != nil {
		body := *o.Body
		if body.Ref != "" {
			body = s.Components.RequestBodies[refName(body.Ref)]
		}
		op.bodyRequired = body.Required
		if json, ok := body.Content["application/json"]; ok && json.Schema != nil {
			op.body = pascal(op.id) + "Body"
			if json.Schema.Ref != "" {
				op.body = pascal(refName(json.Schema.Ref))
			}
		}
	}
	for _, code := range []string{"200", "201", "202"} {
		r, ok := o.Responses[code]
		if !ok {
			continue
		}
		if r.Ref != "" {
			r = s.Components.Responses[refName(r.Ref)]
		}
		answer := s.resolve(r.Content["application/json"].Schema)
		op.items = answer != nil && len(answer.Properties) == 1 && answer.Properties["items"] != nil
		break
	}
	return op
}

// paramType is the TypeScript type of a path parameter.
func (s *spec) paramType(sc *schema) string {
	sc = s.resolve(sc)
	if sc != nil && len(sc.Enum) > 0 {
		values := make([]string, 0, len(sc.Enum))
		for _, v := range sc.Enum {
			values = append(values, strconv.Quote(v))
		}
		return strings.Join(values, " | ")
	}
	if sc != nil && (sc.Type == "integer" || sc.Type == "number") {
		return "number"
	}
	return "string"
}

func (s *spec) resolve(sc *schema) *schema {
	for i := 0; sc != nil && sc.Ref != "" && i < 10; i++ {
		sc = s.Components.Schemas[refName(sc.Ref)]
	}
	return sc
}

func refName(ref string) string { return ref[strings.LastIndex(ref, "/")+1:] }

// camel is the client's name of a parameter: event_id gives eventId.
func camel(s string) string {
	words := strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for i := 1; i < len(words); i++ {
		words[i] = pascal(words[i])
	}
	return strings.Join(words, "")
}

// pascal is the client's name of a type.
func pascal(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
