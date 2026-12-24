package sqlcplugin

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
)

// source is what the generator needs of a Go package: its structs, its
// string types, and for sqlc's package the methods of Queries.
type source struct {
	structs map[string][]field
	strings map[string]bool // types whose underlying type is string
	derives map[string]bool // types with a Derive method
	methods map[string]method
	queries map[string]string // query -> the constant that holds its SQL
	imports map[string]string // package name -> path
}

// field is a struct's field. typ is its type as written from outside the
// package: models.Role, *uuid.UUID.
type field struct {
	name, typ string
	column    string // the column it holds, "" when its name says
	embedded  bool
	optional  bool // a row may lack it
}

type method struct {
	params  []field // after the context
	results []string
}

// optionalTag marks a model's field that not every row has. A field whose
// column has another name says so too: db:"name", db:"name,optional".
const optionalTag = ",optional"

// deriveMethod is the method of a model that fills the fields no column
// holds, from the ones that do: func (t *Todo) Derive(). The generated DB
// calls it on every row it maps.
const deriveMethod = "Derive"

// readSource parses the package in dir, whose types others write as
// name.Type; an empty name leaves them as they are.
func readSource(dir, name string) (*source, error) {
	s := &source{structs: map[string][]field{}, strings: map[string]bool{}, derives: map[string]bool{}, methods: map[string]method{}, queries: map[string]string{}, imports: map[string]string{}}
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.SkipObjectResolution)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		s.read(file, name)
	}
	return s, nil
}

// read adds a file of the package to s.
func (s *source) read(file *ast.File, name string) {
	for _, imp := range file.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		local := path[strings.LastIndex(path, "/")+1:]
		if imp.Name != nil {
			local = imp.Name.Name
		} else if strings.HasPrefix(local, "v") && strings.Trim(local[1:], "0123456789") == "" {
			local = filepath.Base(filepath.Dir(path))
		}
		s.imports[local] = path
	}
	for _, d := range file.Decls {
		switch d := d.(type) {
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch spec := spec.(type) {
				case *ast.ValueSpec:
					s.constant(d, spec)
				case *ast.TypeSpec:
					s.typ(spec, name)
				}
			}
		case *ast.FuncDecl:
			if d.Recv != nil {
				s.method(d, name)
			}
		}
	}
}

// constant is a query's SQL, if it is one of sqlc's constants.
func (s *source) constant(d *ast.GenDecl, spec *ast.ValueSpec) {
	if d.Tok != token.CONST || len(spec.Values) != 1 {
		return
	}
	lit, ok := spec.Values[0].(*ast.BasicLit)
	if !ok {
		return
	}
	if m := queryName.FindStringSubmatch(lit.Value); m != nil {
		s.queries[m[1]] = spec.Names[0].Name
	}
}

func (s *source) typ(spec *ast.TypeSpec, name string) {
	if id, ok := spec.Type.(*ast.Ident); ok && id.Name == "string" {
		s.strings[spec.Name.Name] = true
	}
	if st, ok := spec.Type.(*ast.StructType); ok && spec.TypeParams == nil {
		s.structs[spec.Name.Name] = fields(st.Fields, name)
	}
}

func (s *source) method(d *ast.FuncDecl, name string) {
	recv := typeString(d.Recv.List[0].Type, "")
	if d.Name.Name == deriveMethod && len(d.Type.Params.List) == 0 && d.Type.Results == nil {
		s.derives[strings.TrimPrefix(recv, "*")] = true
	}
	if recv != "*Queries" || !d.Name.IsExported() {
		return
	}
	m := method{params: fields(d.Type.Params, name)[1:]}
	for _, r := range fields(d.Type.Results, name) {
		m.results = append(m.results, r.typ)
	}
	s.methods[d.Name.Name] = m
}

// queryName finds the query a constant of sqlc's holds.
var queryName = regexp.MustCompile("^`-- name: (\\w+) ")

func fields(list *ast.FieldList, pkg string) []field {
	var out []field
	for _, f := range list.List {
		typ := typeString(f.Type, pkg)
		optional, column := false, ""
		if f.Tag != nil {
			tag, _ := strconv.Unquote(f.Tag.Value)
			column, optional = strings.CutSuffix(reflect.StructTag(tag).Get("db"), optionalTag)
			if pkg == "" {
				column = reflect.StructTag(tag).Get("json") // sqlc's: the column's name
			}
		}
		if len(f.Names) == 0 {
			out = append(out, field{name: typ[strings.LastIndexAny(typ, ".*")+1:], typ: typ, embedded: true, optional: optional})
		}
		for _, n := range f.Names {
			out = append(out, field{name: n.Name, typ: typ, optional: optional, column: column})
		}
	}
	return out
}

// typeString writes a type, with the package's own exported types as
// pkg.Type.
func typeString(e ast.Expr, pkg string) string {
	switch t := e.(type) {
	case *ast.Ident:
		if pkg != "" && t.IsExported() {
			return pkg + "." + t.Name
		}
		return t.Name
	case *ast.SelectorExpr:
		return typeString(t.X, "") + "." + t.Sel.Name
	case *ast.StarExpr:
		return "*" + typeString(t.X, pkg)
	case *ast.ArrayType:
		size := ""
		if lit, ok := t.Len.(*ast.BasicLit); ok {
			size = lit.Value
		}
		return "[" + size + "]" + typeString(t.Elt, pkg)
	case *ast.MapType:
		return "map[" + typeString(t.Key, pkg) + "]" + typeString(t.Value, pkg)
	case *ast.InterfaceType:
		return "any"
	}
	return fmt.Sprintf("%T", e) // matches no other type, so a field of it is reported
}
