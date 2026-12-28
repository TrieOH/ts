package netguard

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

func TestIsPublic(t *testing.T) {
	for addr, want := range map[string]bool{
		"8.8.8.8":          true,
		"2606:4700::1111":  true,
		"127.0.0.1":        false,
		"::1":              false,
		"10.1.2.3":         false,
		"172.16.0.1":       false,
		"192.168.1.1":      false,
		"169.254.169.254":  false,
		"100.64.0.1":       false,
		"0.0.0.0":          false,
		"fc00::1":          false,
		"fe80::1":          false,
		"::ffff:127.0.0.1": false,
		"64:ff9b::a00:1":   false,
	} {
		if got := IsPublic(netip.MustParseAddr(addr)); got != want {
			t.Errorf("IsPublic(%s) = %v, want %v", addr, got, want)
		}
	}
}

func TestCheckURL(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://app.example.com/webhooks":             true,
		"https://8.8.8.8/hook":                         true,
		"http://app.example.com/webhooks":              false,
		"https://127.0.0.1:6062/debug/pprof/goroutine": false,
		"https://[::1]/hook":                           false,
		"https://169.254.169.254/latest/meta-data":     false,
		"https://localhost/hook":                       false,
		"https://api.localhost/hook":                   false,
		"https://metadata.google.internal/":            false,
		"https://intranet/hook":                        false,
		"https:///nohost":                              false,
	} {
		err := Trusted{}.CheckURL(raw)
		if ok && err != nil {
			t.Errorf("CheckURL(%q) = %v, want nil", raw, err)
		}
		if !ok && !errors.Is(err, ErrNotPublic) {
			t.Errorf("CheckURL(%q) = %v, want ErrNotPublic", raw, err)
		}
	}
}

// The client must not reach a loopback server even when the URL got past
// CheckURL (e.g. a public name that resolves to 127.0.0.1).
func TestClientRefusesLoopback(t *testing.T) {
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("internal-secret-body"))
	}))
	defer internal.Close()

	status, body, err := get(t, Trusted{}, internal.URL)
	if err == nil {
		t.Fatalf("reached %s: status %d %q", internal.URL, status, body)
	}
	if !errors.Is(err, ErrNotPublic) {
		t.Fatalf("err = %v, want ErrNotPublic", err)
	}
}

func TestTrustedHosts(t *testing.T) {
	tr, err := ParseTrusted(" univents , 10.0.0.0/8,172.18.0.5 ")
	if err != nil {
		t.Fatal(err)
	}
	for raw, ok := range map[string]bool{
		"http://univents:8080/webhooks/payssage": true,
		"https://univents/webhooks":              true,
		"http://10.1.2.3/hook":                   true,
		"http://172.18.0.5/hook":                 true,
		"http://172.18.0.6/hook":                 false,
		"http://payssage-db:5432/":               false,
		"http://127.0.0.1:6062/debug/pprof/":     false,
		"ftp://univents/":                        false,
	} {
		err := tr.CheckURL(raw)
		if ok != (err == nil) {
			t.Errorf("CheckURL(%q) = %v, want ok=%v", raw, err, ok)
		}
	}
	_, err = ParseTrusted("10.0.0.0/99")
	if err == nil {
		t.Error("ParseTrusted accepted a bad CIDR")
	}
}

// A trusted hostname reaches an internal server; the same server by IP
// stays blocked.
func TestClientTrustedHostReachesInternal(t *testing.T) {
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer internal.Close()
	_, port, _ := net.SplitHostPort(internal.Listener.Addr().String())

	tr, _ := ParseTrusted("localhost")
	_, body, err := get(t, tr, "http://localhost:"+port)
	if err != nil || body != "ok" {
		t.Fatalf("trusted host answered %q, %v", body, err)
	}
	_, _, err = get(t, tr, internal.URL)
	if !errors.Is(err, ErrNotPublic) {
		t.Fatalf("untrusted IP: err = %v, want ErrNotPublic", err)
	}
}

func get(t *testing.T, trusted Trusted, url string) (status int, body string, err error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := trusted.NewClient(5 * time.Second).Do(req)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw), err
}
