package scaffold

import (
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/TrieOH/ts/internal/edits"
	"github.com/TrieOH/ts/internal/layout"
)

// Enum is a string enum schema in a feature's spec.yml with no Go type
// bound: in Go it's a plain string, so its values would be checked by hand.
type Enum struct {
	Feature string
	Name    string // the schema's name, which the Go type takes
	Values  []string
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
// its spec.yml. Request validation then refuses any other value before the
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
	for _, e := range enums {
		spec, err := get(filepath.Join(root, layout.FeaturesDir, e.Feature, layout.FeatureSpec))
		if err != nil {
			return nil, err
		}
		y, err := parseYAML(spec.Path, spec.New)
		if err != nil {
			return nil, err
		}
		components, _ := child(y.root, "components")
		schemas, _ := child(components, "schemas")
		s, key := child(schemas, e.Name)
		if s == nil || s.Kind != yaml.MappingNode || len(s.Content) == 0 {
			return nil, fmt.Errorf("%s: no schema %s to bind", spec.Path, e.Name)
		}
		in := strings.Repeat(" ", s.Content[0].Column-1)
		y.insertAfter(key.Line, in+"x-go-type: models."+e.Name, in+"x-go-type-import:", in+"  path: "+module+"/models")
		spec.New = y.bytes()

		models, err := get(filepath.Join(root, "models", e.Feature+".go"))
		if err != nil {
			return nil, err
		}
		src := models.New
		if len(src) == 0 {
			src = []byte("package models\n")
		}
		out, err := format.Source(append(append(slices.Clone(src), '\n'), enumGo(e)...))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", models.Path, err)
		}
		models.New = out
	}
	result := make([]edits.File, 0, len(order))
	for _, p := range order {
		result = append(result, *files[p])
	}
	return result, nil
}

// enumGo is the Go type of e: a string type, a constant per value, Valid
// (which request validation calls) and Values.
func enumGo(e Enum) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "// %s is one of the values the spec's %s enum allows.\ntype %s string\n\n", e.Name, e.Name, e.Name)
	b.WriteString("const (\n")
	for _, v := range e.Values {
		fmt.Fprintf(&b, "\t%s %s = %s\n", e.Name+pascal(enumWord(v)), e.Name, strconv.Quote(v))
	}
	b.WriteString(")\n\n")
	quoted := make([]string, len(e.Values))
	for i, v := range e.Values {
		quoted[i] = strconv.Quote(v)
	}
	recv := strings.ToLower(e.Name[:1])
	fmt.Fprintf(&b, "// Valid reports whether %s is one of %s's values: request validation\n// refuses any other before the operation runs.\n", recv, e.Name)
	fmt.Fprintf(&b, "func (%s %s) Valid() bool {\n\tswitch %s {\n\tcase %s:\n\t\treturn true\n\t}\n\treturn false\n}\n\n", recv, e.Name, recv, strings.Join(quoted, ", "))
	fmt.Fprintf(&b, "// Values are %s's values, in the spec's order.\nfunc (%s) Values() []string { return []string{%s} }\n", e.Name, e.Name, strings.Join(quoted, ", "))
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
