package telemetry

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Alert tells whoever runs the service, not its users, that something needs a
// look. It is an error log and a count by kind, <service>_alerts_total, which
// an alert rule can watch. attrs only go to the log.
func Alert(ctx context.Context, service, kind string, attrs ...any) {
	Log().ErrorContext(ctx, service+" alert", append([]any{slog.String("alert", kind)}, attrs...)...)
	// The meter is looked up each time: it is a no-op until telemetry starts.
	counter, err := otel.Meter(service).Int64Counter(service+"_alerts_total",
		metric.WithDescription("Things that need a look, by kind."))
	if err == nil {
		counter.Add(ctx, 1, metric.WithAttributes(attribute.String("kind", kind)))
	}
}
