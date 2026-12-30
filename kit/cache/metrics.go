package cache

import (
	"context"
	"strings"
	"sync"

	"github.com/TrieOH/ts/kit/telemetry"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

var reads = sync.OnceValues(func() (metric.Int64Counter, error) {
	return otel.Meter("lib/cache").Int64Counter("cache_reads_total",
		metric.WithDescription("Reads of cached queries, by query and whether the cache had the answer."))
})

// countRead counts one Read: a hit when it didn't have to load. One that shared
// another caller's load is a hit too.
func countRead(ctx context.Context, key string, loaded bool) {
	c, err := reads()
	if err != nil {
		telemetry.Log().ErrorContext(ctx, "cache reads not counted", telemetry.Err(err))
		return
	}
	result := "hit"
	if loaded {
		result = "miss"
	}
	c.Add(ctx, 1, metric.WithAttributes(attribute.String("query", queryOf(key)), attribute.String("result", result)))
}

// queryOf is the query a Key was made for. Any other key is "other": it may
// hold an ID, and each name is a series.
func queryOf(key string) string {
	if query, _, ok := strings.Cut(key, "["); ok {
		return query
	}
	if query, ok := strings.CutSuffix(key, "null"); ok { // Key with no args
		return query
	}
	return "other"
}
