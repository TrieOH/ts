// Package backend is the kit every Backend boots from (ADR-0014). A Backend
// declares what it is — name, spec, server settings, the shared modules it
// uses, and a Build function — and Run does the rest: the process lifecycle,
// the modules in the listed order, the router frame (lib/httpserver), Build,
// and the shutdown of every module in reverse order.
//
//	errx.Exit(backend.Run(backend.App{
//		Name:    "payssage",
//		Spec:    spec.OpenAPISpec,
//		Server:  cfg.Server,
//		CORS:    cfg.CORS,
//		Modules: []backend.Module{postgres.Module(...), identityx.Module(...), jobs.Module(...)},
//		Build:   build(cfg),
//	}), "payssage exited with error")
//
// There is no dependency sorting and no reflection: the module list is the
// boot order, and Deps is a plain struct.
package backend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"

	libconfig "github.com/TrieOH/ts/kit/config"
	"github.com/TrieOH/ts/kit/email"
	"github.com/TrieOH/ts/kit/httpserver"
	libjobs "github.com/TrieOH/ts/kit/jobs"
	"github.com/TrieOH/ts/kit/jobs/httpjobs"
	"github.com/TrieOH/ts/kit/openapispec"
	"github.com/TrieOH/ts/kit/telemetry"
	"github.com/TrieOH/ts/kit/validator"

	idx "github.com/TrieOH/TheTree/sdk/go/IdentityX"

	fp "github.com/MintzyG/problematic"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// App is what a Backend declares about itself.
type App struct {
	Name string
	Spec []byte
	// Operations are Spec's operations, read when the Backend was generated
	// (its problems.Operations). Nil, Run parses Spec for them, which costs
	// about 60 ms of CPU on a 500 KB spec: a second of boot on 1/16 vCPU.
	Operations []openapispec.Operation
	Server     libconfig.Server
	CORS       libconfig.CORS
	// Modules open in the listed order and close in reverse.
	Modules []Module
	Build   BuildFunc
	// Errors answers every error with its problem (ADR-0019): the
	// Backend's generated problems.Mapper around its own switch. Nil, every
	// error is a generic 500.
	Errors fp.ErrorMapper
	// Problems documents the Backend's problem types (its generated
	// problems.Docs), served at GET /problems/{slug}.
	Problems []httpserver.ProblemDoc
}

// BuildFunc wires the Backend's own code: repos, services, handlers,
// Backend-only infrastructure and boot checks. It receives the router frame
// (CORS, rate limit, /health, /docs already in place) and mounts its strict
// server and any raw routes on it. An error stops the boot.
type BuildFunc func(ctx context.Context, d *Deps, r chi.Router) error

// Close releases what a module opened. Run calls it once, in reverse module
// order, after serving stops (or when a later boot step fails).
type Close func(ctx context.Context) error

// NoClose is the Close of a module that holds nothing to release.
func NoClose(context.Context) error { return nil }

// Module opens one piece of shared infrastructure into Deps.
type Module struct {
	Name string
	Open func(ctx context.Context, d *Deps) (Close, error)
}

// Deps is everything the modules opened. A field stays nil when its module
// is not listed.
type Deps struct {
	// postgres: the pool. The Backend makes its sqlc.DB of it.
	DB *pgxpool.Pool

	// identityx: the SDK client and the auth primitives built on it.
	IDX *IdentityX

	// email: the SMTP client (it satisfies email.Sender).
	Email *email.Client

	// jobs: queue right away; hand over the features with Start in Build.
	Jobs Jobs

	// KeyProject answers which IdentityX project an API key belongs to, so
	// that project's server can name its users' IPs. The identityx module
	// sets it; IdentityX sets its own in Build.
	KeyProject httpserver.KeyProject

	// ops is the spec's operations, read once by Run.
	ops []openapispec.Operation
}

// IdentityX is what the identityx module provides: the SDK client and the
// auth primitives every IdentityX consumer authenticates requests with.
type IdentityX struct {
	Client *idx.Client
	Auth   httpserver.Primitives
}

// Jobs is the job manager the jobs module provides. Queueing works from the
// moment the module opens; Start hands over what every feature declared and
// begins delivery: the in-process runner, or the /_jobs endpoint the kit
// mounts.
type Jobs interface {
	libjobs.DelayedEnqueuer
	Start(lists ...libjobs.Lister) error
	// Served reports whether delivery began; the kit refuses to start otherwise.
	Served() bool
	// Handler is the /_jobs endpoint, nil when jobs run in-process.
	Handler() http.Handler
	// Command does the one thing the process was started for (JOBS_COMMAND)
	// and reports whether there was one, to stop instead of serving.
	Command(ctx context.Context, out io.Writer) (bool, error)
}

// Chains resolves every spec operation's auth chain from the operation's
// security, enforced by primitives: d.IDX.Auth for IdentityX's consumers,
// IdentityX's own primitives for IdentityX itself. Pass the result to the
// generated openapi.Mount.
func (d *Deps) Chains(primitives httpserver.Primitives) (map[string][]func(http.Handler) http.Handler, error) {
	chains, err := httpserver.Chains(d.ops, primitives)
	if err != nil {
		return nil, fmt.Errorf("resolve auth chains: %w", err)
	}
	return chains, nil
}

