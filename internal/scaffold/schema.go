package scaffold

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/TrieOH/ts/internal/layout"

	"gopkg.in/yaml.v3"
)

var schemaName = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)

// AddSchema declares an object schema, with no properties yet, in the
// feature's spec.yml, for a route's body or response, and its Go type in
// models/<feature>.go, which the schema names with x-go-type (as the
// feature's model is), so Operations keeps its signature as fields are
// added. It returns the files it wrote to.
func AddSchema(root, feature, name, description string) ([]string, error) {
	if !schemaName.MatchString(name) {
		return nil, fmt.Errorf("schema %q: PascalCase, like NewWidget", name)
	}
	taken, err := Schemas(root, feature)
	if err != nil {
		return nil, err
	}
	if slices.Contains(taken.Local, name) || slices.Contains(taken.Shared, name) {
		return nil, fmt.Errorf("schema %s: %w", name, ErrExists)
	}
	module, err := layout.Module(root)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(root, layout.FeaturesDir, feature, layout.FeatureSpec)
	f, err := readYAML(path)
	if err != nil {
		return nil, err
	}
	if description == "" {
		description = summary(name) + "."
	}
	err = f.addSchema(name, description, module+"/models")
	if err != nil {
		return nil, err
	}
	err = os.WriteFile(path, f.bytes(), 0o644) //nolint:gosec // source, readable like the rest of the tree
	if err != nil {
		return nil, err
	}
	if modelTypeExists(root, name) {
		return []string{path}, nil
	}
	models := filepath.Join(root, "models", feature+".go")
	src, err := os.ReadFile(models) //nolint:gosec // the feature's own models file
	if errors.Is(err, os.ErrNotExist) {
		src, err = []byte("package models\n"), nil
	}
	if err != nil {
		return nil, err
	}
	src = fmt.Appendf(bytes.TrimRight(src, "\n"), "\n\n// %s is %s Add its fields here and in the schema's properties.\ntype %s struct{}\n", name, lowerFirst(description), name)
	return []string{path, models}, os.WriteFile(models, src, 0o644) //nolint:gosec // source, readable like the rest of the tree
}

// modelTypeExists reports whether any Go file in models/ already declares type name.
func modelTypeExists(root, name string) bool {
	files, _ := filepath.Glob(filepath.Join(root, "models", "*.go"))
	fset := token.NewFileSet()
	for _, p := range files {
		file, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			continue
		}
		for _, d := range file.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, spec := range gd.Specs {
				if ts, ok := spec.(*ast.TypeSpec); ok && ts.Name.Name == name {
					return true
				}
			}
		}
	}
	return false
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

func (f *yamlFile) addSchema(name, description, models string) error {
	components, componentsKey := child(f.root, "components")
	if components == nil {
		f.lines = append(f.lines, "", "components:")
		return f.reparseThen(func() error { return f.addSchema(name, description, models) })
	}
	schemas, schemasKey := child(components, "schemas")
	if schemas == nil {
		in := indentOf(componentsKey, components)
		err := f.appendToMapping(componentsKey, components, false, []string{pad(in) + "schemas:"})
		if err != nil {
			return err
		}
		return f.reparseThen(func() error { return f.addSchema(name, description, models) })
	}
	in := indentOf(schemasKey, schemas)
	return f.appendToMapping(schemasKey, schemas, false, []string{
		pad(in) + name + ":",
		pad(in+2) + "x-go-type: models." + name,
		pad(in+2) + "x-go-type-import:",
		pad(in+4) + "path: " + models,
		pad(in+2) + "type: object",
		pad(in+2) + "description: " + scalar(description),
		pad(in+2) + "properties: {}",
	})
}

func pad(n int) string { return strings.Repeat(" ", n) }

// SchemaNames are the component schemas a feature's routes can use.
type SchemaNames struct {
	Local  []string // the feature's own spec.yml
	Shared []string // api-spec.yml, without the problems
}

// Schemas lists the schemas a route of the feature can reference.
func Schemas(root, feature string) (SchemaNames, error) {
	var out SchemaNames
	var err error
	if feature != "" {
		out.Local, err = schemaKeys(filepath.Join(root, layout.FeaturesDir, feature, layout.FeatureSpec))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return out, err
		}
	}
	out.Shared, err = schemaKeys(filepath.Join(root, layout.SpecFile))
	return out, err
}

// schemaKeys lists components.schemas in the file, skipping problems
// (x-problem), which are no body.
func schemaKeys(path string) ([]string, error) {
	f, err := readYAML(path)
	if err != nil {
		return nil, err
	}
	components, _ := child(f.root, "components")
	schemas, _ := child(components, "schemas")
	if schemas == nil || schemas.Kind != yaml.MappingNode {
		return nil, nil
	}
	var out []string
	for i := 0; i+1 < len(schemas.Content); i += 2 {
		if p, _ := child(schemas.Content[i+1], "x-problem"); p != nil {
			continue
		}
		out = append(out, schemas.Content[i].Value)
	}
	return out, nil
}
