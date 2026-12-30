package cache

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/TrieOH/ts/kit/commit"

	"github.com/maypok86/otter/v2"
)

// Results keeps what queries returned, each for as long as its query says and
// until something it is about changes. ts gen writes the calls, from the
// queries' @cache and @purge.
//
// What a result is about are names, the ones the edge cache uses too
// (gen/cachetags): Forget(ctx, name) drops every result that has it.
type Results struct{ entries *otter.Cache[string, result] }

type result struct {
	value any
	about []string
	keep  time.Duration
	seen  uint64 // what had been forgotten when it was read
}

// NewResults makes a cache for up to size results.
func NewResults(size int, opts ...Option) *Results {
	var s settings
	for _, opt := range opts {
		opt(&s)
	}
	o := &otter.Options[string, result]{
		MaximumSize:      size,
		ExpiryCalculator: otter.ExpiryWritingFunc(func(e otter.Entry[string, result]) time.Duration { return e.Value.keep }),
	}
	if s.now != nil {
		o.Clock = clock(s)
		o.Executor = func(fn func()) { fn() } // no goroutine reads now behind a test's back
	}
	return &Results{otter.Must(o)}
}

// Longest is how long a result can be kept at most.
const Longest = 24 * time.Hour

// Key is one query with what it was asked.
func Key(query string, args ...any) string {
	raw, err := json.Marshal(args)
	if err != nil {
		return "" // nothing to tell two apart: Read keeps none
	}
	return query + string(raw)
}

// Read is the result kept for key, or what load reads, which it then keeps for
// as long as given. An error is never kept. The value is shared: whoever gets
// it must not change it.
//
// Inside a transaction it reads and keeps nothing: that may see what isn't
// committed, and never will be.
func Read[T any](ctx context.Context, r *Results, key string, keep time.Duration, about []string, load func(context.Context) (T, error)) (T, error) { //nolint:ireturn // T is the caller's
	if r == nil || key == "" || commit.Waiting(ctx) {
		return load(ctx)
	}
	loaded := false
	defer func() { countRead(ctx, key, loaded) }()
	for range 3 {
		got, err := r.entries.Get(ctx, key, otter.LoaderFunc[string, result](func(ctx context.Context, _ string) (result, error) {
			loaded = true
			seen := forgotten.now()
			v, err := load(ctx)
			return result{value: v, about: about, keep: keep, seen: seen}, err
		}))
		if err != nil {
			var none T
			return none, err
		}
		if !forgotten.since(got.seen, got.about) {
			return got.value.(T), nil
		}
		// It changed after this was read, or while it was being read.
		r.entries.Invalidate(key)
	}
	loaded = true
	return load(ctx)
}

// Forget drops what every Results of this process keeps about the names, once
// the transaction ctx is in commits. Another process sees the change when its
// own results expire.
func Forget(ctx context.Context, names ...string) {
	if len(names) > 0 {
		commit.After(ctx, func() { forgotten.add(names) })
	}
}

// forgotten is what changed lately. It's one for the process, so a change
// reaches a result whoever keeps it, and whoever made it.
var forgotten = &changes{at: map[string]change{}}

type change struct {
	n    uint64
	when time.Time
}

type changes struct {
	mu sync.RWMutex
	n  uint64
	at map[string]change
}

func (c *changes) now() uint64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.n
}

func (c *changes) since(seen uint64, names []string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, name := range names {
		if c.at[name].n > seen {
			return true
		}
	}
	return false
}

// manyChanges is when add looks for ones no result can be older than.
const manyChanges = 10_000

func (c *changes) add(names []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	now := time.Now()
	for _, name := range names {
		c.at[name] = change{n: c.n, when: now}
	}
	if len(c.at) < manyChanges {
		return
	}
	for name, ch := range c.at {
		if now.Sub(ch.when) > Longest {
			delete(c.at, name)
		}
	}
}

// Copy is a value of the caller's own of what a Results shares, one level
// deep: what it points to is still shared.
func Copy[T any](p *T) *T {
	if p == nil {
		return nil
	}
	return new(*p)
}
