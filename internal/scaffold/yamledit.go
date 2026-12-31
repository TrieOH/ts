package scaffold

import (
	"fmt"
	"os"
	"strings"

	"go.yaml.in/yaml/v3"
)

// yamlFile is a YAML file edited as text: yaml.v3 finds where things are,
// and new lines go in at those lines, so the comments, blank lines and
// quoting already there survive (re-encoding the tree would lose them).
type yamlFile struct {
	path  string
	lines []string // without their "\n"
	root  *yaml.Node
}

func readYAML(path string) (*yamlFile, error) {
	data, err := os.ReadFile(path) //nolint:gosec // a file of the Backend being scaffolded
	if err != nil {
		return nil, err
	}
	return parseYAML(path, data)
}

func parseYAML(path string, data []byte) (*yamlFile, error) {
	var doc yaml.Node
	err := yaml.Unmarshal(data, &doc)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	root := &yaml.Node{Kind: yaml.MappingNode}
	if len(doc.Content) > 0 {
		root = doc.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: the document is not a mapping", path)
	}
	text := strings.TrimRight(string(data), "\n")
	var lines []string
	if text != "" {
		lines = strings.Split(text, "\n")
	}
	return &yamlFile{path: path, lines: lines, root: root}, nil
}

func (f *yamlFile) bytes() []byte { return []byte(strings.Join(f.lines, "\n") + "\n") }

// child returns the value under key in mapping m, and the key's node.
func child(m *yaml.Node, key string) (value, keyNode *yaml.Node) {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1], m.Content[i]
		}
	}
	return nil, nil
}

// lastLine is the last line (1-based) the node's text takes.
func lastLine(n *yaml.Node) int {
	last := n.Line
	if n.Kind == yaml.ScalarNode {
		lines := strings.Count(strings.TrimRight(n.Value, "\n"), "\n")
		if n.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
			lines++ // the indicator line
		}
		return last + lines
	}
	for _, c := range n.Content {
		last = max(last, lastLine(c))
	}
	return last
}

// insertAfter puts text after line (1-based; 0 is the top of the file).
func (f *yamlFile) insertAfter(line int, text ...string) {
	f.lines = append(f.lines[:line], append(text, f.lines[line:]...)...)
}

// appendToMapping adds entries (already indented for its children) at the
// end of the mapping under key, whose key node is keyNode and value is
// value, after a blank line when spaced. An empty mapping (`key:` or
// `key: {}`) is rewritten as a block.
func (f *yamlFile) appendToMapping(keyNode, value *yaml.Node, spaced bool, entries []string) error {
	if value.Kind == yaml.MappingNode && len(value.Content) > 0 && value.Style&yaml.FlowStyle == 0 {
		if spaced {
			entries = append([]string{""}, entries...)
		}
		f.insertAfter(lastLine(value), entries...)
		return nil
	}
	empty := (value.Kind == yaml.ScalarNode && value.Tag == "!!null") ||
		(value.Kind == yaml.MappingNode && len(value.Content) == 0)
	if !empty {
		return fmt.Errorf("%s:%d: %s is not a block mapping", f.path, keyNode.Line, keyNode.Value)
	}
	line := keyNode.Line
	f.lines[line-1] = strings.Repeat(" ", keyNode.Column-1) + keyNode.Value + ":"
	f.insertAfter(line, entries...)
	return nil
}

// indentOf is the indent of a mapping's children: the column of its first
// key, or the parent key's column plus two when it has none.
func indentOf(keyNode, value *yaml.Node) int {
	if value != nil && value.Kind == yaml.MappingNode && len(value.Content) > 0 && value.Style&yaml.FlowStyle == 0 {
		return value.Content[0].Column - 1
	}
	return keyNode.Column - 1 + 2
}

// quote writes s as a YAML double-quoted scalar.
func quote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
