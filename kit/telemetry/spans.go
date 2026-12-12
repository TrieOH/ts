package telemetry

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// Span attribute keys for what a request is about, so trace search can
// answer "which project saw this 500?".
const (
	AttrActorID    = attribute.Key("actor.id")
	AttrProjectID  = attribute.Key("project.id")
	AttrCredential = attribute.Key("auth.credential")
)

// Annotate adds attributes to the span in ctx. A no-op when nothing is
// recording.
func Annotate(ctx context.Context, attrs ...attribute.KeyValue) {
	if span := trace.SpanFromContext(ctx); span.IsRecording() {
		span.SetAttributes(attrs...)
	}
}

// Caller records who an authenticated request is for: the actor, its
// project (empty for platform callers) and how it signed in ("token" or
// "api_key"). Authenticators call it once the credential checks out; auth
// runs inside the operation span (httpserver.TraceMiddleware), so that's
// the span it lands on.
func Caller(ctx context.Context, actorID, projectID, credential string) {
	attrs := []attribute.KeyValue{AttrActorID.String(actorID), AttrCredential.String(credential)}
	if projectID != "" {
		attrs = append(attrs, AttrProjectID.String(projectID))
	}
	Annotate(ctx, attrs...)
}
