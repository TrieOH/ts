package validator

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"unicode"

	"github.com/TrieOH/ts/kit/fielderr"

	"github.com/go-playground/validator/v10"
)

// Error is a request that failed validation. It reads as every failed
// field, so clients that only show the message still learn which field
// failed and why, and lists the fields for the response (fielderr.Lister).
// Every Backend answers it with the shared validation problem (ADR-0019).
type Error struct{ Fields []fielderr.Field }

func (e *Error) Error() string { return validationMessage(e.Fields) }

// FieldList implements fielderr.Lister.
func (e *Error) FieldList() []fielderr.Field {
	if e == nil {
		return nil
	}
	return e.Fields
}

// structs is v as a list of structs, if it is one or points to one.
func structs(v any) (list reflect.Value, ok bool) {
	list = reflect.ValueOf(v)
	for list.Kind() == reflect.Pointer && !list.IsNil() {
		list = list.Elem()
	}
	return list, list.Kind() == reflect.Slice && list.Type().Elem().Kind() == reflect.Struct
}

// Validate runs the shared validator against v — typically a strict-server
// request body (or the whole RequestObject, since the validator dives into
// nested structs). It returns an *Error listing every failed field, so
// handlers can return it directly.
//
//	body, _ := ...
//	if err := validator.Validate(request.Body); err != nil {
//	    return nil, err
//	}
//
// A list of structs is validated item by item: its fields are [0].name.
func Validate(v any) error {
	var fields []fielderr.Field
	if list, ok := structs(v); ok {
		for i := range list.Len() {
			failed, _ := errors.AsType[*Error](Validate(list.Index(i).Addr().Interface()))
			for _, f := range failed.FieldList() {
				f.Field = fmt.Sprintf("[%d].%s", i, f.Field)
				fields = append(fields, f)
			}
		}
	} else {
		err := getValidator().Struct(v)
		if err != nil {
			fields = validationErrsToFields(err)
		}
		fields = append(fields, enumFields(reflect.ValueOf(v), "")...)
	}
	if len(fields) > 0 {
		return &Error{Fields: fields}
	}
	return nil
}

// Enum is a type with a fixed set of values, like the Go type ts binds to
// a string enum of the spec: Validate refuses a field of that type whose
// value isn't one of them (the zero value counts as unset).
type Enum interface{ Valid() bool }

// enumValues lists an Enum's values, for the message.
type enumValues interface{ Values() []string }

// enumFields are the fields of v (a struct, or a pointer to one, walked
// into nested structs and slices) holding an Enum that isn't Valid.
func enumFields(v reflect.Value, prefix string) []fielderr.Field {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return nil
		}
		v = v.Elem()
	}
	var out []fielderr.Field
	switch v.Kind() {
	case reflect.Slice, reflect.Array:
		if !holdsStructs(v.Type().Elem()) {
			return nil
		}
		for i := range v.Len() {
			out = append(out, enumFields(v.Index(i), fmt.Sprintf("%s[%d]", prefix, i))...)
		}
		return out
	case reflect.Struct:
	default:
		return nil
	}
	t := v.Type()
	for i := range t.NumField() {
		sf := t.Field(i)
		if !sf.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(sf.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if name == "" {
			name = sf.Name
		}
		if prefix != "" {
			name = prefix + "." + name
		}
		f := v.Field(i)
		if f.Kind() == reflect.Pointer && f.IsNil() {
			continue
		}
		if own, ok := ownFields(name, f); ok {
			out = append(out, own...)
			continue
		}
		if e, ok := enumOf(f); ok {
			if !f.IsZero() && !e.Valid() {
				msg := "must be one of the allowed values"
				if ev, ok := e.(enumValues); ok {
					msg = "must be one of: " + strings.Join(ev.Values(), ", ")
				}
				out = append(out, fielderr.Field{Field: name, Message: msg, Value: f.Interface()})
			}
			continue
		}
		out = append(out, enumFields(f, name)...)
	}
	return out
}

// holdsStructs reports whether a value of type t can lead to a struct, the
// only place an Enum is checked. It spares enumFields from walking a list of
// ids byte by byte: a UUID is a [16]byte.
func holdsStructs(t reflect.Type) bool {
	for range 8 { // a type can be a slice of itself
		switch t.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array:
			t = t.Elem()
		default:
			return t.Kind() == reflect.Struct || t.Kind() == reflect.Interface
		}
	}
	return true
}

func enumOf(f reflect.Value) (Enum, bool) {
	if !f.CanInterface() {
		return nil, false
	}
	if e, ok := reflect.TypeAssert[Enum](f); ok {
		return e, true
	}
	if f.Kind() == reflect.Pointer {
		if e, ok := reflect.TypeAssert[Enum](f.Elem()); ok {
			return e, true
		}
	}
	return nil, false
}

