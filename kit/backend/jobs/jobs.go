// Package jobs is the kit's job manager: the one thing a backend connects to
// have jobs (ADR-0011, ADR-0055). It gathers what every feature declares, runs
// it, and takes what they queue wherever the deploy says.
//
// That is the jobs URL: empty keeps jobs in the process; set (on Cloudflare,
// by the Worker) POSTs them to a queue, which delivers them back to the /_jobs
// endpoint the kit mounts.
//
// Deps.Jobs works as soon as the module opens, so features can hold it. Build
// hands the features over later, with Start, and what was queued before waits.
package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/TrieOH/ts/kit/backend"
	"github.com/TrieOH/ts/kit/commit"
	libconfig "github.com/TrieOH/ts/kit/config"
	libjobs "github.com/TrieOH/ts/kit/jobs"
	"github.com/TrieOH/ts/kit/jobs/httpjobs"
	"github.com/TrieOH/ts/kit/jobs/inprocess"
	"github.com/TrieOH/ts/kit/telemetry"
)

// drainTimeout bounds how long shutdown waits for running jobs.
const drainTimeout = 15 * time.Second

// Option turns on something the manager doesn't do by itself.
type Option func(*carrier)

// KeepFailed saves the jobs that fail for good, for as long as given, instead
// of only logging them. ts jobs failed lists them, and ts jobs retry queues
// one again. It needs the postgres module, and the table of ts add
// failed-jobs.
//
// What is saved holds the job's arguments, which can be private: a link that
// resets a password, say. That's why there is always an end to it.
func KeepFailed(keep time.Duration) Option { return func(c *carrier) { c.keep = keep } }

// OnQueue uses a queue of the caller's instead of the one of the jobs URL. One
// with a Schedule method, like inprocess has, runs the jobs with a schedule.
// Without it they wait for a clock outside (jobs.ScheduledMessage).
func OnQueue(q libjobs.Queue) Option { return func(c *carrier) { c.queue = q } }

// ErrNoDatabase is returned by Start when failed jobs are to be kept and there
// is no database to keep them in.
var ErrNoDatabase = errors.New("jobs: KeepFailed needs the postgres module")

// Module fills Deps.Jobs with the manager, on the queue of cfg's URL
// (JOBS_URL).
func Module(cfg libconfig.Jobs, opts ...Option) backend.Module {
	return backend.Module{
		Name: "jobs",
		Open: func(_ context.Context, d *backend.Deps) (backend.Close, error) {
			c, err := newCarrier(cfg.URL, cfg.Secret)
			if err != nil {
				return nil, err
			}
			c.command = cfg.Command
			for _, opt := range opts {
				opt(c)
			}
			if c.keep > 0 {
				c.failed = &failedTable{deps: d}
			}
			d.Jobs = c
			return c.close, nil
		},
	}
}

// carrier implements backend.Jobs: it holds what every feature declared, and
// takes what they queue to the queue, once their transaction commits.
type carrier struct {
	queue libjobs.Queue

	command string        // the one thing to do instead of serving
	keep    time.Duration // how long failed jobs are kept, 0 for not at all
	failed  *failedTable  // nil unless they are kept

	mu       sync.RWMutex
	registry *libjobs.Registry // nil until Start
}

var _ backend.Jobs = (*carrier)(nil)

func newCarrier(jobsURL, secret string) (*carrier, error) {
	if jobsURL == "" {
		return &carrier{queue: inprocess.New(inprocess.Options{})}, nil
	}
	q, err := httpjobs.NewQueue(jobsURL, secret)
	if err != nil {
		return nil, fmt.Errorf("jobs carrier: %w", err)
	}
	return &carrier{queue: q}, nil
}

func (c *carrier) Enqueue(ctx context.Context, job libjobs.Job) error {
	return c.EnqueueAfter(ctx, job, 0)
}

// EnqueueAfter queues a job once the transaction ctx is in commits, or now
// without one. Inside a transaction a queue that refuses the job is logged,
// not returned: what it was about is saved already.
func (c *carrier) EnqueueAfter(ctx context.Context, job libjobs.Job, delay time.Duration) error {
	err := c.check(ctx, job)
	if err != nil {
		return err
	}
	if !commit.Waiting(ctx) {
		return c.queue.EnqueueAfter(ctx, job, delay)
	}
	commit.After(ctx, func() {
		err := c.queue.EnqueueAfter(context.WithoutCancel(commit.Now(ctx)), job, delay)
		if err != nil {
			telemetry.Log().ErrorContext(ctx, "job not queued after its transaction", slog.String("kind", job.Kind()), telemetry.Err(err))
		}
	})
	return nil
}

// check refuses what could never run: a job nobody declared, or one that
// isn't JSON.
func (c *carrier) check(ctx context.Context, job libjobs.Job) error {
	c.mu.RLock()
	registry := c.registry
	c.mu.RUnlock()
	_, signal := job.(libjobs.Signal)
	if registry != nil && !signal && !registry.Has(job.Kind()) {
		return fmt.Errorf("%w: %q", libjobs.ErrUnknownKind, job.Kind())
	}
	_, err := libjobs.Encode(ctx, job)
	return err
}

// Start hands over the jobs of every list and starts running them. In-process
// the jobs with a schedule run once now, then every interval; over HTTP a
// clock outside says when (jobs.ScheduledMessage), and the kit mounts the
// endpoint it all arrives at.
func (c *carrier) Start(lists ...libjobs.Lister) error {
	var opts []libjobs.RegistryOption
	if c.failed != nil {
		if c.failed.deps.DB == nil {
			return ErrNoDatabase
		}
		opts = append(opts, libjobs.WithFailed(c.failed))
		lists = append(lists, libjobs.List{libjobs.Daily(forgetJob, func(ctx context.Context) error {
			return c.failed.Forget(ctx, time.Now().Add(-c.keep))
		})})
	}
	registry, err := libjobs.Collect(lists, opts...)
	if err != nil {
		return err
	}
	intervals := registry.Intervals()
	registry.Schedule(c)
	periodic := make([]libjobs.Periodic, 0, len(intervals))
	for _, every := range intervals {
		if c.command != "" {
			break // it's here for one job, not for the schedule
		}
		periodic = append(periodic, libjobs.Periodic{Job: libjobs.ScheduledMessage{Every: every.String()}, Every: every, RunOnStart: true})
	}
	c.serve(registry, periodic...)
	return nil
}

// serve starts delivery. Doing it twice is a wiring bug and panics.
func (c *carrier) serve(registry *libjobs.Registry, periodic ...libjobs.Periodic) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.registry != nil {
		panic("jobs: started twice")
	}
	c.registry = registry
	c.queue.Start(registry)
	if clock, ok := c.queue.(interface {
		Schedule(periodic ...libjobs.Periodic)
	}); ok {
		clock.Schedule(periodic...)
	}
}

func (c *carrier) Served() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.registry != nil
}

func (c *carrier) Handler() http.Handler {
	if q, ok := c.queue.(interface{ Handler() http.Handler }); ok {
		return q.Handler()
	}
	return nil
}

func (c *carrier) close(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, drainTimeout)
	defer cancel()
	return c.queue.Stop(ctx)
}
