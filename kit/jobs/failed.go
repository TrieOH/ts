package jobs

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"
	"uuid"

	"github.com/TrieOH/ts/kit/telemetry"
)

// Failed is a job that was dropped without succeeding: its retries ran out, or
// no retry could fix it.
type Failed struct {
	ID       uuid.UUID
	Name     string
	Args     json.RawMessage // may hold private data: never show or log it
	Error    string
	Attempts int
	At       time.Time
}

// FailedStore keeps failed jobs, so they can be seen and queued again. Without
// one a job that fails for good is logged and gone.
type FailedStore interface {
	Save(ctx context.Context, f Failed) error
	// List is the newest first, without their Args.
	List(ctx context.Context, limit int) ([]Failed, error)
	// Take removes one and returns it whole.
	Take(ctx context.Context, id uuid.UUID) (*Failed, error)
	// Forget removes those from before.
	Forget(ctx context.Context, before time.Time) error
}

// WithFailed saves the jobs that fail for good in s.
func WithFailed(s FailedStore) RegistryOption { return func(r *Registry) { r.failed = s } }

// saveTimeout bounds saving a failed job, which outlives the job's own
// context.
const saveTimeout = 5 * time.Second

// lost saves a job that is dropped. A store that can't is logged: the job is
// lost either way.
func (r *Registry) lost(ctx context.Context, env Envelope, attempt int, cause error) {
	if r.failed == nil {
		return
	}
	f := Failed{ID: uuid.NewV7(), Name: env.Kind, Args: env.Args, Attempts: attempt, At: time.Now(), Error: "the queue gave up on it"}
	if cause != nil {
		f.Error = cause.Error()
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
	defer cancel()
	err := r.failed.Save(ctx, f)
	if err != nil {
		telemetry.Log().ErrorContext(ctx, "failed job not saved", slog.String("kind", env.Kind), telemetry.Err(err))
	}
}
