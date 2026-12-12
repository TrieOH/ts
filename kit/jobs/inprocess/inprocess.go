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
	registry *jobs.Registry
	opts     Options

	mu       sync.RWMutex
	stopped  bool
	queue    chan jobs.Envelope
	tickStop chan struct{}

	// ctx is what handlers run under. It is cancelled only when Stop's
	// drain window runs out, so queued work gets to finish normally.
	ctx     context.Context
	cancel  context.CancelFunc
	workers sync.WaitGroup
	tickers sync.WaitGroup
}

var _ jobs.DelayedEnqueuer = (*Runner)(nil)

func New(registry *jobs.Registry, opts Options) *Runner {
	opts = opts.withDefaults()
	ctx, cancel := context.WithCancel(context.Background())
	return &Runner{
		registry: registry,
		opts:     opts,
		queue:    make(chan jobs.Envelope, opts.QueueSize),
		tickStop: make(chan struct{}),
		ctx:      ctx,
		cancel:   cancel,
	}
}

// Enqueue queues a job without blocking the request path.
func (r *Runner) Enqueue(ctx context.Context, job jobs.Job) error {
	env, err := jobs.Encode(ctx, job)
	if err != nil {
		return err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.stopped {
		return ErrStopped
	}
	select {
	case r.queue <- env:
		return nil
	default:
		return ErrQueueFull
	}
}

// EnqueueAfter queues a job once delay has passed. The wait is a timer in
// memory, lost if the process stops first, like any queued work here.
func (r *Runner) EnqueueAfter(ctx context.Context, job jobs.Job, delay time.Duration) error {
	if delay > jobs.MaxDelay {
		return jobs.ErrDelayTooLong
	}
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

// Start launches the workers and one ticker per periodic job.
func (r *Runner) Start(periodic ...jobs.Periodic) {
	for range r.opts.Workers {
		r.workers.Add(1)
		go r.work()
	}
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
	for env := range r.queue {
		r.run(env)
	}
}

// run hands env to the registry until it stops asking for a retry. The
// wait between attempts is held here, so a retrying job keeps its worker.
func (r *Runner) run(env jobs.Envelope) {
	for attempt := 1; ; attempt++ {
		res := r.registry.Handle(r.ctx, jobs.Delivery{Envelope: env, Attempt: attempt})
		if res.Outcome != jobs.Retry {
			return
		}
		select {
		case <-time.After(res.After):
		case <-r.ctx.Done():
			telemetry.Log().ErrorContext(r.ctx, "job lost on shutdown", slog.String("kind", env.Kind), slog.Int("attempts", attempt))
			return
		}
	}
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
