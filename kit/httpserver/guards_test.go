package httpserver_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/TrieOH/ts/kit/httpserver"
)

func TestAddGuards(t *testing.T) {
	var ran []string
	step := func(name string) func(http.Handler) http.Handler {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ran = append(ran, name)
				next.ServeHTTP(w, r)
			})
		}
	}
	chains := map[string][]func(http.Handler) http.Handler{
		"GetSetup": {}, "ListTodos": {step("auth")}, "GetTodo": {},
	}
	err := httpserver.AddGuards(chains,
		httpserver.Guard{Name: "setup", With: step("setup"), Except: []string{"getSetup"}, Before: true},
		httpserver.Guard{Name: "password", With: step("password"), Except: []string{"getSetup"}},
		httpserver.Guard{Name: "optional auth", With: step("optional"), Only: []string{"getTodo"}},
		httpserver.Guard{Name: "all", With: step("all")},
	)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{
		"GetSetup":  "all",
		"ListTodos": "setup auth password all",
		"GetTodo":   "setup password optional all",
	} {
		ran = nil
		var h http.Handler = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
		for _, mw := range slices.Backward(chains[id]) {
			h = mw(h)
		}
		h.ServeHTTP(nil, nil)
		if got := strings.Join(ran, " "); got != want {
			t.Errorf("%s ran %q, want %q", id, got, want)
		}
	}
}

func TestAddGuardsRefusesAnUnknownOperation(t *testing.T) {
	chains := map[string][]func(http.Handler) http.Handler{"GetTodo": {}}
	for _, g := range []httpserver.Guard{
		{Name: "gate", Except: []string{"renamed"}},
		{Name: "gate", Only: []string{"renamed"}},
		{Name: "gate", Only: []string{"getTodo"}, Except: []string{"getTodo"}},
	} {
		err := httpserver.AddGuards(chains, g)
		if err == nil || !strings.HasPrefix(err.Error(), "gate: ") {
			t.Errorf("%+v: %v, want an error naming the guard", g, err)
		}
	}
	if len(chains["GetTodo"]) != 0 {
		t.Error("a refused guard was added")
	}
}
