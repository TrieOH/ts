package gluegen

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/TrieOH/ts/internal/layout"

	"go.yaml.in/yaml/v3"
)

// feat is one folder under internal/features and the operations its
// spec.yml declares.
type feat struct {
	name string
	dir  string
	ops  []operation // sorted by id
}

// operation is what gluegen reads of one operation in a spec.yml.
type operation struct {
	id string
	// secured is whether it needs a caller: the security it declares, or
	// else the Backend's default.
	secured bool
	// tags and purges are its x-cache-tags and x-cache-purge: what its
	// response holds, and what its write changes (see cache.go).
	tags, purges []string
}

func readFeatures(root string) ([]feat, error) {
	dir := filepath.Join(root, layout.FeaturesDir)
	secured, err := securedByDefault(root)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil // a new Backend, no feature yet
	}
	if err != nil {
		return nil, err
	}
	var out []feat
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		f := feat{name: e.Name(), dir: filepath.Join(dir, e.Name())}
		raw, err := os.ReadFile(filepath.Join(f.dir, layout.FeatureSpec))
		if err != nil {
			if os.IsNotExist(err) {
				out = append(out, f)
				continue
			}
			return nil, err
		}
		var spec struct {
			Paths map[string]map[string]struct {
				OperationID string            `yaml:"operationId"`
				Security    *[]map[string]any `yaml:"security"`
				Tags        []string          `yaml:"x-cache-tags"`
				Purges      []string          `yaml:"x-cache-purge"`
			} `yaml:"paths"`
		}
		err = yaml.Unmarshal(raw, &spec)
		if err != nil {
			return nil, fmt.Errorf("%s/%s: %w", f.name, layout.FeatureSpec, err)
		}
		for _, item := range spec.Paths {
			for _, op := range item {
				if op.OperationID == "" {
					continue
				}
				o := operation{id: op.OperationID, secured: secured, tags: op.Tags, purges: op.Purges}
				if op.Security != nil {
					o.secured = len(*op.Security) > 0
				}
				f.ops = append(f.ops, o)
			}
		}
		slices.SortFunc(f.ops, func(a, b operation) int { return strings.Compare(a.id, b.id) })
		out = append(out, f)
	}
	return out, nil
}

// securedByDefault reports whether the Backend's spec asks for a caller on
// the operations that don't say.
func securedByDefault(root string) (bool, error) {
	raw, err := os.ReadFile(filepath.Join(root, layout.SpecFile)) //nolint:gosec // the backend's own spec
	if err != nil {
		return false, err
	}
	var spec struct {
		Security []map[string]any `yaml:"security"`
	}
	err = yaml.Unmarshal(raw, &spec)
	return len(spec.Security) > 0, err
}

// goName is oapi-codegen's method name for an operationId.
func goName(operationID string) string {
	r := []rune(operationID)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

// norm is the name two identifiers match on: case and the Id/ID spelling
// don't matter (ProjectId, projectID and project_id are one name).
func norm(s string) string {
	return strings.ToLower(strings.ReplaceAll(s, "_", ""))
}
