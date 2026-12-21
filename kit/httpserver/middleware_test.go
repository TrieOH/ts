package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

type identityKey struct{}

func TestRealIPUsesCloudflareClientIP(t *testing.T) {
	cases := []struct {
		name, peer, cf, xff, want string
	}{
		{"CF-Connecting-IP wins", "10.0.0.2:40000", "198.51.100.1", "", "198.51.100.1"},
		{"X-Forwarded-For ignored", "10.0.0.2:40000", "", "198.51.100.2", "10.0.0.2"},
		{"no header: port stripped", "203.0.113.7:51234", "", "", "203.0.113.7"},
		{"garbage header: peer", "127.0.0.1:40000", "not-an-ip", "", "127.0.0.1"},
		{"ipv6 peer: port stripped", "[2001:db8::1]:443", "", "", "2001:db8::1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			h := realIP("", "CF-Connecting-IP")(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.RemoteAddr }))
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)
			req.RemoteAddr = tc.peer
			if tc.cf != "" {
				req.Header.Set("CF-Connecting-IP", tc.cf)
			}
			if tc.xff != "" {
				req.Header.Set("X-Forwarded-For", tc.xff)
			}
			h.ServeHTTP(httptest.NewRecorder(), req)
			if got != tc.want {
				t.Fatalf("RemoteAddr = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRealIPReadsOnlyTheConfiguredHeader(t *testing.T) {
	cases := []struct {
		name, header, want string
	}{
		{"empty: a client's header is ignored", "", "203.0.113.7"},
		{"none: a client's header is ignored", "none", "203.0.113.7"},
		{"own proxy: its header wins", "X-Real-IP", "198.51.100.2"},
		{"a list of IPs: peer", "X-Forwarded-For", "203.0.113.7"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			h := realIP("", tc.header)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.RemoteAddr }))
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", http.NoBody)
			req.RemoteAddr = "203.0.113.7:51234"
			req.Header.Set("CF-Connecting-IP", "198.51.100.1")
			req.Header.Set("X-Real-IP", "198.51.100.2")
			req.Header.Set("None", "198.51.100.5")
			req.Header.Set("X-Forwarded-For", "198.51.100.3, 198.51.100.4")
			h.ServeHTTP(httptest.NewRecorder(), req)
			if got != tc.want {
				t.Fatalf("RemoteAddr = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRealIPTrustsXClientIPOnlyWithTheSecret(t *testing.T) {
	const secret = "s3cret-s3cret-s3cret-s3cret-s3cret"
	cases := []struct {
		name, sent, want string
	}{
		{"right secret: the front's user", secret, "198.51.100.9"},
		{"wrong secret: Cloudflare's client", "guess", "203.0.113.1"},
		{"no secret: Cloudflare's client", "", "203.0.113.1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got, leaked string
			h := realIP(secret, "CF-Connecting-IP")(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				got, leaked = r.RemoteAddr, r.Header.Get(clientIPSecretHeader)
			}))
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)
			req.Header.Set("CF-Connecting-IP", "203.0.113.1")
			req.Header.Set(clientIPHeader, "198.51.100.9")
			if tc.sent != "" {
				req.Header.Set(clientIPSecretHeader, tc.sent)
			}
			h.ServeHTTP(httptest.NewRecorder(), req)
			if got != tc.want {
				t.Fatalf("RemoteAddr = %q, want %q", got, tc.want)
			}
			if leaked != "" {
				t.Fatal("the secret header reached the handler")
			}
		})
	}
}

