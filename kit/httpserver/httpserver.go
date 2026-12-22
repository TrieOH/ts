// Package httpserver is the HTTP layer shared by every TrieOH backend: the
// standard router skeleton (middleware stack, /health, OpenTelemetry
// wrapping), the strict stack, the auth primitives and the per-operation
// chains derived from the spec, and the problem writer.
// The process lifecycle lives in lib/backend. Telemetry is pushed
// over OTLP (see lib/telemetry); nothing is scraped from the process.
package httpserver

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/TrieOH/ts/kit/errx"
	"github.com/TrieOH/ts/kit/httpcache"
	"github.com/TrieOH/ts/kit/telemetry"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric/noop"
	semconv "go.opentelemetry.io/otel/semconv/v1.21.0"
	"go.opentelemetry.io/otel/trace"
)

// Config is what the router skeleton needs from a backend.
type Config struct {
	AppName            string
	CorsAllowedOrigins string
	CorsAllowedHeaders string
	// RateLimit configures the per-client rate limiter. The zero value
	// keeps the historical defaults (400 rps, burst 20).
	RateLimit RateLimit
	// ClientIPSecret lets a trusted front name its user's IP (see realIP).
	// Empty: X-Client-IP is never read.
	ClientIPSecret string
	// KeyProject lets a customer's server name its user's IP: it sends its
	// project's API key in X-Client-IP-Key next to X-Client-IP. Nil, the key
	// is never read.
	KeyProject KeyProject
	// ClientIPHeader is the header a proxy in front of the backend sets to the
	// client's IP (see realIP). Empty or "none": only the connection's
	// address counts.
	ClientIPHeader string
	// OpenAPISpec, when set, is served at GET /docs/openapi.yml — the
	// service's OpenAPI 3.1 specification (the same content as
	// api/<svc>/api-spec.yml), for docs tooling to fetch and render.
	OpenAPISpec []byte
	// Problems documents the Backend's problem types, served at
	// GET /problems/{slug} (ADR-0019).
	Problems []ProblemDoc
}

// RateLimit is the per-client (real IP) token bucket. It limits per process:
// with several instances each has its own bucket, so an edge rate limit is
// the global limit and this one is a backstop.
type RateLimit struct {
	Disabled bool
	RPS      float64
	Burst    int
	// ProjectRPS and ProjectBurst limit all of one project's named clients
	// together (see Config.KeyProject): its server says who they are, so it
	// could make up as many as it likes.
	ProjectRPS   float64
	ProjectBurst int
}

func (rl RateLimit) withDefaults() RateLimit {
	if rl.RPS <= 0 {
		rl.RPS = 400
	}
	if rl.Burst <= 0 {
		rl.Burst = 20
	}
	if rl.ProjectRPS <= 0 {
		rl.ProjectRPS = 1000
	}
	if rl.ProjectBurst <= 0 {
		rl.ProjectBurst = 200
	}
	return rl
}

// cleanCSV splits a comma-separated env value, trims whitespace, and drops
// empty entries.
func cleanCSV(s string) []string {
	out := make([]string, 0)
	for part := range strings.SplitSeq(s, ",") {
		if v := strings.TrimSpace(part); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// health is the liveness probe: if it answers, the process is alive.
func health(service string) http.HandlerFunc {
	body, _ := json.Marshal(struct {
		Status  string `json:"status"`
		Service string `json:"service"`
	}{"ok", service})
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	}
}

// spanRouteNameMiddleware renames the root span to "METHOD /route-template"
// once chi finishes routing, and records the matched route. otelhttp only
// renames a span when r.Pattern is set, which net/http's ServeMux fills in
// but chi never does — without this every trace is just named "GET"/"PATCH".
// Registered outermost so it runs even when a deeper middleware short-circuits.
func spanRouteNameMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		if span := trace.SpanFromContext(r.Context()); span.IsRecording() {
			if pattern := chi.RouteContext(r.Context()).RoutePattern(); pattern != "" {
				span.SetName(r.Method + " " + pattern)
				span.SetAttributes(semconv.HTTPRoute(pattern))
			} else {
				// No route matched (404): mirror the metrics middleware's
				// "not_found" label so untracked traffic is searchable
				// (resolveRoutePattern returns "not_found" for empty patterns).
				span.SetName(r.Method + " not_found")
			}
		}
	})
}

