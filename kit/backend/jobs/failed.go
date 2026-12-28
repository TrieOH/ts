package jobs

import (
	"context"
	_ "embed" // the migration
	"errors"
	"fmt"
	"time"
	"uuid"

	"github.com/TrieOH/ts/kit/backend"
	libjobs "github.com/TrieOH/ts/kit/jobs"

	"github.com/jackc/pgx/v5"
)

// FailedMigration makes the table of KeepFailed. ts add failed-jobs writes it
// into a backend's migrations.
//
//go:embed failed_jobs.sql
var FailedMigration string

// forgetJob deletes the failed jobs past the time they are kept.
const forgetJob = "jobs.forget_failed"

// failedTable is the failed_jobs table, which ts add failed-jobs makes. It
// reads the pool when it's used: the postgres module may open after this one.
type failedTable struct{ deps *backend.Deps }

var _ libjobs.FailedStore = (*failedTable)(nil)

func (t *failedTable) Save(ctx context.Context, f libjobs.Failed) error {
	_, err := t.deps.DB.Exec(ctx,
		`INSERT INTO failed_jobs (id, name, args, error, attempts, failed_at) VALUES ($1, $2, $3, $4, $5, $6)`,
		f.ID.String(), f.Name, []byte(f.Args), f.Error, f.Attempts, f.At)
	return err
}

func (t *failedTable) List(ctx context.Context, limit int) ([]libjobs.Failed, error) {
	rows, err := t.deps.DB.Query(ctx, `SELECT id::text, name, error, attempts, failed_at FROM failed_jobs ORDER BY failed_at DESC, id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (libjobs.Failed, error) {
		var f libjobs.Failed
		var id string
		err := row.Scan(&id, &f.Name, &f.Error, &f.Attempts, &f.At)
		if err != nil {
			return f, err
		}
		f.ID, err = uuid.Parse(id)
		return f, err
	})
}

func (t *failedTable) Take(ctx context.Context, id uuid.UUID) (*libjobs.Failed, error) {
	f := &libjobs.Failed{ID: id}
	var args []byte
	err := t.deps.DB.QueryRow(ctx, `DELETE FROM failed_jobs WHERE id = $1 RETURNING name, args, error, attempts, failed_at`, id.String()).
		Scan(&f.Name, &args, &f.Error, &f.Attempts, &f.At)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("no failed job %s", id)
	}
	f.Args = args
	return f, err
}

func (t *failedTable) Forget(ctx context.Context, before time.Time) error {
	_, err := t.deps.DB.Exec(ctx, `DELETE FROM failed_jobs WHERE failed_at < $1`, before)
	return err
}
