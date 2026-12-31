package gomodel

import (
	"errors"
	"fmt"
	"go/ast"
	"go/types"
	"slices"
	"strings"

	kittypes "github.com/TrieOH/ts/kit/types"

	"go.yaml.in/yaml/v3"
)

const refPrefix = "#/components/schemas/"

type filler struct {
	*Models

	schemas *yaml.Node
	byType  map[string]string // a type's schema
	request map[string]bool   // the schemas a request sends
	patch   bool              // whether the schema being written is a PATCH's body
	inside  []string          // the types being written, to catch one inside itself
}

// Fill completes every stub among a spec's schemas, for the Backend whose
// module it is. requests are the schemas its operations take as a body, and
// patches the ones a PATCH takes.
func Fill(m *Models, schemas *yaml.Node, module string, requests, patches []string) error {
	f := &filler{Models: m, schemas: schemas, byType: map[string]string{}, request: map[string]bool{}}
	for name, s := range pairs(schemas) {
		t, ok := strings.CutPrefix(text(s, "x-go-type"), "models.")
		if ok && (f.byType[t] == "" || t == name) {
			f.byType[t] = name
		}
	}
	for _, r := range requests {
		f.sent(r)
	}
	var problems []error
	for i := 0; i < len(schemas.Content); i += 2 {
		name := schemas.Content[i].Value
		t := stub(schemas.Content[i+1])
		if t == "" {
			continue
		}
		f.patch = slices.Contains(patches, name)
		s, err := f.model(t, nil, f.request[name])
		if err != nil {
			problems = append(problems, fmt.Errorf("schema %s: %w", name, err))
			continue
		}
		s.put("x-go-type", "models."+t)
		s.put("x-go-type-import", dict("path", module+"/models"))
		schemas.Content[i+1] = s.Node
	}
	return errors.Join(problems...)
}

// stub is the models type a schema names without saying anything else, or "".
func stub(s *yaml.Node) string {
	if len(s.Content) != 2 {
		return ""
	}
	t, ok := strings.CutPrefix(text(s, "x-go-type"), "models.")
	if !ok {
		return ""
	}
	return t
}

// sent marks a schema as part of a request, with those it refers to: there, a
// field is required when the request must have it, and in a response when it's
// always there. A type in both follows the request.
func (f *filler) sent(name string) {
	if f.request[name] {
		return
	}
	f.request[name] = true
	s := find(f.schemas, name)
	if s == nil {
		return
	}
	if t := stub(s); t != "" {
		filled, err := f.model(t, nil, true)
		if err != nil {
			return // Fill reports it
		}
		s = filled.Node
	}
	f.refs(s)
}

func (f *filler) refs(n *yaml.Node) {
	if name, ok := strings.CutPrefix(text(n, "$ref"), refPrefix); ok {
		f.sent(name)
	}
	for _, c := range n.Content {
		f.refs(c)
	}
}

// args are what a generic type's parameters stand for: Page[Intent].
type args map[string]ast.Expr

// model is the schema of a models type.
func (f *filler) model(name string, a args, request bool) (schema, error) {
	t := f.types[name]
	if t == nil {
		return schema{}, fmt.Errorf("models has no type %s", name)
	}
	if slices.Contains(f.inside, name) {
		return schema{}, fmt.Errorf("%s: %s is inside itself: give it a schema of its own", f.at(t.spec), name)
	}
	f.inside = append(f.inside, name)
	defer func() { f.inside = f.inside[:len(f.inside)-1] }()

	d, err := f.doc(t.doc)
	if err != nil {
		return schema{}, err
	}
	var s schema
	if d.typ != "" {
		s = jsonType(d.typ)
	} else {
		s, err = f.expr(t.spec.Type, a, request)
		if err != nil {
			return schema{}, err
		}
	}
	if len(t.values) > 0 {
		s.put("enum", t.values)
	}
	f.rules(s, t.rules)
	d.apply(s)
	return s, nil
}

// fields adds a struct's fields to s.
func (f *filler) fields(s schema, st *ast.StructType, a args, request bool) error {
	for _, field := range st.Fields.List {
		tag := tagOf(field)
		name, opts, _ := strings.Cut(tag.Get("json"), ",")
		switch {
		case name == "-":
			continue
		case name == "" && len(field.Names) == 0:
			err := f.embedded(s, field.Type, a, request)
			if err != nil {
				return err
			}
			continue
		case name == "" && !field.Names[0].IsExported():
			continue
		case name == "":
			return fmt.Errorf("%s: %s has no JSON name: add json:\"name\", or json:\"-\" to keep it out of the API", f.at(field), field.Names[0].Name)
		}
		p, err := f.field(field, tag.Get("validate"), a, request)
		if err != nil {
			return err
		}
		omit := slices.Contains(strings.Split(opts, ","), "omitempty") || slices.Contains(strings.Split(opts, ","), "omitzero")
		if !omit && f.takesNull(p, request) {
			p.schema = p.orNull()
		}
		s.sub("properties").put(name, p.Node)
		required := !omit
		if request {
			required = p.required || !omit && !p.null && !p.optional
		}
		if required {
			s.require(name)
		}
	}
	return nil
}

// property is a field's schema, and what its type and tag say about leaving
// it out.
type property struct {
	schema

	null     bool // a pointer, or a patch.Field
	clears   bool // a patch.Field
	required bool // the tag refuses a request without it
	optional bool // the tag lets it be empty
}

