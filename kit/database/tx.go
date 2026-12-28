package database

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/TrieOH/ts/kit/commit"
	"github.com/TrieOH/ts/kit/telemetry"

	"github.com/jackc/pgx/v5"
)

type TxKey struct{}

var TxKeyValue = TxKey{}

// WithTx runs fn in a transaction with the database's default isolation,
// read-write. It commits when fn returns nil and rolls back otherwise. The
// queries fn runs with the context it's given join the transaction. One inside
// another is refused, not flattened. What commit.After holds back, like a job,
// goes once it committed.
func (t *Tx) WithTx(ctx context.Context, fn func(ctx context.Context) error) (err error) {
	if ctx == nil {
		return errors.New("transaction had nil context")
	}

	if ctx.Value(TxKeyValue) != nil {
		return errors.New("nested transactions not allowed")
	}

	var tx pgx.Tx
	tx, err = t.pool.BeginTx(ctx, pgx.TxOptions{})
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

	inside, release := commit.Hold(context.WithValue(ctx, TxKeyValue, tx))

	err = fn(inside)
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
	release()
	return nil
}

// InTx is WithTx for a fn that has a result. An error leaves none.
func (t *Tx) InTx[T any](ctx context.Context, fn func(ctx context.Context) (T, error)) (T, error) {
	var out T
	err := t.WithTx(ctx, func(ctx context.Context) error {
		var err error
		out, err = fn(ctx)
		return err
	})
	if err != nil {
		var none T
		return none, err
	}
	return out, nil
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
