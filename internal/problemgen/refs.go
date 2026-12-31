package problemgen

import (
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TrieOH/ts/internal/layout"

	"go.yaml.in/yaml/v3"
)

// componentKinds are the components a spec file may declare. Every one is
// merged into the bundle under its own name, so a $ref to it keeps its
// name and only loses its file.
var componentKinds = []string{"schemas", "parameters", "responses", "requestBodies", "headers", "examples"}

// specFile is a file the bundle reads: the spec, a problem file, or a
// feature's spec.yml.
type specFile struct {
	path string
	root *yaml.Node
}

// ref is a parsed $ref: the file it points into (absolute; the spec's own
// path for a local ref) and the JSON pointer's segments.
type refTarget struct {
	file    string
	pointer []string
}

func parseRef(value, from string) (refTarget, error) {
	filePart, fragment, ok := strings.Cut(value, "#")
	if !ok {
		return refTarget{}, fmt.Errorf("$ref %s names no #/ pointer", value)
	}
	file := from
	if filePart != "" {
		file = filepath.Join(filepath.Dir(from), filePart)
	}
	fragment, err := url.PathUnescape(fragment)
	if err != nil {
		return refTarget{}, fmt.Errorf("$ref %s: %w", value, err)
	}
	if !strings.HasPrefix(fragment, "/") {
		return refTarget{}, fmt.Errorf("$ref %s: the pointer must start with /", value)
	}
	segs := strings.Split(fragment[1:], "/")
	for i, s := range segs {
		segs[i] = strings.ReplaceAll(strings.ReplaceAll(s, "~1", "/"), "~0", "~")
	}
	return refTarget{file: file, pointer: segs}, nil
}

// component reports whether t points at a component, and which.
func (t refTarget) component() (kind, name string, ok bool) {
	if len(t.pointer) != 3 || t.pointer[0] != "components" {
		return "", "", false
	}
	return t.pointer[1], t.pointer[2], true
}

// featureSpecs is where a Backend's features declare their paths,
// relative to the spec.
const featureSpecs = layout.FeaturesDir + "/*/" + layout.FeatureSpec

// importPaths fills the spec's paths from its features: every path item a
// feature's spec.yml declares joins the spec's own (the routes served
// outside the features, like /health), feature by feature in folder order.
// A path is declared once, by one file. Each $ref left in the bundle is
// local: a component keeps its name when merged, so the ref only drops its
// file.
func (b *bundler) importPaths(specPath string) error {
	b.specPath = specPath
	paths := ensure(b.root, "paths")
	owner := map[string]string{}
	for i := 0; i < len(paths.Content); i += 2 {
		key, item := paths.Content[i].Value, paths.Content[i+1]
		if get(item, "$ref") != nil {
			return fmt.Errorf("%s: paths %s: the features' spec.yml files declare their paths; the spec lists only its own", specPath, key)
		}
		err := b.localize(item, specPath)
		if err != nil {
			return fmt.Errorf("%s: paths %s: %w", specPath, key, err)
		}
		owner[key] = specPath
	}
	features, err := filepath.Glob(filepath.Join(filepath.Dir(specPath), filepath.FromSlash(featureSpecs)))
	if err != nil {
		return err
	}
	slices.Sort(features)
	for _, path := range features {
		f, err := b.loadSpecFile(path)
		if err != nil {
			return err
		}
		own := get(f.root, "paths")
		for i := 0; own != nil && i < len(own.Content); i += 2 {
			key, item := own.Content[i], own.Content[i+1]
			if prev, ok := owner[key.Value]; ok {
				return fmt.Errorf("%s: paths %s is also declared by %s", f.path, key.Value, prev)
			}
			owner[key.Value] = f.path
			err = b.localize(item, f.path)
			if err != nil {
				return fmt.Errorf("%s: paths %s: %w", f.path, key.Value, err)
			}
			paths.Content = append(paths.Content, key, item)
		}
	}
	err = b.localize(get(b.root, "components"), specPath)
	if err != nil {
		return fmt.Errorf("%s: %w", specPath, err)
	}
	return nil
}

// loadSpecFile reads a feature's spec.yml, or a file a component $ref
// reaches, once: its components join the bundle like a problem file's.
func (b *bundler) loadSpecFile(path string) (*specFile, error) {
	path = filepath.Clean(path)
	if f, ok := b.files[path]; ok {
		return f, nil
	}
	err := b.loadFile(path)
	if err != nil {
		return nil, err
	}
	return b.files[path], nil
}

// localize rewrites every $ref under n, read from file, to the bundle's
// local form, loading the files they reach. A ref must name a component
// its file declares.
func (b *bundler) localize(n *yaml.Node, file string) error {
	if n == nil {
		return nil
	}
	if n.Kind == yaml.MappingNode {
		for i := 0; i < len(n.Content); i += 2 {
			if n.Content[i].Value != "$ref" || n.Content[i+1].Kind != yaml.ScalarNode {
				continue
			}
			value := n.Content[i+1].Value
			t, err := parseRef(value, file)
			if err != nil {
				return err
			}
			kind, name, ok := t.component()
			if !ok {
				return fmt.Errorf("$ref %s must point at a component (#/components/<kind>/<name>)", value)
			}
			err = b.checkComponent(t.file, kind, name)
			if err != nil {
				return fmt.Errorf("$ref %s: %w", value, err)
			}
			n.Content[i+1].Value = "#/components/" + kind + "/" + name
		}
	}
	for _, c := range n.Content {
		err := b.localize(c, file)
		if err != nil {
			return err
		}
	}
	return nil
}

// checkComponent loads file if a ref first reaches it there, and checks it
// declares the component.
func (b *bundler) checkComponent(file, kind, name string) error {
	file = filepath.Clean(file)
	var root *yaml.Node
	switch {
	case file == filepath.Clean(b.specPath):
		root = b.root
	default:
		f, err := b.loadSpecFile(file)
		if err != nil {
			return err
		}
		root = f.root
	}
	if get(get(get(root, "components"), kind), name) == nil {
		return fmt.Errorf("%s declares no %s %s", file, kind, name)
	}
	return nil
}
