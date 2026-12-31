package scaffold

import (
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/TrieOH/ts/internal/edits"
	"github.com/TrieOH/ts/internal/layout"
)

// Enum is a string enum schema in a feature's spec.yml with no Go type
// bound: in Go it's a plain string, so its values would be checked by hand.
type Enum struct {
	Feature string
	Name    string // the schema's name, which the Go type takes
	Values  []string
	// Description is the schema's.
	Description string
}

// UnboundEnums are the component schemas of every feature's spec.yml that
// are a string enum without an x-go-type.
func UnboundEnums(root string) ([]Enum, error) {
	specs, err := filepath.Glob(filepath.Join(root, layout.FeaturesDir, "*", layout.FeatureSpec))
	if err != nil {
		return nil, err
	}
	var out []Enum
	for _, path := range specs {
		f, err := readYAML(path)
		if err != nil {
			return nil, err
		}
		feature := filepath.Base(filepath.Dir(path))
		components, _ := child(f.root, "components")
		schemas, _ := child(components, "schemas")
		if schemas == nil || schemas.Kind != yaml.MappingNode {
			continue
		}
		for i := 0; i+1 < len(schemas.Content); i += 2 {
			if e, ok := unboundEnum(schemas.Content[i].Value, schemas.Content[i+1]); ok {
				e.Feature = feature
				out = append(out, e)
			}
		}
	}
	return out, nil
}

func unboundEnum(name string, s *yaml.Node) (Enum, bool) {
	typ, _ := child(s, "type")
	enum, _ := child(s, "enum")
	goType, _ := child(s, "x-go-type")
	if typ == nil || typ.Value != "string" || enum == nil || enum.Kind != yaml.SequenceNode || goType != nil {
		return Enum{}, false
	}
	e := Enum{Name: name}
	for _, v := range enum.Content {
		e.Values = append(e.Values, v.Value)
	}
	return e, len(e.Values) > 0
}

// BindEnums is the edits that give each enum a Go type: the type, its
// constants and Valid in models/<feature>.go, and the x-go-type binding in
// its spec.yml. The schema of a new type is written from it, so only the
// binding stays; that of a type models already had keeps its values. Request
// validation then refuses any other value before the
// operation runs. It writes nothing: ts gen --fix shows the diff first.
//
// prior are edits already proposed (ts gen --fix's x-problems fixes): a file
// in them is edited from its proposed content, and comes back with both.
func BindEnums(root string, enums []Enum, prior []edits.File) ([]edits.File, error) {
	module, err := layout.Module(root)
	if err != nil {
		return nil, err
	}
	files := map[string]*edits.File{}
	var order []string
	for _, f := range prior {
		files[f.Path] = &f
		order = append(order, f.Path)
	}
	get := func(path string) (*edits.File, error) {
		if f, ok := files[path]; ok {
			return f, nil
		}
		raw, err := os.ReadFile(path) //nolint:gosec // the backend's own files
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		f := &edits.File{Path: path, Old: raw, New: raw}
		files[path] = f
		order = append(order, path)
		return f, nil
	}
	modelsDir := filepath.Join(root, "models")
	existingTypes, err := scanModelTypes(modelsDir, files)
	if err != nil {
		return nil, err
	}
	for _, e := range enums {
		spec, err := get(filepath.Join(root, layout.FeaturesDir, e.Feature, layout.FeatureSpec))
		if err != nil {
			return nil, err
		}
		e.Description, err = bindEnumSpec(spec, e, module, existingTypes[e.Name].file == "")
		if err != nil {
			return nil, err
		}
		targetPath, addition := enumModelAddition(modelsDir, e, existingTypes[e.Name])
		if len(addition) == 0 {
			continue
		}
		models, err := get(targetPath)
		if err != nil {
			return nil, err
		}
		src := models.New
		if len(src) == 0 {
			src = []byte("package models\n")
		}
		out, err := format.Source(append(append(slices.Clone(src), '\n'), addition...))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", models.Path, err)
		}
		models.New = out
		existingTypes[e.Name] = existingModelType{file: targetPath, hasValid: true, hasValues: true}
	}
	result := make([]edits.File, 0, len(order))
	for _, p := range order {
		result = append(result, *files[p])
	}
	return result, nil
}

// bindEnumSpec binds e's schema and returns its description. fromGo leaves
// only the binding.
func bindEnumSpec(spec *edits.File, e Enum, module string, fromGo bool) (string, error) {
	y, err := parseYAML(spec.Path, spec.New)
	if err != nil {
		return "", err
	}
	components, _ := child(y.root, "components")
	schemas, _ := child(components, "schemas")
	s, key := child(schemas, e.Name)
	if s == nil || s.Kind != yaml.MappingNode || len(s.Content) == 0 {
		return "", fmt.Errorf("%s: no schema %s to bind", spec.Path, e.Name)
	}
	var description string
	if d, _ := child(s, "description"); d != nil {
		description = strings.TrimSpace(d.Value)
	}
	if fromGo {
		y.lines = slices.Replace(y.lines, key.Line-1, max(key.Line, lastLine(s)), pad(key.Column-1)+stub(e.Name))
		spec.New = y.bytes()
		return description, nil
	}
	in := strings.Repeat(" ", s.Content[0].Column-1)
	y.insertAfter(key.Line, in+"x-go-type: models."+e.Name, in+"x-go-type-import:", in+"  path: "+module+"/models")
	spec.New = y.bytes()
	return description, nil
}

