// Package ratelimit counts attempts per key, in memory: each process counts on
// its own, and a restart forgets. It's for a limit a feature keeps itself, like
// failed logins; the harness has the one on every request.
package ratelimit

import "time"

// Buckets holds size attempts per key, refilled one at a time. A key that
// isn't in used has them all. The caller locks: a limit often looks at more
// than one.
type Buckets[K comparable] struct {
	size  float64
	every time.Duration
	used  map[K]bucket
}

type bucket struct {
	left float64
	at   time.Time
}

// New gives every key size attempts, and one more each every.
func New[K comparable](size int, every time.Duration) *Buckets[K] {
	return &Buckets[K]{size: float64(size), every: every, used: map[K]bucket{}}
}

// Left is how many attempts the key has.
func (b *Buckets[K]) Left(key K, now time.Time) float64 {
	u, ok := b.used[key]
	if !ok {
		return b.size
	}
	return min(b.size, u.left+float64(now.Sub(u.at))/float64(b.every))
}

// Take uses one up, false when there is none.
func (b *Buckets[K]) Take(key K, now time.Time) bool {
	left := b.Left(key, now)
	if left < 1 {
		return false
	}
	b.used[key] = bucket{left: left - 1, at: now}
	return true
}

// GiveBack returns an attempt that turned out not to count.
func (b *Buckets[K]) GiveBack(key K, now time.Time) {
	left := b.Left(key, now) + 1
	if left >= b.size {
		delete(b.used, key)
		return
	}
	b.used[key] = bucket{left: left, at: now}
}

// Len is how many keys have used an attempt.
func (b *Buckets[K]) Len() int { return len(b.used) }

// Sweep forgets the keys that have all their attempts back.
func (b *Buckets[K]) Sweep(now time.Time) {
	for key := range b.used {
		if b.Left(key, now) >= b.size {
			delete(b.used, key)
		}
	}
}
