// Package testclient is what the client that ts generates in gen/client runs
// on. A test calls an operation by its name, and gets its model or the problem
// it was refused with:
//
//	ana := client.New(testclient.New(t, handler).As(token))
//	form, problem := ana.CreateForm(body)
//
// An answer that is neither what the spec says nor a problem fails the test.
package testclient

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	fp "github.com/MintzyG/problematic"
)

// Client sends requests to a handler, always with the same headers. It can send
// several at the same time.
type Client struct {
	// TB is the test that a request fails. The generated methods call its Helper,
	// so that a failure shows the line of the test.
	TB testing.TB

	handler http.Handler
	header  http.Header
	last    atomic.Pointer[Answer]
}

// New is a client that isn't signed in.
func New(tb testing.TB, handler http.Handler) *Client {
	tb.Helper()
	return &Client{TB: tb, handler: handler, header: http.Header{}}
}

// With is another client, with one more header.
func (c *Client) With(name, value string) *Client {
	header := c.header.Clone()
	header.Set(name, value)
	return &Client{TB: c.TB, handler: c.handler, header: header}
}

// As is another client, signed in with a token.
func (c *Client) As(token string) *Client { return c.With("Authorization", "Bearer "+token) }

// WithKey is another client, with an API key.
func (c *Client) WithKey(key string) *Client { return c.With("X-API-Key", key) }

// Call sends any request, for what the generated client can't say, like a body
// that is broken. A body is sent as JSON, unless it's a string or bytes, which
// go as they are.
func (c *Client) Call(method, path string, body any) Answer {
	c.TB.Helper()
	request := httptest.NewRequestWithContext(c.TB.Context(), method, path, bytes.NewReader(c.encode(body)))
	request.Header = c.header.Clone()
	if body != nil && request.Header.Get("Content-Type") == "" {
		request.Header.Set("Content-Type", "application/json")
	}
	recorder := httptest.NewRecorder()
	c.handler.ServeHTTP(recorder, request)
	answer := Answer{
		Status: recorder.Code, Header: recorder.Header(), Body: recorder.Body.Bytes(),
		tb: c.TB, request: method + " " + path,
	}
	c.last.Store(&answer)
	return answer
}

// LastResponse is the answer to the latest request of this client, for a test of
// what the model and the problem don't say, like a header. It doesn't change
// when the client sends another one.
func (c *Client) LastResponse() Answer {
	c.TB.Helper()
	last := c.last.Load()
	if last == nil {
		c.TB.Fatalf("the client has sent no request yet")
	}
	return *last
}

func (c *Client) encode(body any) []byte {
	c.TB.Helper()
	switch raw := body.(type) {
	case nil:
		return nil
	case []byte:
		return raw
	case string:
		return []byte(raw)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		c.TB.Fatalf("encode the body: %v", err)
	}
	return raw
}

// Answer is what a request got.
type Answer struct {
	Status int
	Header http.Header
	Body   []byte

	tb      testing.TB
	request string
}

// Want checks the status of a request that worked. It lets a problem through.
func (a Answer) Want(status int) Answer {
	a.tb.Helper()
	if a.worked() && a.Status != status {
		a.tb.Fatalf("%s: status %d, want %d: %s", a.request, a.Status, status, a.Body)
	}
	return a
}

// WantOneOf is Want for an operation that can work with several statuses. The
// test says which ones it wants, and has to when the request works.
func (a Answer) WantOneOf(wanted []int, possible ...int) Answer {
	a.tb.Helper()
	for _, status := range wanted {
		if !slices.Contains(possible, status) {
			a.tb.Fatalf("%s never answers %d, only %v", a.request, status, possible)
		}
	}
	if !a.worked() || slices.Contains(wanted, a.Status) {
		return a
	}
	if len(wanted) == 0 {
		a.tb.Fatalf("%s: status %d, of the possible %v: say which one the test wants, as the last argument", a.request, a.Status, possible)
	}
	a.tb.Fatalf("%s: status %d, want %v: %s", a.request, a.Status, wanted, a.Body)
	return a
}

// Request is what it answers, like GET /forms/1.
func (a Answer) Request() string { return a.request }

func (a Answer) worked() bool { return a.Status < http.StatusBadRequest }

// Model is the model in an answer, or its problem. An answer without a body has
// an empty model.
func (a Answer) Model[T any]() (model T, problem *Problem) {
	a.tb.Helper()
	problem = a.Done()
	if problem == nil && len(a.Body) > 0 {
		a.decode(&model)
	}
	return model, problem
}

// Items are the models of a list, or its problem.
func (a Answer) Items[T any]() ([]T, *Problem) {
	a.tb.Helper()
	list, problem := a.Model[struct {
		Items []T `json:"items"`
	}]()
	return list.Items, problem
}

// Text is an answer that isn't JSON, or its problem.
func (a Answer) Text() (string, *Problem) {
	a.tb.Helper()
	problem := a.Done()
	if problem != nil {
		return "", problem
	}
	return string(a.Body), nil
}

// Done is the problem of a request, or nil when it worked.
func (a Answer) Done() *Problem {
	a.tb.Helper()
	if a.worked() {
		return nil
	}
	problem := &Problem{request: a.request}
	a.decode(problem)
	if problem.Slug() == "" {
		a.tb.Fatalf("%s: status %d without a problem: %s", a.request, a.Status, a.Body)
	}
	return problem
}

func (a Answer) decode(v any) {
	a.tb.Helper()
	err := json.Unmarshal(a.Body, v)
	if err != nil {
		a.tb.Fatalf("%s: status %d: %v: %s", a.request, a.Status, err, a.Body)
	}
}

// Problem is how a backend refuses a request. What a problem has besides the
// standard members, like the fields it's about, is in its Extensions.
type Problem struct { //nolint:errname // it's a problem's own name
	fp.Problem

	request string
}

// Slug is the name of the problem in the spec, like form-not-found.
func (p *Problem) Slug() string {
	_, slug, _ := strings.Cut(p.Type, "/problems/")
	return slug
}

// Error says which request was refused, and why.
func (p *Problem) Error() string {
	return fmt.Sprintf("%s: %d %s: %s", p.request, p.Status, p.Slug(), p.Detail)
}

// Query is the query string of an operation's Params, without the ones left
// out.
func Query[P any](params ...P) string {
	query := url.Values{}
	for _, p := range params {
		v := reflect.ValueOf(p)
		for i := range v.NumField() {
			name, _, _ := strings.Cut(v.Type().Field(i).Tag.Get("form"), ",")
			value := v.Field(i)
			if name == "" || value.Kind() == reflect.Pointer && value.IsNil() {
				continue
			}
			value = reflect.Indirect(value)
			if value.Kind() == reflect.Slice {
				for j := range value.Len() {
					query.Add(name, text(value.Index(j)))
				}
				continue
			}
			query.Set(name, text(value))
		}
	}
	if len(query) == 0 {
		return ""
	}
	return "?" + query.Encode()
}

// text is a value as JSON has it, without the quotes: a time is RFC 3339.
func text(v reflect.Value) string {
	raw, err := json.Marshal(v.Interface())
	if err != nil {
		return fmt.Sprint(v.Interface())
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return string(raw)
}