func enumModelAddition(modelsDir string, e Enum, existing existingModelType) (string, []byte) {
	if existing.file == "" {
		return filepath.Join(modelsDir, e.Feature+".go"), enumGo(e)
	}
	if existing.hasValid && existing.hasValues {
		return "", nil
	}
	return existing.file, enumMethodsGo(e, !existing.hasValid, !existing.hasValues)
}

type existingModelType struct {
	file      string
	hasValid  bool
	hasValues bool
}

// scanModelTypes parses every non-test Go file in modelsDir to find types
// already declared in package models and whether they already implement Valid
// and Values.
func scanModelTypes(modelsDir string, pending map[string]*edits.File) (map[string]existingModelType, error) {
	paths, err := modelGoFiles(modelsDir, pending)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	out := map[string]existingModelType{}
	for _, path := range paths {
		var src any
		if f, ok := pending[path]; ok {
			src = f.New
		}
		err = scanModelFile(fset, path, src, out)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func modelGoFiles(modelsDir string, pending map[string]*edits.File) ([]string, error) {
	paths, err := filepath.Glob(filepath.Join(modelsDir, "*.go"))
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		if strings.HasSuffix(p, "_test.go") || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	for _, p := range paths {
		add(p)
	}
	for p := range pending {
		if filepath.Dir(p) == modelsDir && strings.HasSuffix(p, ".go") {
			add(p)
		}
	}
	slices.Sort(out)
	return out, nil
}

func scanModelFile(fset *token.FileSet, path string, src any, out map[string]existingModelType) error {
	file, err := parser.ParseFile(fset, path, src, 0)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	for _, decl := range file.Decls {
		recordModelDecl(path, decl, out)
	}
	return nil
}

func recordModelDecl(path string, decl ast.Decl, out map[string]existingModelType) {
	switch d := decl.(type) {
	case *ast.GenDecl:
		if d.Tok != token.TYPE {
			return
		}
		for _, spec := range d.Specs {
			if ts, ok := spec.(*ast.TypeSpec); ok {
				info := out[ts.Name.Name]
				info.file = path
				out[ts.Name.Name] = info
			}
		}
	case *ast.FuncDecl:
		if d.Recv == nil || len(d.Recv.List) != 1 {
			return
		}
		recvName := receiverTypeName(d.Recv.List[0].Type)
		if recvName == "" {
			return
		}
		info := out[recvName]
		switch d.Name.Name {
		case "Valid":
			info.hasValid = true
		case "Values":
			info.hasValues = true
		}
		out[recvName] = info
	}
}

func receiverTypeName(expr ast.Expr) string {
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	if ident, ok := expr.(*ast.Ident); ok {
		return ident.Name
	}
	return ""
}

// enumGo is the Go type of e: a string type, a constant per value, Valid
// (which request validation calls) and Values.
func enumGo(e Enum) []byte {
	var b strings.Builder
	if e.Description != "" {
		b.WriteString("// @ " + strings.ReplaceAll(e.Description, "\n", "\n// @ ") + "\n")
	}
	fmt.Fprintf(&b, "type %s string\n\n", e.Name)
	b.WriteString("const (\n")
	for _, v := range e.Values {
		fmt.Fprintf(&b, "\t%s %s = %s\n", e.Name+pascal(enumWord(v)), e.Name, strconv.Quote(v))
	}
	b.WriteString(")\n\n")
	b.Write(enumMethodsGo(e, true, true))
	return []byte(b.String())
}

// enumMethodsGo is the Valid and/or Values methods for e.
func enumMethodsGo(e Enum, valid, values bool) []byte {
	quoted := make([]string, len(e.Values))
	for i, v := range e.Values {
		quoted[i] = strconv.Quote(v)
	}
	var b strings.Builder
	if valid {
		recv := strings.ToLower(e.Name[:1])
		fmt.Fprintf(&b, "// Valid reports whether %s is one of %s's values: request validation\n// refuses any other before the operation runs.\n", recv, e.Name)
		fmt.Fprintf(&b, "func (%s %s) Valid() bool {\n\tswitch %s {\n\tcase %s:\n\t\treturn true\n\t}\n\treturn false\n}\n", recv, e.Name, recv, strings.Join(quoted, ", "))
		if values {
			b.WriteByte('\n')
		}
	}
	if values {
		fmt.Fprintf(&b, "// Values are %s's values, in the spec's order.\nfunc (%s) Values() []string { return []string{%s} }\n", e.Name, e.Name, strings.Join(quoted, ", "))
	}
	return []byte(b.String())
}

// enumWord makes an enum value a slug pascal can turn into a Go name:
// in_progress and in progress read as in-progress.
func enumWord(v string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(v) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	if w := strings.Trim(b.String(), "-"); w != "" {
		return w
	}
	return "empty"
}