// validationMessage builds the top-level error message from the
// per-field errors, so clients that only surface `message` still learn
// which field failed and why.
func validationMessage(fields []fielderr.Field) string {
	parts := make([]string, 0, len(fields))
	for _, f := range fields {
		parts = append(parts, f.Field+": "+f.Message)
	}
	if len(parts) == 0 {
		return "invalid request body"
	}
	return "invalid request body: " + strings.Join(parts, "; ")
}

// validationErrsToFields converts validator.ValidationErrors into fields,
// with password masking and passwd expansion.
func validationErrsToFields(err error) []fielderr.Field {
	ve, ok := errors.AsType[validator.ValidationErrors](err)
	if !ok {
		return []fielderr.Field{{Field: "body", Message: err.Error()}}
	}

	out := make([]fielderr.Field, 0, len(ve))
	for _, fe := range ve {
		if fe.Tag() == "passwd" {
			out = append(out, passwdFieldErrors(fe)...)
			continue
		}

		var value any
		if !isPasswordField(fe.Field()) {
			value = fe.Value()
		}

		out = append(out, fielderr.Field{
			Field:   fe.Field(),
			Message: tagMessage(fe),
			Value:   value,
		})
	}
	return out
}

// isPasswordField reports whether a field name looks like a password field.
func isPasswordField(name string) bool {
	lower := strings.ToLower(name)
	for _, word := range []string{"password", "passwd", "pwd", "pass"} {
		if lower == word || strings.Contains(lower, word) {
			return true
		}
	}
	return false
}

// passwdFieldErrors expands a failed passwd tag into one field per
// missing requirement, without echoing the password value.
func passwdFieldErrors(fe validator.FieldError) []fielderr.Field {
	password, ok := fe.Value().(string)
	if !ok {
		return []fielderr.Field{{Field: fe.Field(), Message: "must be a valid string"}}
	}

	var hasUpper, hasNumber, hasSymbol bool
	for _, c := range password {
		switch {
		case unicode.IsUpper(c):
			hasUpper = true
		case unicode.IsNumber(c):
			hasNumber = true
		case unicode.IsPunct(c) || unicode.IsSymbol(c):
			hasSymbol = true
		}
	}

	var out []fielderr.Field
	if len(password) < 8 {
		out = append(out, fielderr.Field{Field: fe.Field(), Message: "must be at least 8 characters long"})
	}
	if !hasUpper {
		out = append(out, fielderr.Field{Field: fe.Field(), Message: "must contain at least one uppercase letter"})
	}
	if !hasNumber {
		out = append(out, fielderr.Field{Field: fe.Field(), Message: "must contain at least one number"})
	}
	if !hasSymbol {
		out = append(out, fielderr.Field{Field: fe.Field(), Message: "must contain at least one symbol or punctuation"})
	}
	return out
}

// staticTagMessages holds the fixed human-readable messages for validator
// tags that don't depend on the field kind or bound.
var staticTagMessages = map[string]string{
	"required": "this field is required",
	"email":    "must be a valid email address",
	"url":      "must be a valid URL",
	"uuid":     "must be a valid UUID",
	"uuid4":    "must be a valid UUIDv4",
	"uuid7":    "must be a valid UUIDv7",
	"http_url": "must be a web address, starting with http:// or https://",
	"slug":     "must have 2 to 39 lowercase letters, digits, hyphens or underscores, and start and end with a letter or digit",
	"numeric":  "must be a numeric value",
	"alpha":    "must contain only letters",
	"alphanum": "must contain only letters and numbers",
	"oneof":    "must be one of the allowed values",
}

// tagMessage produces a human-readable message for a validation failure.
// Kind-aware for len/min/max/gt/gte/lt/lte so strings say "characters" and
// numbers say the actual bound.
func tagMessage(fe validator.FieldError) string {
	if msg, ok := staticTagMessages[fe.Tag()]; ok {
		if fe.Tag() == "oneof" {
			return "must be one of: " + strings.ReplaceAll(fe.Param(), " ", ", ")
		}
		return msg
	}

	param := fe.Param()
	isStr := fe.Kind() == reflect.String

	switch fe.Tag() {
	case "len":
		if isStr {
			return "must be exactly " + param + " characters long"
		}
		return "must have exactly " + param + " elements"
	case "min":
		if isStr {
			return "must be at least " + param + " characters long"
		}
		return "must be at least " + param
	case "max":
		if isStr {
			return "must be at most " + param + " characters long"
		}
		return "must be at most " + param
	case "gt":
		if isStr {
			return "must be longer than " + param + " characters"
		}
		return "must be greater than " + param
	case "gte":
		if isStr {
			return "must be at least " + param + " characters long"
		}
		return "must be greater than or equal to " + param
	case "lt":
		if isStr {
			return "must be shorter than " + param + " characters"
		}
		return "must be less than " + param
	case "lte":
		if isStr {
			return "must be at most " + param + " characters long"
		}
		return "must be less than or equal to " + param
	}

	return "failed validation: " + fe.Tag()
}
