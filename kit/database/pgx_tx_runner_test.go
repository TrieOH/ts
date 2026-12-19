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
func TestWithinTxRollbackKeepsTheConnectionWhenCtxIsCancelled(t *testing.T) {
	pool := onePool(t)
	runner := database.NewPGXTxRunner(pool)
	before := backendPID(t, pool)

	ctx, cancel := context.WithCancel(context.Background())
	err := runner.WithinTx(ctx, func(txCtx context.Context) error {
		_, err := txCtx.Value(database.TxKeyValue).(pgx.Tx).Exec(txCtx, "SELECT 1")
		if err != nil {
			return err
		}
		cancel()
		return txCtx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("WithinTx = %v, want context.Canceled", err)
	}

	if after := backendPID(t, pool); after != before {
		t.Fatalf("backend PID %d -> %d: the rollback failed and pgx destroyed the pooled connection", before, after)
	}
}

// Baseline: a plain usecase error rolls back and keeps the connection.
func TestWithinTxRollbackKeepsTheConnectionOnAUsecaseError(t *testing.T) {
	pool := onePool(t)
	runner := database.NewPGXTxRunner(pool)
	before := backendPID(t, pool)

	want := errors.New("usecase failed")
	err := runner.WithinTx(context.Background(), func(context.Context) error { return want })
	if !errors.Is(err, want) {
		t.Fatalf("WithinTx = %v, want the usecase error", err)
	}
	if after := backendPID(t, pool); after != before {
		t.Fatalf("backend PID %d -> %d after a plain rollback", before, after)
	}
}
