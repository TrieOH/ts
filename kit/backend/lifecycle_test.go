package backend

import (
	"context"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

// Regression for TheTree#210: on a stop signal, serve must not return
// (and so boot must not close the DB pool) while a request is still in
// its handler.
func TestServeWaitsForInFlightRequests(t *testing.T) {
	inHandler, release := make(chan struct{}), make(chan struct{})
	var handlerDone atomic.Bool
	srv := newServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(inHandler)
		<-release
		handlerDone.Store(true)
		w.WriteHeader(http.StatusNoContent)
	}), "0")
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	stopCtx, stop := context.WithCancel(context.Background())
	defer stop()
	served := make(chan error, 1)
	go func() { served <- serve(stopCtx, srv, ln, "test") }()

	gotStatus := make(chan int, 1)
	go func() {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+ln.Addr().String(), nil)
		if err != nil {
			gotStatus <- 0
			return
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			gotStatus <- 0
			return
		}
		_ = resp.Body.Close()
		gotStatus <- resp.StatusCode
	}()

	<-inHandler
	stop() // SIGTERM

	select {
	case err := <-served:
		close(release)
		t.Fatalf("serve returned (%v) while a request was still in its handler", err)
	case <-time.After(200 * time.Millisecond):
	}

	close(release)
	select {
	case err := <-served:
		if err != nil {
			t.Fatalf("serve = %v, want nil after a clean drain", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve didn't return after the request finished")
	}
	if !handlerDone.Load() {
		t.Fatal("serve returned before the handler finished")
	}
	if status := <-gotStatus; status != http.StatusNoContent {
		t.Fatalf("in-flight request got status %d, want 204", status)
	}
}

// A listener that fails for another reason than shutdown is reported, not
// swallowed.
func TestServeReturnsServeErrors(t *testing.T) {
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = ln.Close()
	err = serve(context.Background(), newServer(http.NewServeMux(), "0"), ln, "test")
	if err == nil {
		t.Fatal("serve on a closed listener = nil, want the accept error")
	}
}

func TestNewServerTimeouts(t *testing.T) {
	srv := newServer(http.NewServeMux(), "8080")

	if srv.Addr != ":8080" {
		t.Fatalf("addr = %q, want :8080", srv.Addr)
	}
	if srv.ReadTimeout != 30*time.Second || srv.WriteTimeout != 60*time.Second || srv.IdleTimeout != 120*time.Second {
		t.Fatalf("timeouts = %v/%v/%v, want 30s/60s/120s", srv.ReadTimeout, srv.WriteTimeout, srv.IdleTimeout)
	}
}
