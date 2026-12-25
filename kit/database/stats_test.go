package database

import (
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
