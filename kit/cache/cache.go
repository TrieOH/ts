// Package cache is an in-memory cache with a size limit, whose entries expire
// (https://github.com/maypok86/otter underneath). Each instance of a Backend
// has its own: a write another instance makes shows up when the entry expires,
// so pick a ttl you can live with being wrong for.
package cache

import (
	"context"
	"time"

	"github.com/maypok86/otter/v2"
)

// Cache holds values by key.
type Cache[K comparable, V any] struct{ entries *otter.Cache[K, V] }

// Option tunes a Cache.
type Option func(*settings)

type settings struct{ now func() time.Time }

// WithClock makes entries expire by now instead of the system's clock, for
// tests that move time.
func WithClock(now func() time.Time) Option {
	return func(s *settings) { s.now = now }
}

// New makes a cache for up to size entries, each kept for ttl after it was
// written.
func New[K comparable, V any](size int, ttl time.Duration, opts ...Option) *Cache[K, V] {
	var s settings
	for _, opt := range opts {
		opt(&s)
	}
	o := &otter.Options[K, V]{MaximumSize: size, ExpiryCalculator: otter.ExpiryWriting[K, V](ttl)}
	if s.now != nil {
		o.Clock = clock(s)
		o.Executor = func(fn func()) { fn() } // no goroutine reads now behind a test\'s back
	}
	return &Cache[K, V]{otter.Must(o)}
}

// Get is the value of key, from load when the cache has none. Calls for the
// same key that arrive together share one load. An error isn't kept.
func (c *Cache[K, V]) Get(ctx context.Context, key K, load func(context.Context) (V, error)) (V, error) { //nolint:ireturn // V is the caller's
	return c.entries.Get(ctx, key, otter.LoaderFunc[K, V](func(ctx context.Context, _ K) (V, error) { return load(ctx) }))
}

// Set keeps value, in place of what key had.
func (c *Cache[K, V]) Set(key K, value V) { c.entries.Set(key, value) }

// Delete forgets key. A load already running for it starts over, so what it
// read before the Delete is never kept or returned.
func (c *Cache[K, V]) Delete(key K) { c.entries.Invalidate(key) }

// Clear forgets everything.
func (c *Cache[K, V]) Clear() { c.entries.InvalidateAll() }

type clock struct{ now func() time.Time }

func (c clock) NowNano() int64 { return c.now().UnixNano() }

// Tick never ticks: entries past their time are dropped as others are written.
func (clock) Tick(time.Duration) <-chan time.Time { return nil }
