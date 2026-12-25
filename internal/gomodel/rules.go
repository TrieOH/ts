package gomodel

import (
	"slices"
	"strconv"
	"strings"

	"github.com/TrieOH/ts/kit/validator"
)

// formats are the validate rules that are a schema's format. passwd is the
// kit's own (kit/validator).
var formats = map[string]string{
	"email": "email", "url": "uri", "uri": "uri", "http_url": "uri",
	"uuid": "uuid", "uuid4": "uuid", "uuid7": "uuid",
	"hostname": "hostname", "hostname_rfc1123": "hostname", "fqdn": "hostname",
	"ipv4": "ipv4", "ipv6": "ipv6", "passwd": "password",
}

// rules writes a validate tag into p, and reports whether the tag refuses an
// empty value or lets one be. What a schema has no word for, like
// excluded_with, is only checked in Go.
func (f *filler) rules(p schema, tag string) (required, optional bool) {
	at, keys := p, false
	for rule := range strings.SplitSeq(tag, ",") {
		key, arg, _ := strings.Cut(rule, "=")
		if keys { // a map's keys, between keys and endkeys
			keys = key != "endkeys"
			continue
		}
		if format, ok := formats[key]; ok {
			at.put("format", format)
			continue
		}
		switch key {
		case "slug":
			at.put("pattern", validator.SlugPattern)
		case "required":
			required = required || at.Node == p.Node
		case "omitempty":
			optional = optional || at.Node == p.Node
		case "keys":
			keys = true
		case "dive":
			inner := at.get("items")
			if inner == nil {
				inner = at.get("additionalProperties")
			}
			if inner == nil || len(inner.Content) == 0 {
				return required, optional
			}
			at = schema{inner}
		case "min", "gte":
			at.limit("min", arg, 0)
		case "max", "lte":
			at.limit("max", arg, 0)
		case "gt":
			at.limit("min", arg, 1)
		case "lt":
			at.limit("max", arg, -1)
		case "len":
			at.limit("min", arg, 0)
			at.limit("max", arg, 0)
		case "oneof":
			f.oneOf(at, strings.Fields(arg))
		}
	}
	return required, optional
}

// oneOf lists the values a field takes. A type that has a schema with just
// those keeps its $ref; one that takes fewer here lists them.
func (f *filler) oneOf(s schema, values []string) {
	if name, ok := strings.CutPrefix(text(s.Node, "$ref"), refPrefix); ok {
		t, _ := strings.CutPrefix(text(find(f.schemas, name), "x-go-type"), "models.")
		if m := f.types[t]; m != nil && same(m.values, values) {
			return
		}
		narrowed, err := f.model(t, nil, false)
		if err != nil {
			return // Fill reports it
		}
		s.Content = narrowed.Content // its description stays true
	}
	if text(s.Node, "type") != "integer" {
		s.put("enum", values)
		return
	}
	var numbers []int
	for _, v := range values {
		n, err := strconv.Atoi(v)
		if err != nil {
			return
		}
		numbers = append(numbers, n)
	}
	s.put("enum", numbers)
}

func same(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// limit writes a bound in the words of s's type: min and max count a
// string's characters and a list's items. by moves one that excludes its
// value to the next whole number.
func (s schema) limit(side, arg string, by int) {
	n, err := strconv.Atoi(arg)
	if err != nil {
		return
	}
	switch text(s.Node, "type") {
	case "string":
		s.put(side+"Length", n+by)
	case "array":
		s.put(side+"Items", n+by)
	case "integer":
		s.put(side+"imum", n+by)
	case "number":
		if by == 0 {
			s.put(side+"imum", n)
		}
	}
}
