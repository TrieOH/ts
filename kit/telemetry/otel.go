package telemetry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"uuid"

	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.21.0"
	"go.opentelemetry.io/otel/trace"
)

var serviceName string

func StartSpan(ctx context.Context, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span) { //nolint:ireturn
	return otel.Tracer(serviceName).Start(ctx, name, opts...) //nolint:spancheck
}

// Signal is one OTLP signal. Each is pushed to wherever the standard
// OpenTelemetry environment points it — OTEL_EXPORTER_OTLP_<SIGNAL>_ENDPOINT
// (a full URL), or OTEL_EXPORTER_OTLP_ENDPOINT (a base URL the exporter
// appends /v1/<signal> to). A signal with neither set is not exported, so a
// process with no collector configured runs fine and quietly.
type Signal string

const (
	Traces  Signal = "TRACES"
	Metrics Signal = "METRICS"
	Logs    Signal = "LOGS"
)

// Enabled reports whether the signal has an endpoint configured.
func (s Signal) Enabled() bool {
	return os.Getenv("OTEL_EXPORTER_OTLP_"+string(s)+"_ENDPOINT") != "" ||
		os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != ""
}

// Start starts the OTLP push pipeline for every configured signal and returns
// the shutdown that flushes and stops them. Everything is pushed — nothing
// is served for scraping — so it works the same in a long-lived process and
// in a function that is frozen between requests (pending data is flushed on
// the next thaw and by the shutdown):
//
//   - traces: the global tracer provider.
//   - metrics: the global meter provider (request, pool, runtime and
//     process metrics, plus anything else recorded on it).
//   - logs: telemetry.Log() is teed into OTLP; stdout logging stays.
//   - profiles: CPU and memory, sent to PYROSCOPE_SERVER_ADDRESS and not over
//     OTLP.
func Start(ctx context.Context, appName string) (func(context.Context) error, error) {
	serviceName = appName
	otel.SetTextMapPropagator(propagation.TraceContext{})

	// OTEL_RESOURCE_ATTRIBUTES (service.version, deployment.environment.name,
	// set by the deploy) overrides the defaults here.
	res, err := resource.New(ctx,
		resource.WithAttributes(semconv.ServiceName(appName), semconv.ServiceVersion("dev")),
		resource.WithFromEnv(),
	)
	if err != nil {
		return nil, fmt.Errorf("telemetry resource: %w", err)
	}

	var shutdowns []func(context.Context) error
	shutdown := func(ctx context.Context) error {
		var errs []error
		for _, fn := range slices.Backward(shutdowns) {
			errs = append(errs, fn(ctx))
		}
		return errors.Join(errs...)
	}
	fail := func(err error) (func(context.Context) error, error) {
		_ = shutdown(ctx)
		return nil, err
	}

	if Traces.Enabled() {
		exporter, err := otlptracehttp.New(ctx)
		if err != nil {
			return fail(fmt.Errorf("trace exporter: %w", err))
		}
		tp := sdktrace.NewTracerProvider(
			sdktrace.WithSpanProcessor(ipMasker{}),
			sdktrace.WithBatcher(exporter),
			sdktrace.WithResource(res),
		)
		if ProfilesEnabled() {
			otel.SetTracerProvider(profiledSpans(tp))
		} else {
			otel.SetTracerProvider(tp)
		}
		shutdowns = append(shutdowns, tp.Shutdown)
	}

	if Metrics.Enabled() {
		exporter, err := otlpmetrichttp.New(ctx)
		if err != nil {
			return fail(fmt.Errorf("metric exporter: %w", err))
		}
		reader := sdkmetric.NewPeriodicReader(exporter, sdkmetric.WithProducer(schedWait{start: processStart}))
		mres, err := metricsResource(res)
		if err != nil {
			return fail(fmt.Errorf("metric resource: %w", err))
		}
		mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader), sdkmetric.WithResource(mres), sdkmetric.WithView(secondsHistograms))
		otel.SetMeterProvider(mp)
		shutdowns = append(shutdowns, mp.Shutdown)
		err = runtimeInstruments(mp.Meter("lib/telemetry"))
		if err != nil {
			return fail(fmt.Errorf("runtime metrics: %w", err))
		}
	}

	if Logs.Enabled() {
		exporter, err := otlploghttp.New(ctx)
		if err != nil {
			return fail(fmt.Errorf("log exporter: %w", err))
		}
		lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewBatchProcessor(exporter)), sdklog.WithResource(res))
		teeLogs(otelslog.NewHandler(appName, otelslog.WithLoggerProvider(lp), otelslog.WithSource(true)))
		shutdowns = append(shutdowns, lp.Shutdown)
	}

	if ProfilesEnabled() {
		stop, err := startProfiles(res)
		if err != nil {
			return fail(fmt.Errorf("profiler: %w", err))
		}
		shutdowns = append(shutdowns, stop)
	}

	Log().InfoContext(ctx, appName+" telemetry",
		slog.Bool("traces", Traces.Enabled()), slog.Bool("metrics", Metrics.Enabled()), slog.Bool("logs", Logs.Enabled()),
		slog.Bool("profiles", ProfilesEnabled()))
	return shutdown, nil
}

// metricsResource is res plus an ID for this run of the process, unless
// OTEL_RESOURCE_ATTRIBUTES already gave one. Counters start again from zero in
// every run, and without the ID two runs close together look like one counter,
// so requests go missing. A service's total is the last count of each run,
// added up. Only metrics need it: traces and logs aren't counters.
func metricsResource(res *resource.Resource) (*resource.Resource, error) {
	return resource.Merge(resource.NewSchemaless(semconv.ServiceInstanceID(uuid.New().String())), res)
}

// teeLogs makes telemetry.Log() write to h as well as stdout.
func teeLogs(h slog.Handler) {
	Init()
	logger = slog.New(slog.NewMultiHandler(logger.Handler(), h))
}

// Shutdown flushes and stops the pipeline Start started, logging failures.
func Shutdown(ctx context.Context, shutdown func(context.Context) error, appName string) {
	if shutdown == nil {
		return
	}
	err := shutdown(ctx)
	if err != nil {
		Log().ErrorContext(ctx, "error shutting down telemetry for "+appName, Err(err))
	}
}