func TestLimiterKeyGroupsIPv6By64(t *testing.T) {
	cases := map[string]string{
		"203.0.113.7": "203.0.113.7",
		"2804:299c:110a:e400:cc96:8d63:9ee4:9ca8": "2804:299c:110a:e400::/64",
		"2804:299c:110a:e400::1":                  "2804:299c:110a:e400::/64",
		"not-an-ip":                               "not-an-ip",
	}
	for in, want := range cases {
		if got := limiterKey(in); got != want {
			t.Errorf("limiterKey(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestRateLimitKeysPerClientNotConnection — a client reconnecting from a
// new port shares its bucket.
func TestRateLimitKeysPerClientNotConnection(t *testing.T) {
	h := testRouter(t, routerConfig{RateLimit: RateLimit{RPS: 0.001, Burst: 1}})
	codes := make([]int, 0, 2)
	for _, port := range []string{"1111", "2222"} {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/health", nil)
		req.RemoteAddr = "203.0.113.7:" + port
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		codes = append(codes, rec.Code)
	}
	if codes[0] != http.StatusOK || codes[1] != http.StatusTooManyRequests {
		t.Fatalf("codes = %v, want [200 429]", codes)
	}
}

func TestRateLimiterSweepsIdleClients(t *testing.T) {
	now := time.Unix(0, 0)
	rl := newRateLimiter(RateLimit{RPS: 1, Burst: 1})
	rl.now = func() time.Time { return now }

	rl.allow("a")
	rl.allow("b")
	now = now.Add(limiterIdleTTL + time.Second)
	rl.allow("c")

	if len(rl.clients) != 1 || rl.clients["c"] == nil {
		t.Fatalf("clients = %v, want only c", rl.clients)
	}
}

// TestLogsCarryGeneratedRequestID — a request without X-Request-ID is
// logged under the ID the harness minted and returned.
func TestLogsCarryGeneratedRequestID(t *testing.T) {
	var logged bytes.Buffer
	h := requestID(logs(slog.New(slog.NewJSONHandler(&logged, nil)), nil)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/x", nil))

	id := rec.Header().Get(requestIDHeader)
	var entry map[string]any
	err := json.Unmarshal(logged.Bytes(), &entry)
	if id == "" || err != nil || entry["request_id"] != id {
		t.Fatalf("response id %q, log %q", id, logged.String())
	}
}

func TestRequestIDRejectsUnsafeValues(t *testing.T) {
	cases := map[string]bool{
		"abc-123":                    true,
		"":                           false,
		"has space":                  false,
		"line\nbreak":                false,
		strings.Repeat("a", 129):     false,
		"0190f6e4-7c1a-7000-8000-01": true,
	}
	for in, keep := range cases {
		h := requestID(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)
		req.Header[http.CanonicalHeaderKey(requestIDHeader)] = []string{in}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if got := rec.Header().Get(requestIDHeader); (got == in) != keep {
			t.Fatalf("X-Request-ID %q → %q, keep = %v", in, got, keep)
		}
	}
}

// TestStatusWriterFlushes — streaming handlers behind logs/metrics can
// still flush through http.ResponseController.
func TestStatusWriterFlushes(t *testing.T) {
	rec := httptest.NewRecorder()
	h := logs(slog.New(slog.DiscardHandler), nil)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		err := http.NewResponseController(w).Flush()
		if err != nil {
			t.Fatalf("flush: %v", err)
		}
	}))
	h.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil))
	if !rec.Flushed {
		t.Fatalf("recorder not flushed")
	}
}

func TestAuthenticatorsPrimitives(t *testing.T) {
	p := Authenticators{
		JWT: func(ctx context.Context, token string) (context.Context, error) {
			return context.WithValue(ctx, identityKey{}, "jwt:"+token), nil
		},
		APIKey: func(ctx context.Context, key string) (context.Context, error) {
			if key != "good" {
				return ctx, errBadKey
			}
			return context.WithValue(ctx, identityKey{}, "key:"+key), nil
		},
	}.Primitives()

	cases := []struct {
		name    string
		mw      func(http.Handler) http.Handler
		headers map[string]string
		status  int
		who     string
	}{
		{"jwt ok", p.JWT, map[string]string{"Authorization": "Bearer t1"}, 200, "jwt:t1"},
		{"jwt missing", p.JWT, nil, 401, ""},
		{"jwt empty bearer", p.JWT, map[string]string{"Authorization": "Bearer "}, 401, ""},
		{"api key ok", p.APIKey, map[string]string{"X-API-Key": "good"}, 200, "key:good"},
		{"api key rejected", p.APIKey, map[string]string{"X-API-Key": "bad"}, 401, ""},
		{"any prefers api key", p.Any, map[string]string{"X-API-Key": "good", "Authorization": "Bearer t1"}, 200, "key:good"},
		{"any via jwt", p.Any, map[string]string{"Authorization": "Bearer t1"}, 200, "jwt:t1"},
		{"any with nothing", p.Any, nil, 401, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var who string
			h := tc.mw(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				who, _ = r.Context().Value(identityKey{}).(string)
			}))
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.status || who != tc.who {
				t.Fatalf("got (%d, %q), want (%d, %q)", rec.Code, who, tc.status, tc.who)
			}
		})
	}
}

// TestRealtimeStaysOutOfLatency — an SSE or WebSocket request lasts as long
// as the client stays, so it's counted but never timed.
func TestRealtimeStaysOutOfLatency(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	c, err := newCollectors(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	h := metrics(c, nil)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))

	for _, head := range []map[string]string{
		{"Accept": "text/event-stream"},
		{"Upgrade": "websocket", "Connection": "Upgrade"},
		{},
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/stream", nil)
		for k, v := range head {
			req.Header.Set(k, v)
		}
		h.ServeHTTP(httptest.NewRecorder(), req)
	}

	got := collectMetrics(t, reader)
	requests := got["http_requests_total"].Data.(metricdata.Sum[int64]).DataPoints
	if len(requests) != 1 || requests[0].Value != 3 {
		t.Fatalf("request series = %+v, want one series of 3", requests)
	}
	timed := got["http_request_duration_seconds"].Data.(metricdata.Histogram[float64]).DataPoints
	if len(timed) != 1 || timed[0].Count != 1 {
		t.Fatalf("timed requests = %+v, want 1 (only the plain one)", timed)
	}
}
