package validator_test

import (
	"reflect"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/TrieOH/ts/kit/patch"
	"github.com/TrieOH/ts/kit/validator"
)

type word string

func (w word) Normalize() word { return word(strings.ToLower(strings.TrimSpace(string(w)))) }

func TestNormalizeReachesEveryValue(t *testing.T) {
	type inner struct{ W word }
	type body struct {
		W       word
		Ptr     *word
		Nil     *word
		List    []word
		Maybe   *[]word
		Patch   patch.Field[word]
		Cleared patch.Field[word]
		Inner   inner
		Inners  []inner
		Ptrs    []*inner
		Plain   string // no Normalize: stays
		ID      uuid.UUID
		At      time.Time
		Raw     []byte
		private word
	}
	id, at := uuid.New(), time.Now()
	in := body{
		W: " A ", Ptr: new(word(" B")), List: []word{"C ", "d"}, Maybe: &[]word{" E"}, Patch: patch.To(new(word("F "))),
		Cleared: patch.To[word](nil), Inner: inner{"G "}, Inners: []inner{{" H"}}, Ptrs: []*inner{{"I "}, nil},
		Plain: " Same ", ID: id, At: at, Raw: []byte(" R "), private: " P ",
	}
	want := body{
		W: "a", Ptr: new(word("b")), List: []word{"c", "d"}, Maybe: &[]word{"e"}, Patch: patch.To(new(word("f"))),
		Cleared: patch.To[word](nil), Inner: inner{"g"}, Inners: []inner{{"h"}}, Ptrs: []*inner{{"i"}, nil},
		Plain: " Same ", ID: id, At: at, Raw: []byte(" R "), private: " P ",
	}
	validator.Normalize(&in)
	if !reflect.DeepEqual(in, want) {
		t.Errorf("got  %+v\nwant %+v", in, want)
	}
	list := []inner{{" X"}}
	validator.Normalize(&list)
	if list[0].W != "x" {
		t.Errorf("a list as the body: %q", list[0].W)
	}
	for _, nothing := range []any{nil, (*body)(nil), body{}, new(any), new(map[string]word)} {
		validator.Normalize(nothing) // doesn't panic
	}
}

// A value is cleaned before it's checked, so one that is only spaces is empty.
func TestNormalizeComesBeforeRequired(t *testing.T) {
	in := struct {
		W word `json:"w" validate:"required"`
	}{"  "}
	validator.Normalize(&in)
	if validator.Validate(&in) == nil {
		t.Error("spaces passed as a value")
	}
}

type wrong string

func (wrong) Normalize() string { return "" }

func TestAWrongNormalizeIsNotIgnored(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("a Normalize that can't work was ignored")
		}
	}()
	validator.Normalize(&struct{ W wrong }{})
}
