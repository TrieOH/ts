package cache_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/TrieOH/ts/kit/cache"
)

func TestGetLoadsOnceUntilItExpires(t *testing.T) {
	now := time.Now()
	c := cache.New[string, int](10, time.Minute, cache.WithClock(func() time.Time { return now }))
	loads := 0
	get := func() int {
		t.Helper()
		v, err := c.Get(t.Context(), "a", func(context.Context) (int, error) { loads++; return loads, nil })
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	get()
	if get() != 1 {
		t.Error("a second Get loaded again")
	}
	now = now.Add(59 * time.Second)
	if get() != 1 {
		t.Error("it expired early")
	}
	now = now.Add(time.Second)
	if get() != 2 {
		t.Error("it didn't expire")
	}
	c.Delete("a")
	if get() != 3 {
		t.Error("a deleted value was still there")
	}
	c.Set("a", 9)
	if get() != 9 {
		t.Error("Set didn't replace the value")
	}
	c.Clear()
	if get() != 4 {
		t.Error("Clear left the value")
	}
}

func TestGetDoesNotKeepAnError(t *testing.T) {
	c := cache.New[string, int](10, time.Minute)
	failed := errors.New("failed")
	_, err := c.Get(t.Context(), "a", func(context.Context) (int, error) { return 0, failed })
	if !errors.Is(err, failed) {
		t.Fatalf("err = %v, want %v", err, failed)
	}
	v, err := c.Get(t.Context(), "a", func(context.Context) (int, error) { return 1, nil })
	if err != nil || v != 1 {
		t.Errorf("after a failure: %d, %v; want a new load", v, err)
	}
}

func TestDeleteWinsOverALoadInFlight(t *testing.T) {
	c := cache.New[string, string](10, time.Minute)
	reads := 0
	v, err := c.Get(t.Context(), "key", func(context.Context) (string, error) {
		reads++
		if reads == 1 {
			c.Delete("key") // revoked after it was read
			return "stale", nil
		}
		return "fresh", nil
	})
	if err != nil || v != "fresh" {
		t.Errorf("Get = %q, %v: a value read before the Delete came back", v, err)
	}
	v, err = c.Get(t.Context(), "key", func(context.Context) (string, error) { return "loaded again", nil })
	if err != nil || v != "fresh" {
		t.Errorf("then Get = %q, %v, want the fresh value kept", v, err)
	}
}

func TestCallsForOneKeyShareALoad(t *testing.T) {
	c := cache.New[string, int](10, time.Minute)
	synctest.Test(t, func(t *testing.T) {
		var loads atomic.Int64
		var wg sync.WaitGroup
		for range 20 {
			wg.Go(func() {
				_, _ = c.Get(t.Context(), "a", func(context.Context) (int, error) {
					loads.Add(1)
					time.Sleep(time.Second)
					return 1, nil
				})
			})
		}
		wg.Wait()
		if n := loads.Load(); n != 1 {
			t.Errorf("%d loads for 20 calls, want 1", n)
		}
	})
}
