// Package contract is `ts contract`: what a Backend's working tree changes for
// its clients. The schemas come from Go types (internal/gomodel), so an edit
// to a struct can change the API without touching a spec; this shows it.
package contract

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// facts are what a bundled spec promises, each under a path of keys.
type facts map[string]string

// sep joins a fact's keys: none of them has it, and it sorts before any
// character they have, so what is inside a key comes right after it.
const sep = "\x00"

// Compare lists what differs between two bundled specs, a line each. Words
// (descriptions, examples) and extensions (x-problems, which its responses
// show) aren't promises.
func Compare(was, is []byte) ([]string, error) {
	before, err := read(was)
	if err != nil {
		return nil, err
	}
	after, err := read(is)
	if err != nil {
		return nil, err
	}
	all := maps.Clone(before)
	maps.Copy(all, after)
	var out []string
	whole := "" // the added or removed fact whose inside is skipped
	for _, k := range slices.Sorted(maps.Keys(all)) {
		if whole != "" && strings.HasPrefix(k, whole+sep) {
			continue
		}
		whole = ""
		old, had := before[k]
		now, has := after[k]
		switch {
		case !had:
			out, whole = append(out, "+ "+name(k)+value(now)), k
		case !has:
			out, whole = append(out, "- "+name(k)+value(old)), k
		case old != now:
			out = append(out, fmt.Sprintf("~ %s: %s → %s", name(k), orNone(old), orNone(now)))
		}
	}
	return out, nil
}

func value(v string) string {
	if v == "" {
		return ""
	}
	return ": " + v
}

func orNone(v string) string {
	if v == "" {
		return "none"
	}
	return v
}

// name is a fact's path as a person says it: GET /todos responses 200,
// Todo.title maxLength.
func name(key string) string {
	parts := strings.Split(key, sep)
	section, parts := parts[0], parts[1:]
	if section == "paths" {
		if len(parts) > 1 {
			parts[0], parts[1] = strings.ToUpper(parts[1]), parts[0]
		}
		return strings.Join(parts, " ")
	}
	if section != "components" || len(parts) < 2 {
		return strings.Join(append([]string{section}, parts...), " ")
	}
	kind, field, rest := parts[0], parts[1:2], parts[2:]
	for len(rest) > 1 && rest[0] == "properties" {
		field, rest = append(field, rest[1]), rest[2:]
	}
	out := append([]string{strings.Join(field, ".")}, rest...)
	if kind != "schemas" {
		out = append([]string{kind}, out...)
	}
	return strings.Join(out, " ")
}

func read(spec []byte) (facts, error) {
	var doc map[string]any
	err := yaml.Unmarshal(spec, &doc)
	if err != nil {
		return nil, err
	}
	r := reader{facts: facts{}, schemas: components(doc, "schemas"), parameters: components(doc, "parameters")}
	if all, ok := doc["components"].(map[string]any); ok {
		delete(all, "parameters") // each is read where a route uses it
	}
	for _, section := range []string{"paths", "components", "security"} {
		r.add(section, doc[section])
	}
	return r.facts, nil
}

// reader reads a spec's facts, saying the same thing the same way however the
// spec writes it.
type reader struct {
	facts

	schemas, parameters map[string]any
}

func components(doc map[string]any, kind string) map[string]any {
	all, _ := doc["components"].(map[string]any)
	out, _ := all[kind].(map[string]any)
	return out
}

// words are the keys that promise nothing.
var words = []string{"description", "summary", "example", "examples", "title", "tags"}

func (r reader) add(at string, v any) {
	switch v := v.(type) {
	case nil:
	case map[string]any:
		r.facts[at] = ""
		names := strings.HasSuffix(at, sep+"properties") || strings.HasSuffix(at, sep+"schemas") // a property can be called title
		if !names {
			v = r.plain(v)
		}
		for k, c := range v {
			if names || !slices.Contains(words, k) && !strings.HasPrefix(k, "x-") {
				r.add(at+sep+k, c)
			}
		}
	case []any:
		r.list(at, v)
	default:
		r.facts[at] = fmt.Sprint(v)
	}
}

