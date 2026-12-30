package jobs

import (
	"context"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// TestOnlyTheQueuesWaitCounts: a job's wait starts when it was free to run, and
// only its first attempt measures it.
func TestOnlyTheQueuesWaitCounts(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	r := NewRegistry()
	RegisterFunc(r, "a", func(context.Context, struct{}) error { return nil })
	now := time.Now()
	ago := func(kind string, d time.Duration) Envelope { return Envelope{Kind: kind, Ready: now.Add(-d)} }

	fired := Envelope{Kind: "a"} // by a scheduler, which says no time
	for _, d := range []Delivery{
		{Envelope: fired, Attempt: 1},
		{Envelope: ago("a", 20*time.Second)},              // no attempt given is the first
		{Envelope: ago("a", -time.Second), Attempt: 1},    // the other clock is ahead
		{Envelope: ago("a", time.Hour), Attempt: 2},       // waited for its backoff
		{Envelope: ago("a", time.Hour), Dead: true},       // only gives up
		{Envelope: ago("nothing", time.Hour), Attempt: 1}, // not a job of ours
	} {
		r.recordWait(t.Context(), d, now)
	}

	var rm metricdata.ResourceMetrics
	err := reader.Collect(t.Context(), &rm)
	if err != nil {
		t.Fatal(err)
	}
	points := rm.ScopeMetrics[0].Metrics[0].Data.(metricdata.Histogram[float64]).DataPoints
	if len(points) != 1 || points[0].Count != 2 || points[0].Sum != 20 {
		t.Errorf("waits = %+v, want 20 s and 0 s of one kind", points)
	}
}
