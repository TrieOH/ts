package cache_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/TrieOH/ts/kit/cache"
	"github.com/TrieOH/ts/kit/commit"
)

// counter reads a number that goes up each time, so a kept one shows.
type counter struct {
	t     *testing.T
	r     *cache.Results
	reads int
}

func (c *counter) read(ctx context.Context, id int, about ...string) int {
	c.t.Helper()
	n, err := cache.Read(ctx, c.r, cache.Key("Count", id), time.Minute, about, func(context.Context) (int, error) {
		c.reads++
		return c.reads, nil
	})
	if err != nil {
		c.t.Fatal(err)
	}
	return n
}

func TestResultsAreKeptUntilTheyChange(t *testing.T) {
	now := time.Now()
	c := &counter{t: t, r: cache.NewResults(10, cache.WithClock(func() time.Time { return now }))}
	c.read(t.Context(), 1, "kept:1")
	if c.read(t.Context(), 1, "kept:1") != 1 {
		t.Error("a second read asked again")
	}
	if c.read(t.Context(), 2, "kept:2") != 2 {
		t.Error("another id got the first one's result")
	}
	cache.Forget(t.Context(), "kept:2")
	if c.read(t.Context(), 1, "kept:1") != 1 {
		t.Error("a change of one dropped the other")
	}
	if c.read(t.Context(), 2, "kept:2") != 3 {
		t.Error("it changed, and the old result stayed")
	}
	now = now.Add(time.Minute)
	if c.read(t.Context(), 1, "kept:1") != 4 {
		t.Error("it didn't expire")
	}
}

// A transaction neither sees nor leaves a kept result, and what it changed is
// dropped once it commits, never when it rolls back.
func TestResultsAndTransactions(t *testing.T) {
	c := &counter{t: t, r: cache.NewResults(10)}
	c.read(t.Context(), 1, "tx:1")

	rolledBack, _ := commit.Hold(t.Context())
	cache.Forget(rolledBack, "tx:1")
	if got := c.read(rolledBack, 1, "tx:1"); got != 2 {
		t.Errorf("inside it read %d, want a read of its own", got)
	}
	if got := c.read(t.Context(), 1, "tx:1"); got != 1 {
		t.Errorf("after a rollback it read %d, want what was kept", got)
	}

	inside, release := commit.Hold(t.Context())
	cache.Forget(inside, "tx:1")
	if got := c.read(t.Context(), 1, "tx:1"); got != 1 {
		t.Errorf("before the commit it read %d, want what was kept", got)
	}
	release()
	if got := c.read(t.Context(), 1, "tx:1"); got != 3 {
		t.Errorf("after the commit it read %d, want a new read", got)
	}
}

// What changes while it is being read is read again: the first answer may be
// from before the change.
func TestAChangeDuringTheReadIsSeen(t *testing.T) {
	r := cache.NewResults(10)
	reads := 0
	read := func() int {
		n, err := cache.Read(t.Context(), r, cache.Key("Slow"), time.Minute, []string{"slow"}, func(ctx context.Context) (int, error) {
			reads++
			if reads == 1 {
				cache.Forget(ctx, "slow")
			}
			return reads, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if got := read(); got != 2 {
		t.Errorf("read %d, want the second answer", got)
	}
	if got := read(); got != 2 {
		t.Errorf("then %d, want the second answer kept", got)
	}
}

func TestResultsKeepNoError(t *testing.T) {
	r := cache.NewResults(10)
	fail := errors.New("down")
	for _, want := range []error{fail, nil} {
		_, err := cache.Read(t.Context(), r, cache.Key("Fails"), time.Minute, nil, func(context.Context) (int, error) { return 1, want })
		if !errors.Is(err, want) {
			t.Errorf("err = %v, want %v", err, want)
		}
	}
	got, err := cache.Read(t.Context(), nil, "x", time.Minute, nil, func(context.Context) (int, error) { return 7, nil })
	if got != 7 || err != nil {
		t.Errorf("without a cache: %d, %v", got, err)
	}
}