// NewRouter builds the standard router skeleton: chi with the standard
// middleware stack and /health, /problems and /docs. The backend mounts its
// own routes on the returned mux; the returned handler serves the mux
// wrapped in OpenTelemetry instrumentation that skips /health and OPTIONS.
func NewRouter(cfg Config) (*chi.Mux, http.Handler) {
	r := chi.NewRouter()

	r.Use(spanRouteNameMiddleware)
	for _, mw := range stack(cfg) {
		r.Use(mw)
	}

	r.Get("/health", health(cfg.AppName))
	if len(cfg.Problems) > 0 {
		r.Get("/problems/{slug}", serveProblemDocs(cfg.Problems))
	}

	if len(cfg.OpenAPISpec) > 0 {
		spec := cfg.OpenAPISpec
		r.Get("/docs/openapi.yml", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/yaml")
			httpcache.Deploy(w)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(spec)
		})
	}

	opts := []otelhttp.Option{
		// Traces only. otelhttp's http_server_request_duration_seconds had no
		// route, just the method, and duplicated the harness's own per-route
		// http_request_duration_seconds (metrics), which also keeps realtime
		// streams out of the latency histogram.
		otelhttp.WithMeterProvider(noop.NewMeterProvider()),
		// Name spans from the start (method + path) so even 404s/unmatched
		// routes are distinguishable; spanRouteNameMiddleware upgrades the
		// name to the route template once chi has matched it.
		otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string {
			return r.Method + " " + r.URL.Path
		}),
		otelhttp.WithFilter(func(r *http.Request) bool {
			return r.URL.Path != "/health" && r.URL.Path != "/docs/openapi.yml"
		}),
		// CORS preflights are noise: don't trace OPTIONS at all.
		otelhttp.WithFilter(func(r *http.Request) bool {
			return r.Method != http.MethodOptions
		}),
	}
	return r, otelhttp.NewHandler(r, "http.server", opts...)
}

// realtime reports whether r opens a long-lived stream (SSE or a WebSocket).
// Its handler returns when the client leaves, so its time says nothing about
// latency and would swamp every percentile it lands in.
func realtime(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket") ||
		strings.Contains(r.Header.Get("Accept"), "text/event-stream")
}

var (
	collectorsOnce sync.Once
	collectorsVal  *httpCollectors
	errCollectors  error
)

func collectors() (*httpCollectors, error) {
	collectorsOnce.Do(func() {
		collectorsVal, errCollectors = newCollectors(otel.Meter("lib/httpserver"))
	})
	return collectorsVal, errCollectors
}

// stack is the standard middleware stack shared by every backend.
func stack(cfg Config) []func(http.Handler) http.Handler {
	skipLog := []string{"/health", "/docs/openapi.yml"}

	collectors, err := collectors()
	if err != nil {
		errx.Exit(err, "Failed to create collectors")
	}

	return []func(http.Handler) http.Handler{
		realIP(cfg.ClientIPSecret, cfg.ClientIPHeader),
		requestID,
		logs(telemetry.Log(), skipLog),
		metrics(collectors, []string{"/health"}),
		recoverer(telemetry.Log()),
		timeout(60 * time.Second),
		maxBodySize(1 << 20),
		httpcache.Middleware,
		newClientLimits(cfg.RateLimit.withDefaults(), cfg.KeyProject).middleware,
		CORS(cfg.CorsAllowedOrigins, cfg.CorsAllowedHeaders),
	}
}
