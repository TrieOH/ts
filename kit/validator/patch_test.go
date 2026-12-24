package validator_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/TrieOH/ts/kit/patch"
	"github.com/TrieOH/ts/kit/validator"
)

// TestValidatePatchFields pins that a rule on a patch.Field is about the value
// it was sent: one left out, or sent as null to clear it, has none to check.
func TestValidatePatchFields(t *testing.T) {
	type body struct {
		Site  patch.Field[string]    `json:"site"  validate:"omitempty,url"`
		Stock patch.Field[int]       `json:"stock" validate:"omitempty,min=1"`
		At    patch.Field[time.Time] `json:"at"    validate:"omitempty"`
		Name  patch.Field[string]    `json:"name"  validate:"omitempty,min=2,max=5"`
	}
	for in, want := range map[string]string{
		`{}`:                            "",
		`{"site":null,"stock":null}`:    "",
		`{"site":"https://trieoh.com"}`: "",
		`{"name":"lamp","stock":3}`:     "",
		`{"site":"nope"}`:               "invalid request body: site: must be a valid URL",
		`{"stock":-1}`:                  "invalid request body: stock: must be at least 1",
		`{"name":"a long one"}`:         "invalid request body: name: must be at most 5 characters long",
	} {
		var b body
		err := json.Unmarshal([]byte(in), &b)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		err = validator.Validate(&b)
		if err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}
