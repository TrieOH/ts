package audit

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Fields are the values an entry shows, by name. Only allowed ones are
// stored; the rest show as Redacted.
type Fields map[string]any

// Redacted replaces a value nobody allowed. The key stays, so the entry still
// says the field was set or changed.
const Redacted = "[redacted]"

// maxValue bounds a stored string, in runes.
const maxValue = 300

// taxID matches the shape of a CPF or a CNPJ (the alphanumeric one too).
// Allowed fields never hold one by design, but some hold what a person
// typed, and a sole trader's business name in Brazil often ends in a CPF.
var taxID = regexp.MustCompile(`(?i)\b(?:\d{3}\.?\d{3}\.?\d{3}[-/ ]?\d{2}|[0-9A-Z]{2}\.?[0-9A-Z]{3}\.?[0-9A-Z]{3}/?[0-9A-Z]{4}-?\d{2})\b`)

// Stored is what an entry keeps of the two sides of a change. With both, only
// the fields that differ are kept, so they don't need comparing at the call
// site. Nil for a side with no fields.
//
// An allowed field is stored when it's a plain value (a string, a bool, an
// integer, a time, an id) or a list of them. A document (a struct, a map, raw
// JSON) could carry anything, so it's Redacted even when allowed.
func Stored(before, after Fields, allowed []string) (storedBefore, storedAfter *json.RawMessage, err error) {
	if before != nil && after != nil {
		before, after = differing(before, after), differing(after, before)
	}
	storedBefore, err = redact(before, allowed)
	if err != nil {
		return nil, nil, err
	}
	storedAfter, err = redact(after, allowed)
	return storedBefore, storedAfter, err
}

// differing is the fields of from that other doesn't have, or has with
// another value.
func differing(from, other Fields) Fields {
	out := Fields{}
	for name, v := range from {
		w, ok := other[name]
		if !ok || !reflect.DeepEqual(v, w) {
			out[name] = v
		}
	}
	return out
}

func redact(fields Fields, allowed []string) (*json.RawMessage, error) {
	if len(fields) == 0 {
		return nil, nil //nolint:nilnil // no fields is a null column, not an error
	}
	out := make(map[string]any, len(fields))
	for name, v := range fields {
		value, ok := plain(reflect.ValueOf(v))
		if value != nil && (!ok || !slices.Contains(allowed, name)) {
			value = Redacted
		}
		out[name] = value
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("encode audit fields: %w", err)
	}
	return new(json.RawMessage(raw)), nil
}

// plain unwraps v to a plain JSON value, nil for one that isn't set. Not ok:
// v is a document.
func plain(v reflect.Value) (value any, ok bool) {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		v = v.Elem()
	}
	if !v.IsValid() {
		return nil, true
	}
	switch t := v.Interface().(type) {
	case time.Time:
		return t.UTC(), true
	case fmt.Stringer: // an id
		if v.Kind() == reflect.Array {
			return t.String(), true
		}
	}
	switch v.Kind() {
	case reflect.String:
		return Clean(v.String()), true
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Interface(), true
	case reflect.Slice:
		if v.IsNil() {
			return nil, true
		}
		list := make([]any, v.Len())
		for i := range list {
			list[i], ok = plain(v.Index(i))
			if !ok {
				return Redacted, false
			}
		}
		return list, true
	default:
		return Redacted, false
	}
}

// Clean is text somebody typed as an entry may keep it: without control
// characters or tax ids, and not too long.
func Clean(text string) string {
	text = MaskTaxIDs(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(text, "")))
	if runes := []rune(text); len(runes) > maxValue {
		text = string(runes[:maxValue]) + "…"
	}
	return text
}

// MaskTaxIDs replaces whatever has the shape of a CPF or a CNPJ.
func MaskTaxIDs(text string) string { return taxID.ReplaceAllString(text, Redacted) }
