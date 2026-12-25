package database_test

import (
	"context"
	"errors"
	"testing"

	"github.com/TrieOH/ts/kit/database"
	"github.com/TrieOH/ts/kit/testdb"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// onePool is a pool on the test database holding a single connection, so
// "the same backend PID before and after" means the connection survived.
func onePool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(testdb.Postgres(t, "").Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	cfg.MinConns, cfg.MaxConns = 1, 1
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func backendPID(t *testing.T, pool *pgxpool.Pool) int32 {
	t.Helper()
	var pid int32
	err := pool.QueryRow(context.Background(), "SELECT pg_backend_pid()").Scan(&pid)
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

// Regression for TheTree#232: when the caller's context is cancelled
// mid-transaction (client gone, request timeout), the rollback must still
// reach Postgres so the pooled connection is returned, not destroyed.
func TestWithTxRollbackKeepsTheConnectionWhenCtxIsCancelled(t *testing.T) {
	pool := onePool(t)
	db := database.TxDB(pool)
	before := backendPID(t, pool)

	ctx, cancel := context.WithCancel(context.Background())
	err := db.WithTx(ctx, func(txCtx context.Context) error {
		_, err := txCtx.Value(database.TxKeyValue).(pgx.Tx).Exec(txCtx, "SELECT 1")
		if err != nil {
			return err
		}
		cancel()
		return txCtx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("WithTx = %v, want context.Canceled", err)
	}

	if after := backendPID(t, pool); after != before {
		t.Fatalf("backend PID %d -> %d: the rollback failed and pgx destroyed the pooled connection", before, after)
	}
}

// Baseline: a plain usecase error rolls back and keeps the connection.
func TestWithTxRollbackKeepsTheConnectionOnAUsecaseError(t *testing.T) {
	pool := onePool(t)
	db := database.TxDB(pool)
	before := backendPID(t, pool)

	want := errors.New("usecase failed")
	err := db.WithTx(context.Background(), func(context.Context) error { return want })
	if !errors.Is(err, want) {
		t.Fatalf("WithTx = %v, want the usecase error", err)
	}
	if after := backendPID(t, pool); after != before {
		t.Fatalf("backend PID %d -> %d after a plain rollback", before, after)
	}
}

func TestInTxGivesTheResultOnlyWhenItCommits(t *testing.T) {
	db := database.TxDB(testdb.Postgres(t, ""))
	got, err := db.InTx(t.Context(), func(ctx context.Context) (int, error) {
		var n int
		err := db.QueryRow(ctx, "SELECT 7").Scan(&n)
		return n, err
	})
	if got != 7 || err != nil {
		t.Fatalf("InTx = %d, %v; want 7", got, err)
	}
	failed := errors.New("failed")
	got, err = db.InTx(t.Context(), func(context.Context) (int, error) { return 7, failed })
	if got != 0 || !errors.Is(err, failed) {
		t.Fatalf("InTx = %d, %v; want nothing and the error", got, err)
	}
}
