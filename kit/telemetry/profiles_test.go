package telemetry

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime/pprof"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestProfilesAreSentAtShutdown: a run shorter than the time between uploads
// still sends its CPU and memory profiles, with the service, the version and
// the credentials.
func TestProfilesAreSentAtShutdown(t *testing.T) {
	var mu sync.Mutex
	var names []string
	memory := false
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		user, password, _ := r.BasicAuth()
		if r.URL.Path != "/ingest" || user != "42" || password != "secret" {
			t.Errorf("got %s as %q", r.URL.Path, user)
		}
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		names = append(names, r.URL.Query().Get("name"))
		memory = memory || strings.Contains(string(body), "alloc_space")
	}))
	defer srv.Close()
	t.Setenv(profilesAddress, srv.URL)
	t.Setenv(profilesUser, "42")
	t.Setenv(profilesPassword, "secret")
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "service.version=v1.2.3")
	t.Setenv("OTEL_SERVICE_NAME", "app-container")

	shutdown, err := Start(t.Context(), "app")
	if err != nil {
		t.Fatal(err)
	}
	err = shutdown(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(names) < 2 || !memory {
		t.Fatalf("got %d uploads, memory %t; want the CPU and the memory", len(names), memory)
	}
	for _, name := range names {
		if !strings.HasPrefix(name, "app-container") || !strings.Contains(name, "service_version=v1.2.3") {
			t.Errorf("profile of %q, want app-container at v1.2.3", name)
		}
	}
}

// TestShutdownDoesNotWaitForProfiles: an upload that hangs can't hold the
// process longer than its caller allows.
func TestShutdownDoesNotWaitForProfiles(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)
	t.Setenv(profilesAddress, srv.URL)
	shutdown, err := Start(t.Context(), "app")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if shutdown(ctx) == nil {
		t.Error("shutdown said it sent profiles it didn't")
	}
}

// TestProfiledNamesTheOperation: the CPU samples of an operation carry its name.
func TestProfiledNamesTheOperation(t *testing.T) {
	Profiled(t.Context(), "GetEvent", func(ctx context.Context) {
		if got, _ := pprof.Label(ctx, "operation"); got != "GetEvent" {
			t.Errorf("operation = %q", got)
		}
	})
}
