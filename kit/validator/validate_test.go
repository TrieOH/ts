package validator

import (
	"errors"
	"strings"
	"testing"
)

// Validate works without SetupValidator: an operation called directly, as
// the integration tests do, used to panic here.
func TestValidateBuildsTheValidatorOnFirstUse(t *testing.T) {
	type input struct {
		Name string `json:"name" validate:"required"`
	}
	err := Validate(input{})
	var verr *Error
	if !errors.As(err, &verr) || len(verr.Fields) != 1 {
		t.Fatalf("Validate(empty) = %v, want one failed field", err)
	}
	if Validate(input{Name: "ada"}) != nil {
		t.Fatal("a valid input failed")
	}
}

type priority string

func (p priority) Valid() bool      { return p == "low" || p == "high" }
func (p priority) Values() []string { return []string{"low", "high"} }

func TestValidateRefusesInvalidEnums(t *testing.T) {
	type item struct {
		P priority `json:"p"`
	}
	type body struct {
		Priority *priority `json:"priority"`
		Default  priority  `json:"default"`
		Items    []item    `json:"items"`
	}
	bad := priority("urgent")
	err := Validate(&body{Priority: &bad, Items: []item{{P: "low"}, {P: "nope"}}})
	var ve *Error
	if !errors.As(err, &ve) {
		t.Fatalf("Validate = %v, want a validation error", err)
	}
	got := make([]string, 0, len(ve.Fields))
	for _, f := range ve.Fields {
		got = append(got, f.Field+": "+f.Message)
	}
	want := []string{"priority: must be one of: low, high", "items[1].p: must be one of: low, high"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("fields = %q, want %q", got, want)
	}
	good := priority("high")
	err = Validate(&body{Priority: &good})
	if err != nil {
		t.Errorf("valid and unset enums: %v", err)
	}
}

func TestValidateFindsEnumsBehindNestedLists(t *testing.T) {
	type item struct {
		P priority `json:"p"`
	}
	type body struct {
		IDs    [][16]byte `json:"ids"`
		Nested [][]*item  `json:"nested"`
		Any    []any      `json:"any"`
	}
	err := Validate(&body{
		IDs:    make([][16]byte, 3),
		Nested: [][]*item{{{P: "low"}, nil, {P: "nope"}}},
		Any:    []any{1, item{P: "bad"}},
	})
	var ve *Error
	if !errors.As(err, &ve) {
		t.Fatalf("Validate = %v, want a validation error", err)
	}
	if len(ve.Fields) != 2 || ve.Fields[0].Field != "nested[0][2].p" || ve.Fields[1].Field != "any[1].p" {
		t.Errorf("fields = %+v, want nested[0][2].p and any[1].p", ve.Fields)
	}
}

func BenchmarkValidateUUIDList(b *testing.B) {
	type body struct {
		IDs [][16]byte `json:"ids" validate:"max=200"`
	}
	v := &body{IDs: make([][16]byte, 200)}
	b.ReportAllocs()
	for b.Loop() {
		err := Validate(v)
		if err != nil {
			b.Fatal(err)
		}
	}
}
