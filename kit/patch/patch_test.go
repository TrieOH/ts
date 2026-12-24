package patch_test

import (
	"encoding/json"
	"testing"

	"github.com/TrieOH/ts/kit/patch"
)

func TestFieldTellsMissingNullAndValueApart(t *testing.T) {
	current := new("old")
	for body, want := range map[string]*string{
		`{}`:            current,
		`{"f":null}`:    nil,
		`{"f":"new"}`:   new("new"),
		`{"f":""}`:      new(""),
		`{"other":"x"}`: current,
	} {
		var in struct {
			F patch.Field[string] `json:"f"`
		}
		err := json.Unmarshal([]byte(body), &in)
		if err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		got := in.F.Or(current)
		if (got == nil) != (want == nil) || got != nil && *got != *want {
			t.Errorf("%s: %v, want %v", body, got, want)
		}
	}
}

func TestFieldRefusesAnotherType(t *testing.T) {
	var f patch.Field[int]
	if json.Unmarshal([]byte(`"three"`), &f) == nil {
		t.Error("a string went into an int field")
	}
}

func TestToSetsTheField(t *testing.T) {
	if f := patch.To[int](nil); !f.Set || f.Value != nil {
		t.Errorf("To(nil) = %+v, want set and null", f)
	}
}
