package backendtest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"uuid"

	"github.com/TrieOH/ts/kit/backend"
	"github.com/TrieOH/ts/kit/httpserver"

	idx "github.com/TrieOH/TheTree/sdk/go/IdentityX"
)

// Open puts app together as in production, but for its modules: fill gives it
// what they would, like the test's database. It stays open until the test ends.
func Open(tb testing.TB, app backend.App, fill func(d *backend.Deps)) http.Handler {
	tb.Helper()
	app.Modules = []backend.Module{{Name: "test", Open: func(_ context.Context, d *backend.Deps) (backend.Close, error) {
		fill(d)
		return backend.NoClose, nil
	}}}
	handler, closeAll, err := backend.Open(context.Background(), app)
	if err != nil {
		tb.Fatalf("open %s: %v", app.Name, err)
	}
	tb.Cleanup(func() { _ = closeAll(context.Background()) })
	return handler
}

// SignedInAs is an IdentityX that takes any token for somebody's, and knows
// nobody else.
func SignedInAs(tb testing.TB, somebody uuid.UUID) *backend.IdentityX {
	tb.Helper()
	nobody := httptest.NewServer(http.NotFoundHandler())
	tb.Cleanup(nobody.Close)
	client, err := idx.NewClient(idx.Config{BaseURL: nobody.URL, APIKey: "key", ProjectID: uuid.New()})
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = client.Close() })
	auth := func(ctx context.Context, _ string) (context.Context, error) {
		return idx.WithIdentity(ctx, &idx.Identity{Sub: idx.Subject{ID: somebody}}), nil
	}
	return &backend.IdentityX{Client: client, Auth: httpserver.Authenticators{JWT: auth, APIKey: auth}.Primitives()}
}

// Send sends a request, signed in, and wants the status and, in the answer,
// some text. It gives the answer back.
func Send(tb testing.TB, handler http.Handler, method, path, body string, status int, contains string) string {
	tb.Helper()
	req := httptest.NewRequestWithContext(tb.Context(), method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer token")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != status || !strings.Contains(rec.Body.String(), contains) {
		tb.Errorf("%s %s %s: %d %s, want %d with %s", method, path, body, rec.Code, rec.Body, status, contains)
	}
	return rec.Body.String()
}

// IDOf is the id in an answer, the first one.
func IDOf(tb testing.TB, body string) string {
	tb.Helper()
	_, rest, ok := strings.Cut(body, `"id":"`)
	if !ok {
		tb.Fatalf("no id in %s", body)
	}
	id, _, _ := strings.Cut(rest, `"`)
	return id
}
