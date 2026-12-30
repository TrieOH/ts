package telemetry

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"runtime"
	"runtime/pprof"
	"time"

	otelpyroscope "github.com/grafana/otel-profiling-go"
	"github.com/grafana/pyroscope-go"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.21.0"
	"go.opentelemetry.io/otel/trace"
)

// Where profiles go. OTLP has no stable way to carry them, so they have their
// own settings, under the names Pyroscope's other clients use. With no address
// the profiler never runs.
const (
	profilesAddress  = "PYROSCOPE_SERVER_ADDRESS"
	profilesUser     = "PYROSCOPE_BASIC_AUTH_USER"
	profilesPassword = "PYROSCOPE_BASIC_AUTH_PASSWORD" //nolint:gosec // the setting's name
)

// profilesEvery is how often a profile is sent. Building one takes CPU, which
// our containers have little of, so it's slower than Pyroscope's 15 seconds.
const profilesEvery = time.Minute

// profilesTimeout bounds one upload, so one that hangs can't hold a stopping
// process.
const profilesTimeout = 10 * time.Second

// ProfilesEnabled reports whether profiles have somewhere to go.
func ProfilesEnabled() bool { return os.Getenv(profilesAddress) != "" }

// startProfiles profiles the CPU and the memory until the shutdown it returns,
// which sends what was collected since the last upload.
func startProfiles(res *resource.Resource) (func(context.Context) error, error) {
	// The service name the traces have, which is how Grafana gets from one to
	// the other.
	service, _ := res.Set().Value(semconv.ServiceNameKey)
	p, err := pyroscope.Start(pyroscope.Config{
		ApplicationName:   service.String(),
		Tags:              profileTags(res),
		ServerAddress:     os.Getenv(profilesAddress),
		BasicAuthUser:     os.Getenv(profilesUser),
		BasicAuthPassword: os.Getenv(profilesPassword),
		UploadRate:        profilesEvery,
		Logger:            profilesLog{},
		HTTPClient:        &http.Client{Timeout: profilesTimeout},
		// Without a collection since the last one a memory profile has nothing
		// new. It waits for the next, instead of forcing one every minute.
		DisableGCRuns: true,
	})
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) error {
		done := make(chan error, 1)
		go func() {
			runtime.GC() // or the last memory profile would be skipped
			p.Flush(true)
			done <- p.Stop()
		}()
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			return fmt.Errorf("last profiles: %w", ctx.Err())
		}
	}, nil
}

// profileTags are the parts of res that tell profiles apart.
func profileTags(res *resource.Resource) map[string]string {
	tags := map[string]string{}
	for key, tag := range map[attribute.Key]string{
		semconv.ServiceVersionKey:     "service_version",
		"deployment.environment.name": "deployment_environment_name",
	} {
		if v, ok := res.Set().Value(key); ok && v.String() != "" {
			tags[tag] = v.String()
		}
	}
	return tags
}

// profiledSpans marks the profiler's samples with the trace they were taken in,
// so a slow trace opens the code that made it slow. Span names stay out: a
// request's first one has the IDs of its path.
func profiledSpans(tp trace.TracerProvider) trace.TracerProvider { //nolint:ireturn // as the library has it
	return otelpyroscope.NewTracerProvider(tp, otelpyroscope.WithSpanNameLabelScope(otelpyroscope.ScopeNone))
}

// Profiled runs work with its CPU samples marked as operation's, a name from a
// short fixed list. Go can't mark memory: there, look for the operation's
// function.
func Profiled(ctx context.Context, operation string, work func(context.Context)) {
	pprof.Do(ctx, pprof.Labels("operation", operation), work)
}

// profilesLog passes on only what went wrong. Losing a profile breaks nothing,
// so it's a warning.
type profilesLog struct{}

func (profilesLog) Infof(string, ...any)  {}
func (profilesLog) Debugf(string, ...any) {}
func (profilesLog) Errorf(format string, args ...any) {
	Log().WarnContext(context.Background(), "profiler", slog.String("problem", fmt.Sprintf(format, args...)))
}
