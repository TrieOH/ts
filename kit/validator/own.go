package validator

import (
	"errors"
	"reflect"
	"strconv"

	"github.com/TrieOH/ts/kit/fielderr"
	"github.com/TrieOH/ts/kit/patch"

	"github.com/go-playground/validator/v10"
)

// Ruled is a type whose values all follow the same rules, in the words of a
// validate tag, like values.Email. Its fields don't repeat them, and ts writes
// them into the spec.
type Ruled interface{ Rules() string }

// Checked is a type that checks itself, for what no rule can say. The error is
// what the client reads.
type Checked interface{ Validate() error }

// ownFields are the failures of f by the rules of its type, or of its items'.
// ok is false when the type has none. An empty value is left to the field's
// tag, which says whether it's required; behind a pointer it was sent, so it is
// checked.
func ownFields(name string, f reflect.Value) (out []fielderr.Field, ok bool) {
	if !f.CanInterface() {
		return nil, false
	}
	sent := false
	if p, isPatch := reflect.TypeAssert[patch.Sent](f); isPatch {
		f = reflect.ValueOf(p.Any())
		if !f.IsValid() {
			return nil, false
		}
		sent = true
	}
	for f.Kind() == reflect.Pointer && !f.IsNil() {
		f, sent = f.Elem(), true
	}
	if f.Kind() == reflect.Slice && hasOwn(f.Type().Elem()) {
		for i := range f.Len() {
			out = append(out, own(name+"["+strconv.Itoa(i)+"]", f.Index(i))...)
		}
		return out, true
	}
	if !hasOwn(f.Type()) {
		return nil, false
	}
	if f.IsZero() && !sent {
		return nil, true
	}
	return own(name, f), true
}

var (
	ruledType   = reflect.TypeFor[Ruled]()
	checkedType = reflect.TypeFor[Checked]()
)

func hasOwn(t reflect.Type) bool {
	return t.Kind() != reflect.Pointer && t.Kind() != reflect.Interface && (t.Implements(ruledType) || t.Implements(checkedType))
}

func own(name string, f reflect.Value) (out []fielderr.Field) {
	if r, ok := reflect.TypeAssert[Ruled](f); ok {
		all, failed := errors.AsType[validator.ValidationErrors](getValidator().Var(plain(f), r.Rules()))
		if failed {
			for _, fe := range validationErrsToFields(all) {
				fe.Field = name
				if isPasswordField(name) {
					fe.Value = nil
				}
				out = append(out, fe)
			}
			return out
		}
	}
	if c, ok := reflect.TypeAssert[Checked](f); ok {
		err := c.Validate()
		if err != nil {
			out = append(out, fielderr.Field{Field: name, Message: err.Error()})
		}
	}
	return out
}

// plain is the value without its type, which the messages of the rules expect.
func plain(f reflect.Value) any {
	switch {
	case f.Kind() == reflect.String:
		return f.String()
	case f.CanInt():
		return f.Int()
	}
	return f.Interface()
}