// plain is a schema written the one way that Compare reads: a $ref to a plain
// value (a UUID, an enum) as that value, X or null as X that can be null, and
// a required field told on the field.
func (r reader) plain(s map[string]any) map[string]any {
	null := s["nullable"] == true
	for range 8 { // a $ref to a $ref, no deeper
		ref, _ := s["$ref"].(string)
		if to, ok := r.schemas[strings.TrimPrefix(ref, "#/components/schemas/")].(map[string]any); ok && to["properties"] == nil && to["allOf"] == nil {
			s = to
			continue
		}
		only, orNull := one(s)
		if only == nil {
			break
		}
		s, null = only, null || orNull
	}
	out := r.merged(s)
	if types, ok := s["type"].([]any); ok {
		types = slices.DeleteFunc(slices.Clone(types), func(t any) bool { return t == "null" })
		null = null || len(types) < len(s["type"].([]any)) //nolint:forcetypeassert // just checked
		out["type"] = types
		if len(types) == 1 {
			out["type"] = types[0]
		}
	}
	delete(out, "nullable")
	if null {
		out["can be null"] = ""
	}
	if out["additionalProperties"] == true {
		delete(out, "additionalProperties") // anything goes without it too
	}
	properties, _ := out["properties"].(map[string]any)
	required, _ := out["required"].([]any)
	if properties == nil || required == nil {
		return out
	}
	delete(out, "required")
	properties = maps.Clone(properties)
	for _, name := range required {
		p, ok := properties[fmt.Sprint(name)].(map[string]any)
		if !ok {
			continue
		}
		p = maps.Clone(r.plain(p))
		p["required"] = ""
		properties[fmt.Sprint(name)] = p
	}
	out["properties"] = properties
	return out
}

// merged is a copy of s with the fields of the objects in its allOf.
func (r reader) merged(s map[string]any) map[string]any {
	out := maps.Clone(s)
	parts, _ := s["allOf"].([]any)
	properties := map[string]any{}
	var required []any
	for _, part := range append(slices.Clone(parts), any(s)) {
		m, _ := part.(map[string]any)
		ref, _ := m["$ref"].(string)
		if to, ok := r.schemas[strings.TrimPrefix(ref, "#/components/schemas/")].(map[string]any); ok {
			m = r.merged(to)
		}
		own, _ := m["properties"].(map[string]any)
		maps.Copy(properties, own)
		must, _ := m["required"].([]any)
		required = append(required, must...)
	}
	if len(parts) == 0 || len(properties) == 0 {
		return out
	}
	delete(out, "allOf")
	out["type"], out["properties"], out["required"] = "object", properties, required
	return out
}

// one is the only schema in s's oneOf, anyOf or allOf besides null, or nil.
func one(s map[string]any) (only map[string]any, null bool) {
	for _, key := range []string{"oneOf", "anyOf", "allOf"} {
		list, ok := s[key].([]any)
		if !ok || s["properties"] != nil {
			continue
		}
		for _, item := range list {
			m, _ := item.(map[string]any)
			switch {
			case m["type"] == "null":
				null = true
			case only != nil:
				return nil, false
			default:
				only = m
			}
		}
		return only, null
	}
	return nil, false
}

// list adds a list whose order means nothing: scalars and refs as one value,
// parameters by name, and anything else by its place.
func (r reader) list(at string, items []any) {
	var flat []string
	for i, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			flat = append(flat, fmt.Sprint(item))
			continue
		}
		ref, _ := m["$ref"].(string)
		if to, ok := r.parameters[strings.TrimPrefix(ref, "#/components/parameters/")].(map[string]any); ok {
			m, ref = to, ""
		}
		if ref != "" && len(m) == 1 {
			flat = append(flat, ref[strings.LastIndex(ref, "/")+1:])
			continue
		}
		key := strconv.Itoa(i)
		if n, ok := m["name"].(string); ok {
			key = n
		}
		r.add(at+sep+key, m)
	}
	slices.Sort(flat)
	r.facts[at] = strings.Join(flat, ", ")
}
