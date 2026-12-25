// Package gomodel writes the schemas of a Backend's spec from its Go types,
// so a type is written once. A schema that only names one is a stub:
//
//	components:
//	  schemas:
//	    Project: { x-go-type: models.Project }
//
// Fill completes it from the struct: the fields and their JSON names, the
// rules of their validate tags, their example tags, and what their comments
// say to clients:
//
//	// @ An IdentityX workspace.     the description, on a type or a field
//	// @type []string                the JSON type, when Go's doesn't tell it
//	// @format password              a hint no validate rule gives
//
// A string or number type with a Rules method (kit/validator.Ruled) brings its
// own rules, and so do the ones of kit/values.
//
// Any other comment stays in Go, and so does a field with json:"-".
package gomodel

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// Models are the types of a Backend's models package.
type Models struct {
	fset  *token.FileSet
	types map[string]*model
}

type model struct {
	spec   *ast.TypeSpec
	doc    *ast.CommentGroup
	values []string // an enum's, in the order of its constants
	rules  string   // what its Rules method returns
}

// Read parses the package in dir. A dir with no Go files has no types.
func Read(dir string) (*Models, error) {
	m := &Models{fset: token.NewFileSet(), types: map[string]*model{}}
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	values, rules := map[string][]string{}, map[string]string{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(m.fset, f, nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		for _, d := range file.Decls {
			switch d := d.(type) {
			case *ast.GenDecl:
				m.read(d, values)
			case *ast.FuncDecl:
				err := m.rulesOf(d, rules)
				if err != nil {
					return nil, err
				}
			}
		}
	}
	for name, v := range values {
		if t := m.types[name]; t != nil {
			t.values = v
		}
	}
	for name, r := range rules {
		if t := m.types[name]; t != nil {
			t.rules = r
		}
	}
	return m, nil
}

// rulesOf keeps what a type's Rules method returns, by the type's name.
func (m *Models) rulesOf(d *ast.FuncDecl, rules map[string]string) error {
	if d.Recv == nil || d.Name.Name != "Rules" || d.Body == nil {
		return nil
	}
	id, ok := d.Recv.List[0].Type.(*ast.Ident)
	if !ok {
		return fmt.Errorf("%s: declare Rules on the type, not on a pointer to it", m.at(d))
	}
	if len(d.Body.List) == 1 {
		if ret, ok := d.Body.List[0].(*ast.ReturnStmt); ok && len(ret.Results) == 1 {
			if lit, ok := ret.Results[0].(*ast.BasicLit); ok {
				rules[id.Name], _ = strconv.Unquote(lit.Value) // the parser took it
				return nil
			}
		}
	}
	return fmt.Errorf("%s: Rules of %s must only return a text, like return \"min=2\": ts reads it without running it", m.at(d), id.Name)
}

func (m *Models) read(d *ast.GenDecl, values map[string][]string) {
	for _, s := range d.Specs {
		switch s := s.(type) {
		case *ast.TypeSpec:
			doc := s.Doc
			if doc == nil {
				doc = d.Doc
			}
			m.types[s.Name.Name] = &model{spec: s, doc: doc}
		case *ast.ValueSpec:
			t, ok := s.Type.(*ast.Ident)
			if d.Tok != token.CONST || !ok || len(s.Values) != 1 {
				continue
			}
			if lit, ok := s.Values[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				v, _ := strconv.Unquote(lit.Value) // the parser took it
				values[t.Name] = append(values[t.Name], v)
			}
		}
	}
}

// at is where a node is, for an error.
func (m *Models) at(n ast.Node) string {
	p := m.fset.Position(n.Pos())
	return fmt.Sprintf("models/%s:%d", filepath.Base(p.Filename), p.Line)
}

// tagOf is a field's tag.
func tagOf(f *ast.Field) reflect.StructTag {
	if f.Tag == nil {
		return ""
	}
	raw, _ := strconv.Unquote(f.Tag.Value) // the parser took it
	return reflect.StructTag(raw)
}

// doc is what a comment says to clients.
type doc struct {
	text                 string
	example, typ, format string
}

// jsonTypes are what // @type takes, on its own or as a list's items ([]string).
var jsonTypes = []string{"string", "integer", "number", "boolean", "object", "any"}

func (m *Models) doc(c *ast.CommentGroup) (doc, error) {
	var d doc
	if c == nil {
		return d, nil
	}
	var text []string
	for _, l := range c.List {
		line, ok := strings.CutPrefix(l.Text, "// @")
		if !ok {
			continue
		}
		if line == "" || line[0] == ' ' {
			text = append(text, strings.TrimPrefix(line, " "))
			continue
		}
		key, arg, _ := strings.Cut(line, " ")
		// example is the old way to write the example tag. ts contract still reads it
		// in older revisions.
		into := map[string]*string{"example": &d.example, "type": &d.typ, "format": &d.format}[key]
		switch {
		case into == nil:
			return d, fmt.Errorf("%s: // @%s means nothing: use @type or @format, an example:\"...\" tag, or \"// @ text\" for what clients read (a rule goes in the validate tag)", m.at(l), key)
		case arg == "":
			return d, fmt.Errorf("%s: // @%s needs a value", m.at(l), key)
		case key == "type" && !slices.Contains(jsonTypes, strings.TrimPrefix(arg, "[]")):
			return d, fmt.Errorf("%s: // @type %s: use one of %s, or a list of one ([]string)", m.at(l), arg, strings.Join(jsonTypes, ", "))
		}
		*into = arg
	}
	d.text = strings.TrimSpace(strings.Join(text, "\n"))
	return d, nil
}
