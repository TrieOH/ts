package validator

import (
	"fmt"
	"reflect"
	"sync"
)

// Normalize puts every value in v whose type has a Normalize method into its
// one form: in its fields, its lists and what a PATCH sends. v is a pointer.
// The server does it to each request's body before Validate, so an operation
// only sees clean values.
//
// The method is optional, and gives back its own type:
//
//	func (e Email) Normalize() Email
func Normalize(v any) { normalize(reflect.ValueOf(v)) }

func normalize(v reflect.Value) {
	for v.Kind() == reflect.Pointer && !v.IsNil() {
		v = v.Elem()
	}
	if v.Kind() == reflect.Pointer || !v.CanSet() {
		return // nothing was sent, or nothing can change
	}
	if normalizes(v.Type()) {
		v.Set(v.MethodByName("Normalize").Call(nil)[0])
		return
	}
	switch v.Kind() {
	case reflect.Struct:
		for _, f := range v.Fields() {
			normalize(f)
		}
	case reflect.Slice:
		if e := v.Type().Elem(); holdsStructs(e) || normalizes(e) {
			for i := range v.Len() {
				normalize(v.Index(i))
			}
		}
	default:
	}
}

var normalizers sync.Map // reflect.Type -> bool

// normalizes reports whether t has a Normalize method. One that doesn't give
// back a t would never run, so it panics instead of being ignored.
func normalizes(t reflect.Type) bool {
	if known, ok := normalizers.Load(t); ok {
		return known.(bool) //nolint:forcetypeassert // only bools are stored
	}
	m, ok := t.MethodByName("Normalize")
	if ok && t.Kind() != reflect.Interface && (m.Type.NumIn() != 1 || m.Type.NumOut() != 1 || m.Type.Out(0) != t) {
		panic(fmt.Sprintf("%s: Normalize must be func (%s) Normalize() %s", t, t.Name(), t.Name()))
	}
	normalizers.Store(t, ok)
	return ok
}
