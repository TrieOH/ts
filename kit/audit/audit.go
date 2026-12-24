// Package audit is the engine of a Backend's audit log (ADR-0029): how an
// entry reaches the database, and which values it may keep. The Backend says
// what an event and an entry are, who is acting, and which fields it allows.
//
// There are two ways in:
//
//   - Record, inside the transaction of the change it describes. Both commit
//     or neither does. Use it for every important action that succeeded.
//   - Observe, after the fact, for everything else: routine events, and
//     attempts that failed (FailedIf). It never fails the caller.
package audit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/TrieOH/ts/kit/database"
	libjobs "github.com/TrieOH/ts/kit/jobs"
	"github.com/TrieOH/ts/kit/telemetry"
)

// What Observe may cost the request, at worst. The insert is one short
// query; when it can't finish in time the entry goes to a job instead.
const (
	observeTimeout = 300 * time.Millisecond
	enqueueTimeout = time.Second
)

// AppendJob is the job that writes an entry Observe couldn't. Its args are
// the entry.
const AppendJob = "audit.append"

var errNoTransaction = errors.New("audit: Record called outside a transaction; the entry would not commit with its change")

// Log writes entries. Event is what a feature says happened, and Entry is the
// row it becomes, which must survive JSON. A nil *Log records nothing, for the
// tests that aren't about it.
//
// An Entry's LogValue is a group of what a lost one may show in the logs,
// which leave the service: its ids and action, never an IP or a value.
type Log[Event any, Entry slog.LogValuer] struct {
	// Entry makes the row of an event. The actor and where they called from
	// come from the context. failed marks an attempt that didn't go through.
	Entry func(ctx context.Context, event Event, failed bool) (Entry, error)
	// Insert writes the row, on the context's transaction when it carries
	// one. A row that is already there is no error, so a job can repeat it.
	Insert func(ctx context.Context, entry Entry) error
	Jobs   libjobs.Enqueuer
}

// Record writes the event in ctx's transaction, and fails without one. The
// caller returns its error, so a change never commits without its entry.
func (l *Log[Event, Entry]) Record(ctx context.Context, event Event) error {
	if l == nil {
		return nil
	}
	entry, err := l.Entry(ctx, event, false)
	if err != nil {
		return err
	}
	if ctx.Value(database.TxKeyValue) == nil {
		return fmt.Errorf("%w: %s", errNoTransaction, entry.LogValue())
	}
	err = l.Insert(ctx, entry)
	if err != nil {
		return fmt.Errorf("record audit entry %s: %w", entry.LogValue(), err)
	}
	return nil
}

// FailedIf observes an attempt that didn't go through, when there is an err.
func (l *Log[Event, Entry]) FailedIf(ctx context.Context, err error, event Event) {
	if err != nil {
		l.observe(ctx, event, true)
	}
}

// Observe writes the event on its own, after what it describes happened:
// call it once the transaction has committed. It never fails or holds up the
// caller: a write that doesn't finish within observeTimeout is handed to a
// job, which retries it, and an entry that can't be queued either is logged
// as lost.
func (l *Log[Event, Entry]) Observe(ctx context.Context, event Event) {
	l.observe(ctx, event, false)
}

func (l *Log[Event, Entry]) observe(ctx context.Context, event Event, failed bool) {
	if l == nil {
		return
	}
	entry, err := l.Entry(ctx, event, failed)
	if err != nil {
		telemetry.Log().ErrorContext(ctx, "audit entry lost", telemetry.Err(err))
		return
	}
	// The client leaving must not lose the entry.
	ctx = context.WithoutCancel(database.WithoutTx(ctx))

	err = within(ctx, observeTimeout, func(ctx context.Context) error { return l.Insert(ctx, entry) })
	if err == nil {
		return
	}
	level, msg := slog.LevelWarn, "audit entry queued: its write failed"
	queueErr := within(ctx, enqueueTimeout, func(ctx context.Context) error {
		return l.Jobs.Enqueue(ctx, libjobs.New(AppendJob, entry))
	})
	if queueErr != nil {
		level, msg = slog.LevelError, "audit entry lost"
	}
	telemetry.Log().LogAttrs(ctx, level, msg, append(entry.LogValue().Group(), telemetry.Err(errors.Join(err, queueErr)))...)
}

func within(ctx context.Context, d time.Duration, fn func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	return fn(ctx)
}

// Register has reg write the entries Observe left to a job.
func (l *Log[Event, Entry]) Register(reg *libjobs.Registry) {
	libjobs.RegisterFunc(reg, AppendJob, func(ctx context.Context, entry Entry) error { return l.Insert(ctx, entry) })
}
