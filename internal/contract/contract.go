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

	"gopkg.in/yaml.v3"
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
	f := facts{}
	for _, section := range []string{"paths", "components", "security"} {
		f.add(section, doc[section])
	}
	return f, nil
}

// words are the keys that promise nothing.
var words = []string{"description", "summary", "example", "examples", "title", "tags"}

func (f facts) add(at string, v any) {
	switch v := v.(type) {
	case nil:
	case map[string]any:
		f[at] = ""
		inProperties := strings.HasSuffix(at, sep+"properties") // a property can be called title
		for k, c := range v {
			if inProperties || !slices.Contains(words, k) && !strings.HasPrefix(k, "x-") {
				f.add(at+sep+k, c)
			}
		}
	case []any:
		f.list(at, v)
	default:
		f[at] = fmt.Sprint(v)
	}
}

// list adds a list whose order means nothing: scalars and refs as one value,
// parameters by name, and anything else by its place.
func (f facts) list(at string, items []any) {
	var flat []string
	for i, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			flat = append(flat, fmt.Sprint(item))
			continue
		}
		if ref, ok := m["$ref"].(string); ok && len(m) == 1 {
			flat = append(flat, ref[strings.LastIndex(ref, "/")+1:])
			continue
		}
		key := strconv.Itoa(i)
		if n, ok := m["name"].(string); ok {
			key = n
		}
		f.add(at+sep+key, item)
	}
	slices.Sort(flat)
	f[at] = strings.Join(flat, ", ")
}
