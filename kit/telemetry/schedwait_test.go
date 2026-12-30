package telemetry

import (
	"math"
	"runtime/metrics"
	"slices"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// TestRegroup: every wait lands in one bucket, and one that crosses a bound
// lands above it.
func TestRegroup(t *testing.T) {
	h := &metrics.Float64Histogram{
		Counts:  []uint64{1, 2, 4, 8, 16},
		Buckets: []float64{math.Inf(-1), 0, 1, 3, 10, math.Inf(1)},
	}
	p := regroup(h, []float64{1, 2, 10})
	if want := []uint64{1 + 2, 0, 4 + 8, 16}; !slices.Equal(p.BucketCounts, want) {
		t.Errorf("buckets = %v, want %v", p.BucketCounts, want)
	}
	if p.Count != 31 {
		t.Errorf("count = %d, want 31", p.Count)
	}
	if want := 2*0.5 + 4*2 + 8*6.5 + 16*10; p.Sum != want {
		t.Errorf("sum = %v, want %v", p.Sum, want)
	}
}

// TestSchedWaitIsReported: the reader hands over Go's own histogram.
func TestSchedWaitIsReported(t *testing.T) {
	reader := sdkmetric.NewManualReader(sdkmetric.WithProducer(schedWait{start: processStart}))
	sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	for range 1000 { // Go samples the goroutines, so start enough
		done := make(chan struct{})
		go close(done)
		<-done
	}
	var rm metricdata.ResourceMetrics
	err := reader.Collect(t.Context(), &rm)
	if err != nil {
		t.Fatal(err)
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			h, ok := m.Data.(metricdata.Histogram[float64])
			if m.Name == "go_sched_latencies_seconds" && ok && h.DataPoints[0].Count > 0 {
				return
			}
		}
	}
	t.Error("no go_sched_latencies_seconds")
}
