package gomodel

import (
	"iter"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// schema is one JSON schema being written.
type schema struct{ *yaml.Node }

func (s schema) get(key string) *yaml.Node { return find(s.Node, key) }

func (s schema) put(key string, v any) {
	n := node(v)
	for i := 0; i < len(s.Content); i += 2 {
		if s.Content[i].Value == key {
			s.Content[i+1] = n
			return
		}
	}
	s.Content = append(s.Content, node(key), n)
}

// sub is the mapping under key, which it adds when there is none.
func (s schema) sub(key string) schema {
	if s.get(key) == nil {
		s.put(key, dict())
	}
	return schema{s.get(key)}
}

func (s schema) require(name string) {
	list := s.get("required")
	if list == nil {
		s.put("required", []string{name})
		return
	}
	list.Content = append(list.Content, node(name))
}

// orNull is s, or null.
func (s schema) orNull() schema {
	if t := s.get("type"); t != nil && t.Kind == yaml.ScalarNode && s.get("enum") == nil && s.get("properties") == nil {
		s.put("type", []string{t.Value, "null"})
		return s
	}
	if len(s.Content) == 0 {
		return s // any value, null too
	}
	value, out := schema{dict()}, schema{dict()}
	for k, v := range pairs(s.Node) {
		if k == "description" || k == "example" {
			out.put(k, v)
			continue
		}
		value.put(k, v)
	}
	out.put("oneOf", []*yaml.Node{value.Node, dict("type", "null")})
	return out
}

func (d doc) apply(s schema) {
	if d.text != "" {
		s.put("description", d.text)
	}
	if d.format != "" {
		s.put("format", d.format)
	}
	if d.example == "" {
		return
	}
	if text(s.Node, "type") == "string" || s.get("$ref") != nil {
		s.put("example", d.example)
		return
	}
	var v any
	err := yaml.Unmarshal([]byte(d.example), &v)
	if err != nil {
		v = d.example
	}
	s.put("example", v)
}

// jsonType is the schema of a // @type.
func jsonType(t string) schema {
	if items, ok := strings.CutPrefix(t, "[]"); ok {
		return schema{dict("type", "array", "items", jsonType(items).Node)}
	}
	if t == "any" {
		return schema{dict()}
	}
	return schema{dict("type", t)}
}

// find is the value under a mapping's key, or nil.
func find(m *yaml.Node, key string) *yaml.Node {
	for k, v := range pairs(m) {
		if k == key {
			return v
		}
	}
	return nil
}

// text is the scalar under a mapping's key, or "".
func text(m *yaml.Node, key string) string {
	v := find(m, key)
	if v == nil || v.Kind != yaml.ScalarNode {
		return ""
	}
	return v.Value
}

func pairs(m *yaml.Node) iter.Seq2[string, *yaml.Node] {
	return func(yield func(string, *yaml.Node) bool) {
		if m == nil || m.Kind != yaml.MappingNode {
			return
		}
		for i := 0; i < len(m.Content); i += 2 {
			if !yield(m.Content[i].Value, m.Content[i+1]) {
				return
			}
		}
	}
}

func node(v any) *yaml.Node {
	switch v := v.(type) {
	case *yaml.Node:
		return v
	case []*yaml.Node:
		return &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: v}
	}
	var n yaml.Node
	err := n.Encode(v)
	if err != nil {
		panic(err) // only scalars and lists of them reach here
	}
	return &n
}

func dict(kv ...any) *yaml.Node {
	s := schema{&yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}}
	for i := 0; i+1 < len(kv); i += 2 {
		s.put(kv[i].(string), kv[i+1]) //nolint:forcetypeassert // keys are literals
	}
	return s.Node
}

func clone(n *yaml.Node) schema {
	c := *n
	c.Content = slices.Clone(n.Content)
	return schema{&c}
}
