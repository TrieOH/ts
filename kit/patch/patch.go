// Package patch is the fields of a PATCH body.
package patch

import "encoding/json"

// Field is an optional, nullable field of a PATCH body. It tells a field the
// request leaves out, which keeps its value, from one sent as null, which is
// cleared; a plain pointer is nil for both.
//
// Its validate tag is about the value, so start it with omitempty: a field
// left out, or null, has none. The validator knows it for the types in
// validator.SetupValidator.
//
// ts gen writes its schema from the Go type. In a schema written by hand, give
// the property `x-go-type: patch.Field[string]` and
// `x-go-type-skip-optional-pointer: true`: behind a pointer, null would never
// reach UnmarshalJSON. In SQL, one round trip updates it:
//
//	SET description = CASE WHEN @set_description::bool THEN @description ELSE description END
type Field[T any] struct {
	// Set is whether the request has the field.
	Set bool
	// Value is what it sent, nil for null.
	Value *T
}

// To is a field sent as v, nil to clear it.
func To[T any](v *T) Field[T] { return Field[T]{Set: true, Value: v} }

func (f *Field[T]) UnmarshalJSON(data []byte) error {
	f.Set, f.Value = true, nil
	return json.Unmarshal(data, &f.Value)
}

// Or is the field's value after the PATCH, given the current one.
func (f Field[T]) Or(current *T) *T {
	if !f.Set {
		return current
	}
	return f.Value
}

// Sent is a Field of any type.
type Sent interface{ Any() any }

// Any is the value the request sent, nil when it left the field out or sent
// null.
func (f Field[T]) Any() any {
	if f.Value == nil {
		return nil
	}
	return *f.Value
}
