package jobs

import (
	"context"
	"sync"
	"time"

	"github.com/TrieOH/ts/kit/telemetry"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// waitBuckets go from "at once" to half an hour. They're few on purpose: each
// kind has its own series, in every run of a process.
var waitBuckets = []float64{0.1, 1, 5, 30, 300, 1800}

var waited = sync.OnceValues(func() (metric.Float64Histogram, error) {
	return otel.Meter("lib/jobs").Float64Histogram("job_wait_seconds",
		metric.WithDescription("Time jobs spent in the queue before their first attempt."),
		metric.WithExplicitBucketBoundaries(waitBuckets...))
})

// recordWait measures how long d stood in the queue once it was free to run.
// Only a first attempt counts: a later one waited for its backoff on purpose.
// The clocks are two machines', so a wait can come out slightly negative, which
// is none.
func (r *Registry) recordWait(ctx context.Context, d Delivery, now time.Time) {
	if d.Ready.IsZero() || d.Dead || d.Attempt > 1 {
		return
	}
	if _, ok := r.kinds[d.Kind]; !ok {
		return // a name from outside, which could be anything
	}
	h, err := waited()
	if err != nil {
		telemetry.Log().ErrorContext(ctx, "job wait not measured", telemetry.Err(err))
		return
	}
	h.Record(ctx, max(now.Sub(d.Ready), 0).Seconds(), metric.WithAttributes(attribute.String("kind", d.Kind)))
}
