package database

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/TrieOH/ts/kit/telemetry"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type TxKey struct{}

var TxKeyValue = TxKey{}

type PgxTxRunner struct {
	pool *pgxpool.Pool
}

func NewPGXTxRunner(pool *pgxpool.Pool) TxRunner { //nolint:ireturn
	return &PgxTxRunner{pool: pool}
}

// WithinTx executes fn inside a transaction with the database's default
// isolation, read-write.
func (r *PgxTxRunner) WithinTx(ctx context.Context, fn func(ctx context.Context) error) (err error) {
	if ctx == nil {
		return errors.New("transaction had nil context")
	}

	if ctx.Value(TxKeyValue) != nil {
		return errors.New("nested transactions not allowed")
	}

	var tx pgx.Tx
	tx, err = r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}

	committed := false

	defer func() {
		if p := recover(); p != nil {
			if !committed {
				rollback(ctx, tx, "error during tx rollback after panic")
			}
			telemetry.Log().ErrorContext(ctx, "transaction function panicked", slog.Any("panic", p))
			err = fmt.Errorf("transaction panicked: %v", p)
		}
	}()

	ctx = context.WithValue(ctx, TxKeyValue, tx)

	err = fn(ctx)
	if err != nil {
		rollback(ctx, tx, "error during tx rollback after usecase error")
		return err
	}

	err = tx.Commit(ctx)
	if err != nil {
		telemetry.Log().ErrorContext(ctx, "error during tx commit", telemetry.Err(err))
		rollback(ctx, tx, "error during tx rollback after commit failure")
		return fmt.Errorf("commit transaction: %w", err)
	}
	committed = true
	return nil
}

// rollbackTimeout bounds a rollback that runs after the caller's context
// is gone.
const rollbackTimeout = 5 * time.Second

// rollback rolls tx back on a context detached from ctx's cancellation:
// the usual reason to roll back is that ctx was cancelled (client gone,
// request timeout), and a rollback on a dead context fails before it
// reaches Postgres, so pgx destroys the pooled connection instead of
// returning it. ErrTxClosed means the tx already ended; nothing to log.
func rollback(ctx context.Context, tx pgx.Tx, msg string) {
	rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
	defer cancel()
	err := tx.Rollback(rbCtx)
	if err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		telemetry.Log().ErrorContext(rbCtx, msg, telemetry.Err(err))
	}
}
