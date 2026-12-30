package telemetry

import (
	"context"
	"math"
	"runtime/metrics"
	"time"

	"go.opentelemetry.io/otel/sdk/instrumentation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// schedWaitBuckets are few on purpose: every run of a process has its own
// series.
var schedWaitBuckets = []float64{0.0001, 0.001, 0.01, 0.1, 1}

// schedWait reports go_sched_latencies_seconds: how long goroutines that were
// ready to run waited for the CPU. Go keeps that histogram itself and
// an instrument can't take a finished one, hence a producer. Go samples about
// one goroutine in eight, so read it as shares and percentiles, not as a count.
type schedWait struct{ start time.Time }

var _ sdkmetric.Producer = schedWait{}

func (s schedWait) Produce(context.Context) ([]metricdata.ScopeMetrics, error) {
	sample := []metrics.Sample{{Name: "/sched/latencies:seconds"}}
	metrics.Read(sample)
	if sample[0].Value.Kind() != metrics.KindFloat64Histogram {
		return nil, nil
	}
	point := regroup(sample[0].Value.Float64Histogram(), schedWaitBuckets)
	point.StartTime, point.Time = s.start, time.Now()
	return []metricdata.ScopeMetrics{{
		Scope: instrumentation.Scope{Name: "lib/telemetry"},
		Metrics: []metricdata.Metrics{{
			Name:        "go_sched_latencies_seconds",
			Description: "Time goroutines spent ready to run before running.",
			Data: metricdata.Histogram[float64]{
				Temporality: metricdata.CumulativeTemporality,
				DataPoints:  []metricdata.HistogramDataPoint[float64]{point},
			},
		}},
	}}, nil
}

// regroup puts h's many buckets into the ones bounds make. A bucket that
// crosses a bound goes above it, so waits are never made to look shorter. The
// sum is an estimate, from the middle of each of h's buckets.
func regroup(h *metrics.Float64Histogram, bounds []float64) metricdata.HistogramDataPoint[float64] {
	p := metricdata.HistogramDataPoint[float64]{Bounds: bounds, BucketCounts: make([]uint64, len(bounds)+1)}
	for i, n := range h.Counts {
		if n == 0 {
			continue
		}
		low, high := h.Buckets[i], h.Buckets[i+1]
		into := 0
		for into < len(bounds) && high > bounds[into] {
			into++
		}
		p.BucketCounts[into] += n
		p.Count += n
		if math.IsInf(low, -1) {
			low = 0
		}
		if math.IsInf(high, 1) {
			high = low
		}
		p.Sum += float64(n) * (low + high) / 2
	}
	return p
}
