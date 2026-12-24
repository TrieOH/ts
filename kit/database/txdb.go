package database

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// conn is what a pool and a transaction both do: sqlc's DBTX, with batches
// and copies.
type conn interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults
	CopyFrom(ctx context.Context, table pgx.Identifier, columns []string, src pgx.CopyFromSource) (int64, error)
}

// Tx is a sqlc DBTX that runs each query in the transaction its context
// carries (see TxRunner), or on the pool when there is none.
type Tx struct{ pool *pgxpool.Pool }

// TxDB makes pool's queries join the transaction WithinTx puts in the
// context. The DB that ts sqlc-plugin generates is built on it.
func TxDB(pool *pgxpool.Pool) *Tx { return &Tx{pool: pool} }

func (t *Tx) on(ctx context.Context) conn { //nolint:ireturn // the pool or the transaction
	if tx, ok := ctx.Value(TxKeyValue).(pgx.Tx); ok && tx != nil {
		return tx
	}
	return t.pool
}

func (t *Tx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return t.on(ctx).Exec(ctx, sql, args...)
}

func (t *Tx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) { //nolint:ireturn // sqlc's DBTX
	return t.on(ctx).Query(ctx, sql, args...)
}

func (t *Tx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row { //nolint:ireturn // sqlc's DBTX
	return t.on(ctx).QueryRow(ctx, sql, args...)
}

func (t *Tx) SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults { //nolint:ireturn // sqlc's DBTX
	return t.on(ctx).SendBatch(ctx, b)
}

func (t *Tx) CopyFrom(ctx context.Context, table pgx.Identifier, columns []string, src pgx.CopyFromSource) (int64, error) {
	return t.on(ctx).CopyFrom(ctx, table, columns, src)
}
