package testclient_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TrieOH/ts/kit/testclient"
)

// backend answers what each path says.
func backend(w http.ResponseWriter, r *http.Request) {
	answer := func(status int, body string) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
	switch r.URL.Path {
	case "/form":
		answer(http.StatusCreated, `{"name":"Signup"}`)
	case "/forms":
		answer(http.StatusOK, `{"items":[{"name":"A"},{"name":"B"}]}`)
	case "/nothing":
		answer(http.StatusNoContent, "")
	case "/csv":
		answer(http.StatusOK, "a,b")
	case "/taken":
		answer(http.StatusConflict, `{"type":"https://x.test/problems/name-taken","status":409,"detail":"pick another","name":"Signup"}`)
	case "/broken":
		answer(http.StatusInternalServerError, `{"oops":true}`)
	case "/me":
		raw, _ := json.Marshal([]string{r.Header.Get("Authorization"), r.Header.Get("X-Api-Key"), r.Header.Get("Content-Type")})
		answer(http.StatusOK, string(raw))
	}
}

type form struct{ Name string }

func TestAnswers(t *testing.T) {
	c := testclient.New(t, http.HandlerFunc(backend))

	made, problem := c.Call("POST", "/form", form{"Signup"}).Want(201).Model[form]()
	if problem != nil || made.Name != "Signup" {
		t.Errorf("model: %+v, %v", made, problem)
	}
	all, problem := c.Call("GET", "/forms", nil).Want(200).Items[form]()
	if problem != nil || len(all) != 2 || all[1].Name != "B" {
		t.Errorf("items: %+v, %v", all, problem)
	}
	csv, problem := c.Call("GET", "/csv", nil).Want(200).Text()
	if problem != nil || csv != "a,b" {
		t.Errorf("text: %q, %v", csv, problem)
	}
	problem = c.Call("DELETE", "/nothing", nil).Want(204).Done()
	if problem != nil {
		t.Errorf("done: %v", problem)
	}
	_, problem = c.Call("POST", "/taken", nil).Want(201).Model[form]()
	if problem == nil || problem.Status != 409 || problem.Slug() != "name-taken" {
		t.Errorf("problem: %v", problem)
	}
	if got := string(problem.Extensions["name"]); got != `"Signup"` {
		t.Errorf("what's in the problem besides the standard: %s", got)
	}
	if got := problem.Error(); got != "POST /taken: 409 name-taken: pick another" {
		t.Errorf("a refused request says %q", got)
	}

	none, problem := c.Call("GET", "/nothing", nil).WantOneOf([]int{204}, 200, 204).Model[form]()
	if problem != nil || none != (form{}) {
		t.Errorf("no content: %+v, %v", none, problem)
	}
	_, problem = c.Call("GET", "/taken", nil).WantOneOf(nil, 200, 204).Model[form]()
	if problem == nil {
		t.Error("a refusal needs no status, and got no problem")
	}
}

func TestHeaders(t *testing.T) {
	c := testclient.New(t, http.HandlerFunc(backend))
	for name, tc := range map[string]struct {
		client *testclient.Client
		body   any
		want   string
	}{
		"nobody":     {c, nil, ",,"},
		"signed in":  {c.As("ana"), nil, "Bearer ana,,"},
		"with a key": {c.WithKey("k1"), nil, ",k1,"},
		"JSON":       {c, form{}, ",,application/json"},
		"own type":   {c.With("Content-Type", "text/csv"), "a,b", ",,text/csv"},
	} {
		got, _ := tc.client.Call("GET", "/me", tc.body).Model[[]string]()
		if strings.Join(got, ",") != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestLastResponse(t *testing.T) {
	c := testclient.New(t, http.HandlerFunc(backend))
	ana := c.As("ana")
	ana.Call("POST", "/form", form{"A"})
	first := ana.LastResponse()
	ana.Call("GET", "/forms", nil)
	c.Call("GET", "/csv", nil) // somebody else's
	if got := ana.LastResponse().Request(); got != "GET /forms" {
		t.Errorf("the last one is %s", got)
	}
	if first.Request() != "POST /form" || first.Status != http.StatusCreated {
		t.Errorf("the first one became %s: %d", first.Request(), first.Status)
	}
}

// failure records what a check says, in place of failing the test.
type failure struct {
	testing.TB

	said bool
}

func (f *failure) Fatalf(string, ...any) { f.said = true; panic(f) }

// Every check has to be able to fail.
func TestFailures(t *testing.T) {
	for name, call := range map[string]func(c *testclient.Client){
		"another status":           func(c *testclient.Client) { c.Call("POST", "/form", nil).Want(200) },
		"no status of several":     func(c *testclient.Client) { c.Call("GET", "/nothing", nil).WantOneOf(nil, 200, 204) },
		"another one of several":   func(c *testclient.Client) { c.Call("GET", "/nothing", nil).WantOneOf([]int{200}, 200, 204) },
		"a status it never has":    func(c *testclient.Client) { c.Call("GET", "/nothing", nil).WantOneOf([]int{202}, 200, 204) },
		"an error with no problem": func(c *testclient.Client) { _ = c.Call("GET", "/broken", nil).Done() },
		"no request yet":           func(c *testclient.Client) { c.LastResponse() },
		"another model":            func(c *testclient.Client) { _, _ = c.Call("GET", "/forms", nil).Model[[]form]() },
	} {
		t.Run(name, func(t *testing.T) {
			f := &failure{TB: t}
			func() {
				defer func() { _ = recover() }()
				call(testclient.New(f, http.HandlerFunc(backend)))
			}()
			if !f.said {
				t.Error("it passed")
			}
		})
	}
}

func TestQuery(t *testing.T) {
	type params struct {
		Limit *int       `form:"limit,omitempty"`
		Since *time.Time `form:"since,omitempty"`
		Kinds *[]string  `form:"kinds,omitempty"`
		Q     string     `form:"q"`
		Token string     `json:"X-Token"`
	}
	if got := testclient.Query[params](); got != "" {
		t.Errorf("no params: %q", got)
	}
	since := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	got := testclient.Query(params{Limit: new(5), Since: &since, Kinds: &[]string{"a", "b"}, Q: "x y", Token: "t"})
	if want := "?kinds=a&kinds=b&limit=5&q=x+y&since=2026-12-31T00%3A00%3A00Z"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestEachRequestAtOnceGetsItsOwnAnswer(t *testing.T) {
	c := testclient.New(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Header().Set("X-Path", r.URL.Path) }))
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Go(func() {
			path := fmt.Sprintf("/%d", i)
			if got := c.Call(http.MethodGet, path, nil).Header.Get("X-Path"); got != path {
				t.Errorf("%s got the answer of %s", path, got)
			}
		})
	}
	wg.Wait()
}
