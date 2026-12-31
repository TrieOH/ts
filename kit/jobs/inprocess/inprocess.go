// Package inprocess carries jobs inside a long-lived process: a bounded
// queue drained by a worker pool, with retries and backoff, plus a ticker
// per periodic job. It holds work in memory only — work still queued when
// the process dies is lost — the accepted trade for running in-process.
package inprocess

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/TrieOH/ts/kit/jobs"
	"github.com/TrieOH/ts/kit/telemetry"

	"go.opentelemetry.io/otel/trace"
)

// Options tunes the runner; zero values take the defaults. Retries follow
// the registry's policy, as with every carrier.
type Options struct {
	Workers   int // default 4
	QueueSize int // default 1024
}

func (o Options) withDefaults() Options {
	if o.Workers <= 0 {
		o.Workers = 4
	}
	if o.QueueSize <= 0 {
		o.QueueSize = 1024
	}
	return o
}

// ErrStopped is returned by Enqueue once the runner is stopping.
var ErrStopped = errors.New("inprocess: runner stopped")

// ErrQueueFull is returned by Enqueue when the queue is at capacity.
var ErrQueueFull = errors.New("inprocess: queue full")

type Runner struct {
	registry *jobs.Registry // nil until Start
	opts     Options

	mu       sync.RWMutex
	stopped  bool
	queue    chan jobs.Delivery
	tickStop chan struct{}

	// ctx is what handlers run under. It is cancelled only when Stop's
	// drain window runs out, so queued work gets to finish normally.
	ctx     context.Context
	cancel  context.CancelFunc
	workers sync.WaitGroup
	tickers sync.WaitGroup
}

var _ jobs.Queue = (*Runner)(nil)

func New(opts Options) *Runner {
	opts = opts.withDefaults()
	ctx, cancel := context.WithCancel(context.Background())
	return &Runner{
		opts:     opts,
		queue:    make(chan jobs.Delivery, opts.QueueSize),
		tickStop: make(chan struct{}),
		ctx:      ctx,
		cancel:   cancel,
	}
}

// Enqueue queues a job without blocking the request path. A jobs.Signal is for
// whoever carries the queue, and here nobody does, so it goes nowhere.
func (r *Runner) Enqueue(ctx context.Context, job jobs.Job) error {
	if _, ok := job.(jobs.Signal); ok {
		return nil
	}
	env, err := jobs.Encode(ctx, job)
	if err != nil {
		return err
	}
	return r.push(jobs.Delivery{Envelope: env, Attempt: 1})
}

func (r *Runner) push(d jobs.Delivery) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.stopped {
		return ErrStopped
	}
	select {
	case r.queue <- d:
		return nil
	default:
		return ErrQueueFull
	}
}

// EnqueueAfter queues a job once delay has passed. The wait is a timer in
// memory, lost if the process stops first, like any queued work here.
func (r *Runner) EnqueueAfter(ctx context.Context, job jobs.Job, delay time.Duration) error {
	if delay <= 0 {
		return r.Enqueue(ctx, job)
	}
	_, err := jobs.Encode(ctx, job)
	if err != nil {
		return err
	}
	// The runner's context, which outlives the caller's, carrying the
	// caller's trace so the job still joins it.
	later := trace.ContextWithSpanContext(r.ctx, trace.SpanContextFromContext(ctx))
	time.AfterFunc(delay, func() {
		err := r.Enqueue(later, job)
		if err != nil && !errors.Is(err, ErrStopped) {
			telemetry.Log().ErrorContext(ctx, "delayed job not enqueued", slog.String("kind", job.Kind()), telemetry.Err(err))
		}
	})
	return nil
}

// Start launches the workers. What was queued before is waiting for them.
func (r *Runner) Start(registry *jobs.Registry) {
	r.registry = registry
	for range r.opts.Workers {
		r.workers.Add(1)
		go r.work()
	}
}

// Schedule launches one ticker per periodic job.
func (r *Runner) Schedule(periodic ...jobs.Periodic) {
	for _, p := range periodic {
		r.tickers.Add(1)
		go r.tick(p)
	}
}

// Stop stops the tickers, refuses new work, and lets queued work drain
// until ctx is done; then it cancels whatever is still running and waits
// for it to return.
func (r *Runner) Stop(ctx context.Context) error {
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return nil
	}
	r.stopped = true
	close(r.tickStop)
	close(r.queue)
	r.mu.Unlock()

	r.tickers.Wait()
	drained := make(chan struct{})
	go func() {
		r.workers.Wait()
		close(drained)
	}()
	select {
	case <-drained:
		r.cancel()
		return nil
	case <-ctx.Done():
		r.cancel()
		<-drained
		return ctx.Err()
	}
}

func (r *Runner) work() {
	defer r.workers.Done()
	for d := range r.queue {
		r.run(d)
	}
}

// run hands a job to the registry. One to retry waits outside the queue, so
// it holds no worker meanwhile.
func (r *Runner) run(d jobs.Delivery) {
	res := r.registry.Handle(r.ctx, d)
	if res.Outcome == jobs.Retry {
		d.Attempt++
		r.again(d, res.After)
	}
}

// fullWait is how long a retry waits for room in a full queue.
const fullWait = time.Second

func (r *Runner) again(d jobs.Delivery, wait time.Duration) {
	time.AfterFunc(wait, func() {
		err := r.push(d)
		switch {
		case errors.Is(err, ErrQueueFull):
			r.again(d, fullWait)
		case err != nil:
			telemetry.Log().ErrorContext(r.ctx, "job lost on shutdown", slog.String("kind", d.Kind), slog.Int("attempts", d.Attempt-1))
		}
	})
}

func (r *Runner) tick(p jobs.Periodic) {
	defer r.tickers.Done()
	if p.RunOnStart {
		r.enqueuePeriodic(p)
	}
	ticker := time.NewTicker(p.Every)
	defer ticker.Stop()
	for {
		select {
		case <-r.tickStop:
			return
		case <-ticker.C:
			r.enqueuePeriodic(p)
		}
	}
}

func (r *Runner) enqueuePeriodic(p jobs.Periodic) {
	err := r.Enqueue(r.ctx, p.Job)
	if err != nil && !errors.Is(err, ErrStopped) {
		telemetry.Log().ErrorContext(r.ctx, "periodic job not enqueued", slog.String("kind", p.Job.Kind()), telemetry.Err(err))
	}
}
