// Package jobstest has a queue for tests, and the checks every queue must pass.
//
// The queue does what any other does, but when the test says so:
//
//	queue := jobstest.New()
//	// open the backend with jobs.Module(cfg, jobs.OnQueue(queue))
//	// send a request that queues a job
//	queue.Work(t)
package jobstest

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/TrieOH/ts/kit/jobs"
)

// TB is a testing.TB, or a *rapid.T.
type TB interface {
	Helper()
	Fatalf(format string, args ...any)
}

// Queue holds jobs until the test runs them or takes them. Its time only
// passes with Advance.
type Queue struct {
	mu       sync.Mutex
	registry *jobs.Registry // nil until Start
	now      time.Duration
	queued   []Queued
}

var _ jobs.Queue = (*Queue)(nil)

// Queued is a job on the queue.
type Queued struct {
	jobs.Envelope

	// After is how long it still has to wait.
	After time.Duration
	// Attempt is 1 until it fails.
	Attempt int
	// Signal says it's for whoever carries the queue (jobs.Signal), so it
	// never runs.
	Signal bool

	at time.Duration
}

func New() *Queue { return &Queue{} }

func (q *Queue) Enqueue(ctx context.Context, job jobs.Job) error {
	return q.EnqueueAfter(ctx, job, 0)
}

func (q *Queue) EnqueueAfter(ctx context.Context, job jobs.Job, delay time.Duration) error {
	env, err := jobs.Encode(ctx, job)
	if err != nil {
		return err
	}
	_, signal := job.(jobs.Signal)
	q.add(Queued{Envelope: env, Attempt: 1, Signal: signal}, delay)
	return nil
}

func (q *Queue) add(job Queued, delay time.Duration) {
	q.mu.Lock()
	defer q.mu.Unlock()
	job.at = q.now + max(delay, 0)
	q.queued = append(q.queued, job)
}

// Start sets who runs the jobs. None runs before Work or Advance.
func (q *Queue) Start(r *jobs.Registry) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.registry = r
}

func (q *Queue) Stop(context.Context) error { return nil }

// Take empties the queue, and gives what was in it.
func (q *Queue) Take() []Queued {
	q.mu.Lock()
	defer q.mu.Unlock()
	taken := q.queued
	q.queued = nil
	for i := range taken {
		taken[i].After = taken[i].at - q.now
	}
	return taken
}

// Work runs the jobs that wait for nothing, and the ones they queue. The
// delayed ones of those names run too, once. A job that fails goes back on the
// queue, delayed until its next attempt.
func (q *Queue) Work(tb TB, delayed ...string) {
	tb.Helper()
	q.mu.Lock()
	for i, job := range q.queued {
		if slices.Contains(delayed, job.Kind) {
			q.queued[i].at = q.now
		}
	}
	q.mu.Unlock()
	q.Advance(tb, 0)
}

// Advance lets time pass, and runs what is due meanwhile, in order.
func (q *Queue) Advance(tb TB, d time.Duration) {
	tb.Helper()
	q.mu.Lock()
	until := q.now + d
	q.mu.Unlock()
	for {
		job, ok := q.next(until)
		if !ok {
			return
		}
		if !job.Signal {
			q.handle(tb, job, false)
		}
	}
}

// next takes out the first job due by then, and moves the time to it, or to
// then if there is none.
func (q *Queue) next(until time.Duration) (Queued, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	first := -1
	for i, job := range q.queued {
		if job.at <= until && (first < 0 || job.at < q.queued[first].at) {
			first = i
		}
	}
	if first < 0 {
		q.now = until
		return Queued{}, false
	}
	job := q.queued[first]
	q.queued = slices.Delete(q.queued, first, first+1)
	q.now = max(q.now, job.at)
	return job, true
}

// Run runs one job now, and says how it went. What it queues waits for Work.
// arg is nil for a job that takes nothing.
func (q *Queue) Run(tb TB, name string, arg any) jobs.Outcome {
	tb.Helper()
	return q.handle(tb, encode(tb, name, arg), false)
}

// GiveUp hands over a job as one whose retries ran out.
func (q *Queue) GiveUp(tb TB, name string, arg any) jobs.Outcome {
	tb.Helper()
	return q.handle(tb, encode(tb, name, arg), true)
}

func encode(tb TB, name string, arg any) Queued {
	tb.Helper()
	env, err := jobs.Encode(context.Background(), jobs.New(name, arg))
	if err != nil {
		tb.Fatalf("jobstest: %v", err)
	}
	return Queued{Envelope: env, Attempt: 1}
}

func (q *Queue) handle(tb TB, job Queued, dead bool) jobs.Outcome {
	tb.Helper()
	q.mu.Lock()
	registry := q.registry
	q.mu.Unlock()
	if registry == nil || !registry.Has(job.Kind) {
		tb.Fatalf("jobstest: nobody declared the job %s", job.Kind)
	}
	res := registry.Handle(context.Background(), jobs.Delivery{Envelope: job.Envelope, Attempt: job.Attempt, Dead: dead})
	if res.Outcome == jobs.Retry {
		job.Attempt++
		q.add(job, res.After)
	}
	return res.Outcome
}

// Args are what the jobs of one name were queued with, in order.
func Args[T any](tb TB, queued []Queued, name string) []T {
	tb.Helper()
	var out []T
	for _, job := range queued {
		if job.Kind != name {
			continue
		}
		var arg T
		err := json.Unmarshal(job.Args, &arg)
		if err != nil {
			tb.Fatalf("jobstest: %s: %v", name, err)
		}
		out = append(out, arg)
	}
	return out
}
