package telemetry

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestCallerAnnotatesTheSpan(t *testing.T) {
	cases := map[string]struct {
		project string
		want    map[attribute.Key]string
	}{
		"project caller": {
			project: "p1",
			want:    map[attribute.Key]string{AttrActorID: "a1", AttrProjectID: "p1", AttrCredential: "token"},
		},
		"platform caller has no project": {
			want: map[attribute.Key]string{AttrActorID: "a1", AttrCredential: "token"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rec := tracetest.NewSpanRecorder()
			ctx, span := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)).Tracer("t").Start(context.Background(), "op")
			Caller(ctx, "a1", tc.project, "token")
			span.End()

			got := map[attribute.Key]string{}
			for _, kv := range rec.Ended()[0].Attributes() {
				got[kv.Key] = kv.Value.AsString()
			}
			if len(got) != len(tc.want) {
				t.Fatalf("attributes = %v, want %v", got, tc.want)
			}
			for k, v := range tc.want {
				if got[k] != v {
					t.Errorf("%s = %q, want %q", k, got[k], v)
				}
			}
		})
	}
}

func TestAnnotateWithoutSpanIsANoop(_ *testing.T) {
	Annotate(context.Background(), attribute.String("k", "v"))
}
