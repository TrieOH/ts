package cache_test

import (
	"context"
	"testing"
	"time"

	"github.com/TrieOH/ts/kit/cache"

	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// TestReadsAreCountedByQuery: a read is a miss when it loads and a hit when it
// doesn't, under its query's name and never its arguments.
func TestReadsAreCountedByQuery(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	r := cache.NewResults(10)
	for _, key := range []string{
		cache.Key("GetUser", 1), cache.Key("GetUser", 1), cache.Key("GetUser", 2),
		cache.Key("ListAll"), "user:1",
	} {
		_, err := cache.Read(t.Context(), r, key, time.Minute, nil, func(context.Context) (int, error) { return 1, nil })
		if err != nil {
			t.Fatal(err)
		}
	}

	var rm metricdata.ResourceMetrics
	err := reader.Collect(t.Context(), &rm)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, p := range rm.ScopeMetrics[0].Metrics[0].Data.(metricdata.Sum[int64]).DataPoints {
		query, _ := p.Attributes.Value("query")
		result, _ := p.Attributes.Value("result")
		got[query.AsString()+" "+result.AsString()] = p.Value
	}
	want := map[string]int64{"GetUser miss": 2, "GetUser hit": 1, "ListAll miss": 1, "other miss": 1}
	if len(got) != len(want) {
		t.Errorf("reads = %v, want %v", got, want)
	}
	for k, n := range want {
		if got[k] != n {
			t.Errorf("%s = %d, want %d", k, got[k], n)
		}
	}
}
