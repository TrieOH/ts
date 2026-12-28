package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/TrieOH/ts/kit/commit"
)

// List is the jobs of a feature: what each is called, when it runs and the
// function that does it.
//
//	func (o *Operations) Jobs() jobs.List {
//		return jobs.List{
//			jobs.On("webhook.deliver", o.Deliver, jobs.GiveUp(o.Fail)),
//			jobs.Every(6*time.Hour, "webhook.redrive", o.Redrive),
//			jobs.Daily("webhook.forget", o.Forget),
//		}
//	}
//
// It is the only place a job is declared: the manager (kit/backend/jobs) runs
// what the lists hold, and ts gen writes the typed calls that queue them.
type List []Entry

// Entry is one job of a List: On, Every or Daily makes it.
type Entry struct {
	kind  *kind
	every time.Duration
}

// Name is what the job is called in the queue. It is written out rather than
// taken from the function, so renaming that doesn't lose the jobs waiting.
func (e Entry) Name() string { return e.kind.name }

// Schedule is how often it runs by itself, 0 for one that is only queued.
func (e Entry) Schedule() time.Duration { return e.every }

// Lister has jobs: a feature's operations, or the generated server, which has
// those of every feature.
type Lister interface{ Jobs() List }

// Jobs makes a List a Lister.
func (l List) Jobs() List { return l }

// On declares a job that code queues, with a T: an id, or a type of models.
func On[T any](name string, work func(ctx context.Context, arg T) error, opts ...Option[T]) Entry {
	k := &kind{name: name, work: func(ctx context.Context, args json.RawMessage) error {
		arg, err := decode[T](name, args)
		if err != nil {
			return err
		}
		return work(ctx, arg)
	}}
	for _, opt := range opts {
		opt(k)
	}
	return Entry{kind: k}
}

// Day is how often a Daily job runs.
const Day = 24 * time.Hour

// Every declares a job that runs by itself, that often. At what time is the
// deploy's to say. Code can queue it too.
func Every(interval time.Duration, name string, work func(ctx context.Context) error) Entry {
	return Entry{every: interval, kind: &kind{name: name, work: func(ctx context.Context, _ json.RawMessage) error { return work(ctx) }}}
}

// Daily is Every day.
func Daily(name string, work func(ctx context.Context) error) Entry { return Every(Day, name, work) }

// GiveUp runs fn with a job whose retries ran out, before it is dropped. One
// that fails is tried again.
func GiveUp[T any](fn func(ctx context.Context, arg T) error) Option[T] {
	return func(k *kind) {
		k.fail = func(ctx context.Context, args json.RawMessage) error {
			arg, err := decode[T](k.name, args)
			if err != nil {
				return err
			}
			return fn(ctx, arg)
		}
	}
}

// ErrTwice is returned for two jobs with one name.
var ErrTwice = errors.New("two jobs have the same name")

// Collect puts the jobs of every list into one registry.
func Collect(lists []Lister, opts ...RegistryOption) (*Registry, error) {
	r := NewRegistry(opts...)
	for _, l := range lists {
		for _, e := range l.Jobs() {
			if _, twice := r.kinds[e.kind.name]; twice {
				return nil, fmt.Errorf("%w: %s", ErrTwice, e.kind.name)
			}
			e.kind.every = e.every
			r.kinds[e.kind.name] = e.kind
		}
	}
	return r, nil
}

// Has reports whether a job of that name is registered.
func (r *Registry) Has(name string) bool { _, ok := r.kinds[name]; return ok }

// Intervals are how often the scheduled jobs run, each once, shortest first.
func (r *Registry) Intervals() []time.Duration {
	var out []time.Duration
	for _, k := range r.kinds {
		if k.every > 0 && !slices.Contains(out, k.every) {
			out = append(out, k.every)
		}
	}
	slices.Sort(out)
	return out
}

// Scheduled are the names of the jobs that run every interval, sorted.
func (r *Registry) Scheduled(interval time.Duration) []string {
	var out []string
	for name, k := range r.kinds {
		if k.every == interval {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// Signal is a message for whoever carries the queue, not work for a function
// here: "purge this from the cache" for the Worker on Cloudflare. A carrier
// inside the process has nobody to tell and drops it.
type Signal interface {
	Job
	// ForCarrier only marks the type.
	ForCarrier()
}

// SendOption changes how Send queues a job.
type SendOption func(*sending)

type sending struct {
	after time.Duration
	now   bool
}

// After queues the job to run no sooner than delay from now.
func After(delay time.Duration) SendOption { return func(s *sending) { s.after = delay } }

// BeforeCommit queues the job without waiting for the transaction it's in, so
// a queue that refuses it rolls that back. The job may then run before the
// commit, or for something that was rolled back, and has to cope: give it an
// After that is longer than the transaction.
func BeforeCommit() SendOption { return func(s *sending) { s.now = true } }

// Send queues the job called name with arg. The calls ts gen writes use it.
func Send(ctx context.Context, q DelayedEnqueuer, name string, arg any, opts ...SendOption) error {
	var s sending
	for _, opt := range opts {
		opt(&s)
	}
	if s.now {
		ctx = commit.Now(ctx)
	}
	if s.after > 0 {
		return q.EnqueueAfter(ctx, New(name, arg), s.after)
	}
	return q.Enqueue(ctx, New(name, arg))
}
