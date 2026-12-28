package ratelimit

import (
	"testing"
	"time"
)

func TestBuckets(t *testing.T) {
	now := time.Now()
	b := New[string](2, time.Minute)
	for i, want := range []bool{true, true, false} {
		if b.Take("a", now) != want {
			t.Fatalf("attempt %d: want %v, a key has two", i+1, want)
		}
	}
	if !b.Take("b", now) {
		t.Fatal("one key used up another's")
	}
	b.GiveBack("a", now)
	if !b.Take("a", now) {
		t.Fatal("a given back attempt didn't count")
	}
	if now = now.Add(59 * time.Second); b.Take("a", now) {
		t.Fatal("an attempt came back early")
	}
	if now = now.Add(time.Second); !b.Take("a", now) {
		t.Fatal("no attempt came back after a minute")
	}
	b.Sweep(now)
	if b.Len() != 1 {
		t.Fatalf("%d keys are kept, want only the one with attempts missing", b.Len())
	}
	b.Sweep(now.Add(time.Hour))
	if b.Len() != 0 || b.Left("a", now) != 2 {
		t.Fatal("a rested key is still kept")
	}
}
