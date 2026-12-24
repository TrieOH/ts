package testdb

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Hook is another pool on pool's database, which calls before with the SQL of
// each query (and begin, commit and rollback) before sending it. The query
// fails with the error before returns, without reaching the database.
//
// Use it to count queries, to make one fail, or to run a rival request right
// before one. sqlc's queries start with their name:
//
//	strings.HasPrefix(sql, "-- name: CreateTodo ")
//
// before runs on the goroutine that queries, and may query pool itself.
func Hook(tb testing.TB, pool *pgxpool.Pool, before func(sql string) error) *pgxpool.Pool {
	tb.Helper()
	cfg := pool.Config().Copy()
	cfg.ConnConfig.Tracer = hook(before)
	return open(tb, cfg)
}

func open(tb testing.TB, cfg *pgxpool.Config) *pgxpool.Pool {
	tb.Helper()
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		tb.Fatalf("testdb: %v", err)
	}
	tb.Cleanup(pool.Close)
	return pool
}

type hook func(sql string) error

func (h hook) call(ctx context.Context, sql string) context.Context {
	err := h(sql)
	if err != nil {
		return failed{ctx, err}
	}
	return ctx
}

func (h hook) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	return h.call(ctx, data.SQL)
}

func (h hook) TraceBatchStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceBatchStartData) context.Context {
	for _, q := range data.Batch.QueuedQueries {
		called := h.call(ctx, q.SQL)
		if called.Err() != nil {
			return called
		}
	}
	return ctx
}

func (hook) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
func (hook) TraceBatchQuery(context.Context, *pgx.Conn, pgx.TraceBatchQueryData) {
}
func (hook) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData) {}

// failed is a context that is over because of err: pgx refuses to send
// anything with one, and its error wraps err.
type failed struct {
	context.Context //nolint:containedctx // it is a context

	err error
}

var over = func() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}()

func (failed) Done() <-chan struct{} { return over }
func (f failed) Err() error          { return f.err }
