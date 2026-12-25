package database

import (
	"slices"
	"testing"
	"time"
)

func TestUsedWithin(t *testing.T) {
	was := lastUse.Load()
	t.Cleanup(func() { lastUse.Store(was) })

	lastUse.Store(0)
	if usedWithin(time.Hour) {
		t.Error("a pool never used counts as used")
	}
	markUse()
	if !usedWithin(time.Minute) {
		t.Error("a pool just used doesn't count as used")
	}
	lastUse.Store(time.Now().Add(-2 * time.Minute).UnixNano())
	if usedWithin(time.Minute) {
		t.Error("a pool used 2 minutes ago counts as used within 1")
	}
}

func TestFullReads(t *testing.T) {
	plan := "Hash Join\n  ->  Parallel Seq Scan on orders o\n  ->  Seq Scan on orders o2\n  ->  Index Scan using t_pkey on t\n  ->  Seq Scan on users"
	got := fullReads(plan)
	if !slices.Equal(got, []string{"orders", "users"}) {
		t.Errorf("fullReads() = %v, want orders and users", got)
	}
}