// Run boots the Backend and serves until SIGTERM/SIGINT.
func Run(app App) error {
	if app.Build == nil {
		return fmt.Errorf("%s: backend.App.Build is required", app.Name)
	}
	ops, err := prepare(app)
	if err != nil {
		return err
	}
	return boot(app, ops)
}

// prepare reads the spec's operations, and sets how the process answers errors.
func prepare(app App) ([]openapispec.Operation, error) {
	ops := app.Operations
	if ops == nil {
		var err error
		ops, err = openapispec.Operations(app.Spec)
		if err != nil {
			return nil, fmt.Errorf("%s: read the spec: %w", app.Name, err)
		}
	}
	httpserver.UseProblems(app.Errors, app.Server.APIURL)
	httpserver.UseOperationProblems(ops, app.Server.DebugMode)
	return ops, nil
}

// Open puts the Backend together as Run does, and returns what would serve it.
// It's for tests, which send requests to the handler and call closeAll at the
// end: it starts no telemetry and listens on no port.
func Open(ctx context.Context, app App) (handler http.Handler, closeAll Close, err error) {
	validator.SetupValidator()
	ops, err := prepare(app)
	if err != nil {
		return nil, nil, err
	}
	handler, _, shutdown, err := start(ctx, app, ops)
	return handler, shutdown, err
}

// start opens the modules, builds the router through Build, and returns the
// handler and what the modules opened, with the shutdown that closes every module in reverse order.
func start(ctx context.Context, app App, ops []openapispec.Operation) (http.Handler, *Deps, func(context.Context) error, error) {
	d := &Deps{ops: ops}
	closeAll, err := openModules(ctx, d, app.Modules)
	if err != nil {
		return nil, nil, nil, err
	}

	mux, handler := httpserver.NewRouter(httpserver.Config{
		AppName:            app.Name,
		CorsAllowedOrigins: app.CORS.AllowedOrigins,
		CorsAllowedHeaders: app.CORS.AllowedHeaders,
		OpenAPISpec:        app.Spec,
		Problems:           app.Problems,
		ClientIPHeader:     app.Server.ClientIPHeader,
		// Read per request: Build may still set d.KeyProject.
		KeyProject: func(ctx context.Context, rawKey string) (string, bool) {
			if d.KeyProject == nil {
				return "", false
			}
			return d.KeyProject(ctx, rawKey)
		},
		RateLimit: httpserver.RateLimit{
			Disabled:     app.Server.DisableRateLimit,
			RPS:          app.Server.RateLimitRPS,
			Burst:        app.Server.RateLimitBurst,
			ProjectRPS:   app.Server.RateLimitProjectRPS,
			ProjectBurst: app.Server.RateLimitProjectBurst,
		},
	})
	err = build(ctx, app, d, mux)
	if err != nil {
		_ = closeAll(ctx)
		return nil, nil, nil, fmt.Errorf("build: %w", err)
	}
	return handler, d, closeAll, nil
}

// build runs the Backend's Build under its own boot span, then mounts the
// jobs endpoint.
func build(ctx context.Context, app App, d *Deps, r chi.Router) error {
	ctx, span := telemetry.StartSpan(ctx, "boot.build")
	defer span.End()
	err := app.Build(ctx, d, r)
	if err == nil {
		err = mountJobs(d, r)
	}
	endBootStep(span, err)
	return err
}

// openModules opens each module in the listed order. If one fails, the ones
// already open are closed (in reverse) before the error returns. The
// returned Close closes them all, in reverse, joining their errors.
func openModules(ctx context.Context, d *Deps, modules []Module) (func(context.Context) error, error) {
	var closes []namedClose
	closeAll := func(ctx context.Context) error {
		var errs []error
		for _, c := range slices.Backward(closes) {
			err := c.close(ctx)
			if err != nil {
				errs = append(errs, fmt.Errorf("close %s: %w", c.name, err))
			}
		}
		return errors.Join(errs...)
	}
	for _, m := range modules {
		closeFn, err := openModule(ctx, m, d)
		if err != nil {
			_ = closeAll(ctx)
			return nil, fmt.Errorf("open %s: %w", m.Name, err)
		}
		if closeFn != nil {
			closes = append(closes, namedClose{name: m.Name, close: closeFn})
		}
	}
	return closeAll, nil
}

// openModule opens one module under its own boot span, so a boot trace shows
// what each module cost.
func openModule(ctx context.Context, m Module, d *Deps) (Close, error) {
	ctx, span := telemetry.StartSpan(ctx, "boot.module",
		trace.WithAttributes(attribute.String("boot.module", m.Name)))
	defer span.End()
	closeFn, err := m.Open(ctx, d)
	endBootStep(span, err)
	return closeFn, err
}

// endBootStep marks a boot span failed when its step failed.
func endBootStep(span trace.Span, err error) {
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
}

type namedClose struct {
	name  string
	close Close
}

// mountJobs mounts the jobs endpoint when the jobs module is listed. Build
// must have called Start: a Backend that lists the module and never hands
// over its registry would silently drop every job.
func mountJobs(d *Deps, r chi.Router) error {
	if d.Jobs == nil {
		return nil
	}
	if !d.Jobs.Served() {
		return errors.New("jobs module listed but Build never called d.Jobs.Start")
	}
	if h := d.Jobs.Handler(); h != nil {
		r.Method(http.MethodPost, httpjobs.Path, h)
	}
	return nil
}
