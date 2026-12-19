package identityx

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestIntrospectReturnsTheIdentity(t *testing.T) {
	var gotKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("X-API-KEY")
		if r.URL.Path != "/auth/introspect" {
			t.Errorf("path = %s, want /auth/introspect", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"subject":{"id":"019a0000-0000-7000-8000-000000000001","type":"service"},"cred":{"type":"api_key"}}`))
	}))
	defer srv.Close()

	hook := apiKeyAuth(srv.URL+"/", options{acceptAPIKeys: true, httpClient: srv.Client()})
	ctx, err := hook(context.Background(), "key-1")
	if err != nil {
		t.Fatal(err)
	}
	if gotKey != "key-1" {
		t.Fatalf("X-API-KEY = %q, want key-1", gotKey)
	}
	if ctx == nil {
		t.Fatal("no context returned")
	}
}

func TestIntrospectRejectsAnInvalidKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	hook := apiKeyAuth(srv.URL, options{acceptAPIKeys: true, httpClient: srv.Client()})
	_, err := hook(context.Background(), "bad")
	if !errors.Is(err, ErrInvalidAPIKey) {
		t.Fatalf("err = %v, want ErrInvalidAPIKey", err)
	}
}

// Regression for TheTree#227: only 401/403 mean the key was rejected. An
// IdentityX outage or rate limit must be ErrIntrospectionFailed (503,
// retryable), never ErrInvalidAPIKey (401, "your key is revoked").
func TestIntrospectStatusMapping(t *testing.T) {
	cases := []struct {
		status int
		want   error
	}{
		{http.StatusUnauthorized, ErrInvalidAPIKey},
		{http.StatusForbidden, ErrInvalidAPIKey},
		{http.StatusTooManyRequests, ErrIntrospectionFailed},
		{http.StatusInternalServerError, ErrIntrospectionFailed},
		{http.StatusBadGateway, ErrIntrospectionFailed},
		{http.StatusServiceUnavailable, ErrIntrospectionFailed},
		{http.StatusGatewayTimeout, ErrIntrospectionFailed},
		{http.StatusNotFound, ErrIntrospectionFailed},
	}
	for _, tc := range cases {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(`{"title":"nope"}`))
			}))
			defer srv.Close()

			hook := apiKeyAuth(srv.URL, options{acceptAPIKeys: true, httpClient: srv.Client()})
			_, err := hook(context.Background(), "valid-key")
			if !errors.Is(err, tc.want) {
				t.Fatalf("status %d: err = %v, want %v", tc.status, err, tc.want)
			}
			other := ErrInvalidAPIKey
			if errors.Is(tc.want, ErrInvalidAPIKey) {
				other = ErrIntrospectionFailed
			}
			if errors.Is(err, other) {
				t.Fatalf("status %d: err = %v matches both sentinels", tc.status, err)
			}
		})
	}
}

// The unread error body is drained, so the next introspection reuses the
// keep-alive connection instead of dialing a new one.
func TestIntrospectReusesTheConnectionAfterARejection(t *testing.T) {
	var conns atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(strings.Repeat("x", 8<<10)))
	}))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()

	hook := apiKeyAuth(srv.URL, options{acceptAPIKeys: true, httpClient: srv.Client()})
	for range 3 {
		_, err := hook(context.Background(), "bad")
		if !errors.Is(err, ErrInvalidAPIKey) {
			t.Fatalf("err = %v, want ErrInvalidAPIKey", err)
		}
	}
	if n := conns.Load(); n != 1 {
		t.Fatalf("opened %d connections for 3 introspections, want 1", n)
	}
}

func TestAPIKeysRefusedByDefault(t *testing.T) {
	hook := apiKeyAuth("http://unused.invalid", options{})
	_, err := hook(context.Background(), "any")
	if !errors.Is(err, ErrAPIKeysNotAccepted) {
		t.Fatalf("err = %v, want ErrAPIKeysNotAccepted", err)
	}
}
