package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
)

// keyServer answers /who with the client's key in project "a", and counts
// how often a key is looked up.
func keyServer(t *testing.T, rl RateLimit) (send func(ip, key string) *httptest.ResponseRecorder, lookups *int) {
	t.Helper()
	lookups = new(int)
	h := testRouter(t, routerConfig{
		RateLimit: rl,
		KeyProject: func(_ context.Context, key string) (string, bool) {
			*lookups++
			return "a", key == "key-a"
		},
		Routes: func(r *chi.Mux) {
			r.Get("/who", func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get(clientIPKeyHeader) != "" || r.Header.Get(clientIPHeader) != "" {
					t.Error("the X-Client-IP headers reached the handler")
				}
				_, _ = w.Write([]byte(ClientFrom(r.Context()).Key("a")))
			})
		},
	})
	return func(ip, key string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/who", http.NoBody)
		req.RemoteAddr = "203.0.113.7:1234"
		req.Header.Set(clientIPHeader, ip)
		if key != "" {
			req.Header.Set(clientIPKeyHeader, key)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}, lookups
}

func TestOnlyAProjectKeyNamesTheClientIP(t *testing.T) {
	cases := []struct{ name, ip, key, want string }{
		{"valid key", "198.51.100.9", "key-a", "a|198.51.100.9"},
		{"IPv6 counts by /64", "2001:db8:1:2::9", "key-a", "a|2001:db8:1:2::/64"},
		{"wrong key", "198.51.100.9", "guess", "203.0.113.7"},
		{"no key", "198.51.100.9", "", "203.0.113.7"},
		{"not an IP", "nope", "key-a", "203.0.113.7"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			send, _ := keyServer(t, RateLimit{})
			if got := send(tc.ip, tc.key).Body.String(); got != tc.want {
				t.Fatalf("client = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAClaimedIPCountsOnlyInItsOwnProject(t *testing.T) {
	c := Client{Peer: "203.0.113.7", Project: "a", IP: "198.51.100.9"}
	for project, want := range map[string]string{"a": "a|198.51.100.9", "b": "203.0.113.7", "": "203.0.113.7"} {
		if got := c.Key(project); got != want {
			t.Errorf("Key(%q) = %q, want %q", project, got, want)
		}
	}
	if got := (Client{Peer: "203.0.113.7"}).Key(""); got != "203.0.113.7" {
		t.Errorf("no project: Key = %q", got)
	}
}

func TestAProjectsUsersHaveTheirOwnLimits(t *testing.T) {
	send, lookups := keyServer(t, RateLimit{RPS: 0.001, Burst: 1, ProjectRPS: 0.001, ProjectBurst: 2})
	steps := []struct {
		ip   string
		want int
	}{
		{"198.51.100.1", http.StatusOK},
		{"198.51.100.1", http.StatusTooManyRequests}, // that user's limit
		{"198.51.100.2", http.StatusOK},
		{"198.51.100.3", http.StatusTooManyRequests}, // the project's limit
	}
	for i, s := range steps {
		if got := send(s.ip, "key-a").Code; got != s.want {
			t.Fatalf("step %d: status %d, want %d", i, got, s.want)
		}
	}
	if *lookups != 1 {
		t.Errorf("the key was looked up %d times, want 1", *lookups)
	}
}

func TestGuessingKeysIsLimitedByAddress(t *testing.T) {
	send, lookups := keyServer(t, RateLimit{RPS: 0.001, Burst: 3})
	for i := range 50 {
		send("198.51.100."+strconv.Itoa(i), "guess-"+strconv.Itoa(i))
	}
	if *lookups != 3 {
		t.Fatalf("%d keys were looked up, want 3", *lookups)
	}
}

func TestARevokedKeyIsForgotten(t *testing.T) {
	now := time.Unix(0, 0)
	valid := true
	l := newClientLimits(RateLimit{Disabled: true}, func(context.Context, string) (string, bool) { return "a", valid })
	l.now = func() time.Time { return now }
	project := func() string {
		ctx := context.WithValue(t.Context(), ipClaimKey{}, ipClaim{ip: "198.51.100.9", key: "k"})
		c, _ := l.admit(httptest.NewRequestWithContext(ctx, http.MethodGet, "/", http.NoBody))
		return c.Project
	}
	if project() != "a" {
		t.Fatal("a valid key wasn't accepted")
	}
	valid = false
	now = now.Add(keyProjectTTL)
	if got := project(); got != "" {
		t.Fatalf("project = %q after the key was revoked", got)
	}
}

// What is stored of a client is what the limits count it by: its server names
// it only in its own project, and a Worker's shared address is nobody's.
func TestClientAddress(t *testing.T) {
	named := Client{Peer: "192.0.2.50:5555", Project: "a", IP: "198.51.100.4"}
	throughWorker := Client{Peer: "2a06:98c0:3600::103", Project: "a", IP: "198.51.100.4"}
	for name, tc := range map[string]struct {
		client        Client
		project, want string
	}{
		"its server's own users":    {named, "a", "198.51.100.4"},
		"another project":           {named, "b", "192.0.2.50"},
		"no project":                {named, "", "192.0.2.50"},
		"a Worker, in its project":  {throughWorker, "a", "198.51.100.4"},
		"a Worker, anywhere else":   {throughWorker, "b", ""},
		"IPv4 written as IPv6":      {Client{Peer: "::ffff:203.0.113.7"}, "", "203.0.113.7"},
		"no request, like in a job": {Client{}, "", ""},
	} {
		if got := tc.client.Address(tc.project); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestUserAgentCanBeStored(t *testing.T) {
	got := userAgent("Mozilla\x00/5.0\xff " + strings.Repeat("é", 600))
	if strings.ContainsRune(got, 0) || !utf8.ValidString(got) || len([]rune(got)) != maxUserAgent {
		t.Errorf("user agent not cleaned: %q", got)
	}
}
