package scaffold

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/TrieOH/ts/internal/edits"
	"github.com/TrieOH/ts/internal/layout"
)

// XProblemsFix brings one operation's x-problems in line with its handler:
// Add the slugs it can answer, Remove the ones nothing returns.
type XProblemsFix struct {
	OpID        string
	Add, Remove []string
}

// FixXProblems is the edits that apply fixes to the Backend's specs. Each
// list keeps its order and style; an empty one loses its key. It writes
// nothing: ts gen --fix shows the diff and asks first.
func FixXProblems(root string, fixes []XProblemsFix) ([]edits.File, error) {
	specs, err := filepath.Glob(filepath.Join(root, layout.FeaturesDir, "*", layout.FeatureSpec))
	if err != nil {
		return nil, err
	}
	paths := append([]string{filepath.Join(root, layout.SpecFile)}, specs...)
	files := map[string]*edits.File{}
	var order []string
	for _, fix := range fixes {
		found := false
		for _, path := range paths {
			var f *yamlFile
			if e, ok := files[path]; ok {
				f, err = parseYAML(path, e.New)
			} else {
				f, err = readYAML(path)
			}
			if err != nil {
				return nil, err
			}
			op := findOperation(f.root, fix.OpID)
			if op == nil {
				continue
			}
			found = true
			e, ok := files[path]
			if !ok {
				e = &edits.File{Path: path, Old: f.bytes()}
				files[path] = e
				order = append(order, path)
			}
			err = f.fixList(op, fix.Add, fix.Remove)
			if err != nil {
				return nil, fmt.Errorf("%s (%s): %w", path, fix.OpID, err)
			}
			e.New = f.bytes()
			break
		}
		if !found {
			return nil, fmt.Errorf("no spec declares the operation %s", fix.OpID)
		}
	}
	out := make([]edits.File, 0, len(order))
	for _, p := range order {
		if string(files[p].Old) != string(files[p].New) {
			out = append(out, *files[p])
		}
	}
	return out, nil
}

// findOperation is the operation with operationId id under paths:.
func findOperation(root *yaml.Node, id string) *yaml.Node {
	paths, _ := child(root, "paths")
	if paths == nil || paths.Kind != yaml.MappingNode {
		return nil
	}
	for i := 1; i < len(paths.Content); i += 2 {
		item := paths.Content[i]
		if item.Kind != yaml.MappingNode {
			continue
		}
		for j := 1; j < len(item.Content); j += 2 {
			op := item.Content[j]
			if v, _ := child(op, "operationId"); v != nil && v.Value == id {
				return op
			}
		}
	}
	return nil
}

func (f *yamlFile) fixList(op *yaml.Node, add, remove []string) error {
	list, key := child(op, "x-problems")
	var have []string
	if list != nil {
		if list.Kind != yaml.SequenceNode {
			return errors.New("x-problems isn't a list")
		}
		for _, n := range list.Content {
			have = append(have, n.Value)
		}
	}
	want := slices.DeleteFunc(slices.Clone(have), func(s string) bool { return slices.Contains(remove, s) })
	for _, s := range add {
		if !slices.Contains(want, s) {
			want = append(want, s)
		}
	}
	if slices.Equal(want, have) {
		return nil
	}
	flow := "x-problems: [" + strings.Join(want, ", ") + "]"
	switch {
	case key == nil:
		// A new key, after operationId, indented like it.
		_, idKey := child(op, "operationId")
		if idKey == nil {
			return errors.New("no operationId to put x-problems after")
		}
		f.insertAfter(idKey.Line, strings.Repeat(" ", idKey.Column-1)+flow)
	case len(want) == 0:
		f.lines = slices.Delete(f.lines, key.Line-1, lastLine(list))
	case list.Style&yaml.FlowStyle != 0 && list.Line == key.Line && lastLine(list) == key.Line:
		f.lines[key.Line-1] = strings.Repeat(" ", key.Column-1) + flow
	default:
		// A block list: one "- slug" line each, at its items' indent.
		indent := strings.Repeat(" ", key.Column+1)
		if len(list.Content) > 0 {
			indent = strings.Repeat(" ", list.Content[0].Column-3)
		}
		lines := make([]string, 0, len(want))
		for _, s := range want {
			lines = append(lines, indent+"- "+s)
		}
		f.lines = slices.Replace(f.lines, key.Line, lastLine(list), lines...)
	}
	return nil
}
