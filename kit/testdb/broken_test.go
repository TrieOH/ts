package testdb_test

import (
	"errors"
	"testing"

	"github.com/TrieOH/ts/kit/testdb"
)

func TestBrokenFailsEveryQueryWithItsError(t *testing.T) {
	down := errors.New("database down")
	pool := testdb.Broken(t, down)
	err := pool.QueryRow(t.Context(), "SELECT 1").Scan(new(int))
	if !errors.Is(err, down) {
		t.Errorf("a row: %v, want %v", err, down)
	}
	_, err = pool.Begin(t.Context())
	if !errors.Is(err, down) {
		t.Errorf("a transaction: %v, want %v", err, down)
	}
}
