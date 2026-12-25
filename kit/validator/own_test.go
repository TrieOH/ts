package validator_test

import (
	"errors"
	"testing"

	"github.com/TrieOH/ts/kit/patch"
	"github.com/TrieOH/ts/kit/validator"
)

type level int

func (level) Rules() string { return "min=1,max=9" }

type name string

func (name) Rules() string { return "min=2" }

func (n name) Validate() error {
	if n == "admin" {
		return errors.New("is reserved")
	}
	return nil
}

func TestATypeBringsItsRules(t *testing.T) {
	type inner struct {
		Name name `json:"name"`
	}
	type body struct {
		Level   level              `json:"level"  validate:"required"`
		Name    name               `json:"name"`
		Other   *name              `json:"other"`
		Names   []name             `json:"names"`
		Maybe   *[]name            `json:"maybe"`
		Patch   patch.Field[level] `json:"patch"`
		Inner   inner              `json:"inner"`
		Inners  []inner            `json:"inners"`
		private name
		Hidden  name `json:"-"`
	}
	for what, c := range map[string]struct {
		in   body
		want string // the first failure
	}{
		"nothing wrong":           {body{Level: 1, Name: "ok", Names: []name{"ok"}, private: "x", Hidden: "x"}, ""},
		"required comes from tag": {body{}, "level: this field is required"},
		"empty and not required":  {body{Level: 1}, ""},
		"a rule":                  {body{Level: 10}, "level: must be at most 9"},
		"a rule before the check": {body{Level: 1, Name: "a"}, "name: must be at least 2 characters long"},
		"the check":               {body{Level: 1, Name: "admin"}, "name: is reserved"},
		"empty but sent":          {body{Level: 1, Other: new(name(""))}, "other: must be at least 2 characters long"},
		"in a list":               {body{Level: 1, Names: []name{"ok", "admin"}}, "names[1]: is reserved"},
		"in an optional list":     {body{Level: 1, Maybe: &[]name{"a"}}, "maybe[0]: must be at least 2 characters long"},
		"in a patch":              {body{Level: 1, Patch: patch.To(new(level(10)))}, "patch: must be at most 9"},
		"zero in a patch":         {body{Level: 1, Patch: patch.To(new(level(0)))}, "patch: must be at least 1"},
		"cleared in a patch":      {body{Level: 1, Patch: patch.To[level](nil)}, ""},
		"in a struct":             {body{Level: 1, Inner: inner{"admin"}}, "inner.name: is reserved"},
		"in a list of structs":    {body{Level: 1, Inners: []inner{{"ok"}, {"admin"}}}, "inners[1].name: is reserved"},
	} {
		err := validator.Validate(&c.in)
		got := ""
		if failed, ok := errors.AsType[*validator.Error](err); ok {
			got = failed.Fields[0].Field + ": " + failed.Fields[0].Message
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", what, got, c.want)
		}
	}
}

func TestAListIsValidatedItemByItem(t *testing.T) {
	type item struct {
		Name  name  `json:"name"  validate:"required"`
		Level level `json:"level"`
	}
	list := []item{{"ok", 1}, {"", 1}, {"ok", 10}}
	err := validator.Validate(&list)
	failed, ok := errors.AsType[*validator.Error](err)
	if !ok || len(failed.Fields) != 2 || failed.Fields[0].Field != "[1].name" || failed.Fields[1].Field != "[2].level" {
		t.Errorf("%v", err)
	}
	for _, good := range []any{&[]item{}, []item{{"ok", 1}}, new([]item)} {
		err := validator.Validate(good)
		if err != nil {
			t.Errorf("%v: %v", good, err)
		}
	}
}
