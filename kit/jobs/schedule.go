package jobs

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ScheduledKind is the message a clock sends: "it's time for the jobs of this
// interval". The clock (a cron, a timer) only knows the interval, so a new job
// changes nothing where the backend is deployed.
const ScheduledKind = "jobs.scheduled"

// ScheduledMessage is ScheduledKind's message. Every is a Go duration: "24h".
type ScheduledMessage struct {
	Every string `json:"every"`
}

// Kind makes it something the queue carries.
func (ScheduledMessage) Kind() string { return ScheduledKind }

// ErrNothingScheduled is returned for an interval no job has: the clock and
// the jobs disagree.
var ErrNothingScheduled = errors.New("no job runs at this interval")

// Schedule has r answer ScheduledKind: it queues every job of the interval, on
// its own, so one that fails is retried without the others.
func (r *Registry) Schedule(q Enqueuer) {
	RegisterFunc(r, ScheduledKind, func(ctx context.Context, m ScheduledMessage) error {
		every, err := time.ParseDuration(m.Every)
		if err != nil {
			return Permanent(err)
		}
		names := r.Scheduled(every)
		if len(names) == 0 {
			return Permanent(fmt.Errorf("%w: %s", ErrNothingScheduled, m.Every))
		}
		var failed []error
		for _, name := range names {
			failed = append(failed, q.Enqueue(ctx, scheduled{funcJob{kind: name}}))
		}
		return errors.Join(failed...)
	})
}

// scheduled is a job the clock started.
type scheduled struct{ funcJob }

// laterKind carries a job through a queue that can't hold a message for as
// long as the job waits: it is queued again until its time comes.
const laterKind = "jobs.later"

type laterMessage struct {
	At  time.Time `json:"at"`
	Job Envelope  `json:"job"`
}

// carried is an Envelope as the Job it holds, trace and all.
type carried struct{ Envelope }

func (c carried) Kind() string { return c.Envelope.Kind }

func (c carried) MarshalJSON() ([]byte, error) {
	if len(c.Args) == 0 {
		return []byte("{}"), nil
	}
	return c.Args, nil
}

// Hop gives q, which holds a message for limit at most, delays of any length.
// r answers for the hops, so q's deliveries have to reach it.
func (r *Registry) Hop(q DelayedEnqueuer, limit time.Duration) {
	RegisterFunc(r, laterKind, func(ctx context.Context, m laterMessage) error {
		return EnqueueLater(ctx, q, carried{m.Job}, time.Until(m.At), limit)
	})
}

// EnqueueLater queues job on q after delay, in hops when that is over limit.
func EnqueueLater(ctx context.Context, q DelayedEnqueuer, job Job, delay, limit time.Duration) error {
	if delay <= limit {
		return q.EnqueueAfter(ctx, job, max(delay, 0))
	}
	env, err := Encode(ctx, job)
	if err != nil {
		return err
	}
	return q.EnqueueAfter(ctx, New(laterKind, laterMessage{At: time.Now().Add(delay), Job: env}), limit)
}
