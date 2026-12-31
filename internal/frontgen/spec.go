package frontgen

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v3"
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
	// problems are the names of the errors it can answer.
	problems []string
	// fields are those of its body.
	fields []field
	// answersID is whether what it answers has an id.
	answersID bool
}

type param struct{ name, typ string }

type schema struct {
	Ref        string             `yaml:"$ref"`
	Type       any                `yaml:"type"`
	Enum       []any              `yaml:"enum"`
	Properties map[string]*schema `yaml:"properties"`
	Required   []string           `yaml:"required"`
	Items      *schema            `yaml:"items"`
	OneOf      []*schema          `yaml:"oneOf"`
	Format     string             `yaml:"format"`
	Pattern    string             `yaml:"pattern"`
	MinLength  *float64           `yaml:"minLength"`
	MaxLength  *float64           `yaml:"maxLength"`
	Minimum    *float64           `yaml:"minimum"`
	Maximum    *float64           `yaml:"maximum"`
	MinItems   *float64           `yaml:"minItems"`
	MaxItems   *float64           `yaml:"maxItems"`
	Problem    *struct {
		Slug        string `yaml:"slug"`
		Status      int    `yaml:"status"`
		Description string `yaml:"description"`
	} `yaml:"x-problem"`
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
	Problems    []string            `yaml:"x-problems"`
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

// readSpec reads the operations of a bundled spec, by feature and name, and
// the problems it declares.
func readSpec(raw []byte) ([]operation, []problem, error) {
	var s spec
	err := yaml.Unmarshal(raw, &s)
	if err != nil {
		return nil, nil, err
	}
	var out []operation
	for route, item := range s.Paths {
		var shared []specParam
		if node, ok := item["parameters"]; ok {
			err = node.Decode(&shared)
			if err != nil {
				return nil, nil, fmt.Errorf("%s: parameters: %w", route, err)
			}
		}
		for method, node := range item {
			if !slices.Contains([]string{"get", "post", "put", "patch", "delete"}, method) {
				continue
			}
			var o specOp
			err = node.Decode(&o)
			if err != nil {
				return nil, nil, fmt.Errorf("%s %s: %w", strings.ToUpper(method), route, err)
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
	var problems []problem
	for _, sc := range s.Components.Schemas {
		if sc.Problem != nil {
			problems = append(problems, problem{slug: sc.Problem.Slug, status: sc.Problem.Status, about: sc.Problem.Description})
		}
	}
	slices.SortFunc(problems, func(a, b problem) int { return strings.Compare(a.slug, b.slug) })
	return out, problems, nil
}

func (s *spec) operation(route, method string, o specOp) operation {
	op := operation{
		id: o.OperationID, method: method, summary: strings.Join(strings.Fields(o.Summary), " "),
		feature: o.Tags[0], public: len(s.Security) == 0, problems: o.Problems,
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
			op.fields = s.fields(json.Schema)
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
		op.answersID = answer != nil && answer.Properties["id"] != nil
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
			if text, ok := v.(string); ok {
				values = append(values, strconv.Quote(text))
				continue
			}
			values = append(values, fmt.Sprint(v))
		}
		return strings.Join(values, " | ")
	}
	if sc != nil && (sc.Type == "integer" || sc.Type == "number") {
		return "number"
	}
	return "string"
}

// fields are the fields of a body, by name.
func (s *spec) fields(body *schema) []field {
	body = s.resolve(body)
	if body == nil {
		return nil
	}
	out := make([]field, 0, len(body.Properties))
	for name, r := range s.inner(body, []*schema{body}) {
		out = append(out, field{name: name, rule: r})
	}
	slices.SortFunc(out, func(a, b field) int { return strings.Compare(a.name, b.name) })
	return out
}

// inner are the rules of an object's fields. in are the objects it is inside
// of, itself included.
func (s *spec) inner(of *schema, in []*schema) map[string]rule {
	out := make(map[string]rule, len(of.Properties))
	for name, sc := range of.Properties {
		r := s.rule(sc, in)
		r.Required = slices.Contains(of.Required, name)
		r.Raw = r.Format == "password" || strings.Contains(name, "password")
		out[name] = r
	}
	return out
}

// rule is what a field takes. Only the API checks an object whose fields the
// spec doesn't give, or one inside of itself.
func (s *spec) rule(sc *schema, in []*schema) rule {
	r := rule{Type: "other"}
	sc = s.resolve(sc)
	if sc != nil && len(sc.OneOf) > 0 {
		// A type of its own that can be null.
		rest := slices.DeleteFunc(slices.Clone(sc.OneOf), func(o *schema) bool { return o.Type == "null" })
		if len(rest) != 1 {
			return r
		}
		r = s.rule(rest[0], in)
		r.Nullable = r.Nullable || len(rest) < len(sc.OneOf)
		return r
	}
	if sc == nil {
		return r
	}
	types, _ := sc.Type.([]any)
	if name, ok := sc.Type.(string); ok {
		types = []any{name}
	}
	r.Nullable = slices.Contains(types, any("null"))
	r.Values = slices.DeleteFunc(slices.Clone(sc.Enum), func(v any) bool { return v == nil })
	switch {
	case slices.Contains(types, any("string")):
		r.Type, r.Min, r.Max, r.Format, r.Pattern = "string", sc.MinLength, sc.MaxLength, sc.Format, sc.Pattern
	case slices.Contains(types, any("integer")), slices.Contains(types, any("number")):
		r.Type, r.Min, r.Max = "number", sc.Minimum, sc.Maximum
		r.Integer = slices.Contains(types, any("integer"))
	case slices.Contains(types, any("boolean")):
		r.Type = "boolean"
	case slices.Contains(types, any("array")):
		r.Type, r.Min, r.Max = "list", sc.MinItems, sc.MaxItems
		if item := s.rule(sc.Items, in); item.Type != "other" {
			item.Required = true
			r.Items = &item
		}
	case len(sc.Properties) > 0 && !slices.Contains(in, sc):
		r.Type, r.Fields = "object", s.inner(sc, append(slices.Clone(in), sc))
	}
	return r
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
