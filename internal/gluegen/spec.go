package gluegen

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/TrieOH/ts/internal/layout"

	"gopkg.in/yaml.v3"
)

// feat is one folder under internal/features and the operations its
// spec.yml declares.
type feat struct {
	name string
	dir  string
	ops  []string // operationIds, in spec order
}

func readFeatures(dir string) ([]feat, error) {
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
				OperationID string `yaml:"operationId"`
			} `yaml:"paths"`
		}
		err = yaml.Unmarshal(raw, &spec)
		if err != nil {
			return nil, fmt.Errorf("%s/%s: %w", f.name, layout.FeatureSpec, err)
		}
		for _, item := range spec.Paths {
			for _, op := range item {
				if op.OperationID != "" {
					f.ops = append(f.ops, op.OperationID)
				}
			}
		}
		sort.Strings(f.ops)
		out = append(out, f)
	}
	return out, nil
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
