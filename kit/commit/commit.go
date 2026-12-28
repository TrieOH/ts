// Package commit holds work back until a transaction commits. Whatever opens
// a transaction calls Hold; code that runs inside one calls After, and never
// has to know whether there is a transaction.
//
// It knows no database, so a package that only sends things (jobs, a purge)
// can wait for a commit without depending on one.
package commit

import (
	"context"
	"sync"
)

type key struct{}

type held struct {
	mu   sync.Mutex
	work []func()
}

// Hold gives the context of a transaction. release runs what After held back,
// in order: call it once the transaction committed, and not at all when it
// rolled back.
func Hold(ctx context.Context) (inside context.Context, release func()) {
	h := &held{}
	return context.WithValue(ctx, key{}, h), func() {
		h.mu.Lock()
		work := h.work
		h.work = nil
		h.mu.Unlock()
		for _, fn := range work {
			fn()
		}
	}
}

// After runs fn once the transaction ctx is in commits, or right away without
// one. fn never runs when it rolls back.
func After(ctx context.Context, fn func()) {
	h, _ := ctx.Value(key{}).(*held)
	if h == nil {
		fn()
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.work = append(h.work, fn)
}

// Waiting reports whether After would hold work back.
func Waiting(ctx context.Context) bool {
	h, _ := ctx.Value(key{}).(*held)
	return h != nil
}

// Now is ctx without its transaction's hold: After runs work right away.
func Now(ctx context.Context) context.Context { return context.WithValue(ctx, key{}, (*held)(nil)) }