// takesNull is whether null means something in p. A request's required refuses
// it. In a PATCH, null in a plain pointer looks like a field left out: only a
// patch.Field takes it.
func (f *filler) takesNull(p property, request bool) bool {
	ignored := f.patch && len(f.inside) == 1 && !p.clears
	return p.null && !ignored && (!request || !p.required)
}

func (f *filler) field(field *ast.Field, validate string, a args, request bool) (property, error) {
	d, err := f.doc(field.Doc)
	if err != nil {
		return property{}, err
	}
	if example := tagOf(field).Get("example"); example != "" {
		d.example = example
	}
	t, null, clears := field.Type, false, false
	if star, ok := t.(*ast.StarExpr); ok {
		t, null = star.X, true
	} else if ix, ok := t.(*ast.IndexExpr); ok && types.ExprString(ix.X) == "patch.Field" {
		t, null, clears = ix.Index, true, true
	}
	p := property{null: null, clears: clears}
	if d.typ != "" {
		p.schema = jsonType(d.typ)
	} else {
		p.schema, err = f.expr(t, a, request)
		if err != nil {
			return p, err
		}
	}
	p.required, p.optional = f.rules(p.schema, validate)
	if request && p.required && !null && text(p.Node, "type") == "string" && p.get("minLength") == nil && p.get("enum") == nil && p.get("format") == nil {
		p.put("minLength", 1) // required refuses ""
	}
	d.apply(p.schema)
	return p, nil
}

// embedded adds the fields of a type embedded in a struct.
func (f *filler) embedded(s schema, t ast.Expr, a args, request bool) error {
	name, inner := f.instance(t, a)
	m := f.types[name]
	if m == nil {
		return fmt.Errorf("%s: %s is embedded, and isn't in models", f.at(t), types.ExprString(t))
	}
	st, ok := m.spec.Type.(*ast.StructType)
	if !ok {
		return fmt.Errorf("%s: %s is embedded, and isn't a struct", f.at(t), name)
	}
	return f.fields(s, st, inner, request)
}

// instance is the name of a models type, and what its parameters stand for.
func (f *filler) instance(t ast.Expr, a args) (string, args) {
	switch t := t.(type) {
	case *ast.StarExpr:
		return f.instance(t.X, a)
	case *ast.Ident:
		return t.Name, nil
	case *ast.IndexExpr:
		name, _ := f.instance(t.X, a)
		m := f.types[name]
		if m == nil || m.spec.TypeParams == nil {
			return "", nil
		}
		arg := t.Index
		if id, ok := arg.(*ast.Ident); ok && a[id.Name] != nil {
			arg = a[id.Name]
		}
		return name, args{m.spec.TypeParams.List[0].Names[0].Name: arg}
	}
	return "", nil
}

// known are the types whose JSON everybody agrees on.
var known = map[string]*yaml.Node{
	"string":          dict("type", "string"),
	"bool":            dict("type", "boolean"),
	"int":             dict("type", "integer"),
	"int32":           dict("type", "integer", "format", "int32"),
	"int64":           dict("type", "integer", "format", "int64"),
	"float64":         dict("type", "number", "format", "double"),
	"uuid.UUID":       dict("type", "string", "format", "uuid"),
	"time.Time":       dict("type", "string", "format", "date-time"),
	"[]byte":          dict("type", "string", "format", "byte"),
	"any":             dict(),
	"json.RawMessage": dict("type", "object", "additionalProperties", true),
}

// shared are the rules of the types every Backend has. All are texts.
var shared = map[string]string{
	"types.Email":     kittypes.Email("").Rules(),
	"types.URL":       kittypes.URL("").Rules(),
	"types.Image":     kittypes.Image("").Rules(),
	"types.Password":  kittypes.Password("").Rules(),
	"types.Slug":      kittypes.Slug("").Rules(),
	"types.PlainText": kittypes.PlainText("").Rules(),
}

func (f *filler) expr(t ast.Expr, a args, request bool) (schema, error) {
	if rules, ok := shared[types.ExprString(t)]; ok {
		s := jsonType("string")
		f.rules(s, rules)
		return s, nil
	}
	if k := known[types.ExprString(t)]; k != nil {
		return clone(k), nil
	}
	switch t := t.(type) {
	case *ast.StarExpr:
		s, err := f.expr(t.X, a, request)
		if err != nil {
			return s, err
		}
		return s.orNull(), nil
	case *ast.Ident:
		if arg := a[t.Name]; arg != nil {
			return f.expr(arg, nil, request)
		}
		if s := f.byType[t.Name]; s != "" {
			return schema{dict("$ref", refPrefix+s)}, nil
		}
		s, err := f.model(t.Name, nil, request)
		if err != nil {
			return s, fmt.Errorf("%s: %w", f.at(t), err)
		}
		return s, nil
	case *ast.IndexExpr:
		name, inner := f.instance(t, a)
		return f.model(name, inner, request)
	case *ast.ArrayType:
		items, err := f.expr(t.Elt, a, request)
		return schema{dict("type", "array", "items", items.Node)}, err
	case *ast.MapType:
		value, err := f.expr(t.Value, a, request)
		if err == nil && len(value.Content) == 0 {
			return schema{dict("type", "object", "additionalProperties", true)}, nil
		}
		return schema{dict("type", "object", "additionalProperties", value.Node)}, err
	case *ast.StructType:
		s := schema{dict("type", "object")}
		return s, f.fields(s, t, a, request)
	}
	return schema{}, fmt.Errorf("%s: what %s is in JSON isn't known: say it with // @type", f.at(t), types.ExprString(t))
}
