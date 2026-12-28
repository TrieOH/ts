package backendtest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/TrieOH/ts/kit/backend"
	libjobs "github.com/TrieOH/ts/kit/jobs"
)

// Jobs is a job manager for tests. It keeps what is queued, until a test looks
// at it or runs it.
type Jobs struct {
	mu       sync.Mutex
	registry *libjobs.Registry
	queued   []Queued
}

var _ backend.Jobs = (*Jobs)(nil)

// Queued is a job that waits, and how long it was asked to wait.
type Queued struct {
	libjobs.Envelope

	After time.Duration
	// Signal says it's for whoever carries the queue, and not work.
	Signal bool
}

func (j *Jobs) Enqueue(ctx context.Context, job libjobs.Job) error {
	return j.EnqueueAfter(ctx, job, 0)
}

func (j *Jobs) EnqueueAfter(ctx context.Context, job libjobs.Job, after time.Duration) error {
	env, err := libjobs.Encode(ctx, job)
	if err != nil {
		return err
	}
	_, signal := job.(libjobs.Signal)
	j.mu.Lock()
	defer j.mu.Unlock()
	j.queued = append(j.queued, Queued{Envelope: env, After: after, Signal: signal})
	return nil
}

func (j *Jobs) Start(lists ...libjobs.Lister) error {
	registry, err := libjobs.Collect(lists)
	j.mu.Lock()
	defer j.mu.Unlock()
	j.registry = registry
	return err
}

func (j *Jobs) Served() bool          { return true }
func (j *Jobs) Handler() http.Handler { return nil }

func (j *Jobs) Command(context.Context, io.Writer) (bool, error) { return false, nil }

// Registry is what Start got.
func (j *Jobs) Registry() *libjobs.Registry {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.registry
}

// Take empties the queue, and gives what was in it.
func (j *Jobs) Take() []Queued {
	j.mu.Lock()
	defer j.mu.Unlock()
	taken := j.queued
	j.queued = nil
	return taken
}

// due takes out the jobs that wait for nothing, and the ones of those names.
func (j *Jobs) due(delayed []string) []Queued {
	j.mu.Lock()
	defer j.mu.Unlock()
	var due, rest []Queued
	for _, job := range j.queued {
		if job.After <= 0 || slices.Contains(delayed, job.Kind) {
			due = append(due, job)
		} else {
			rest = append(rest, job)
		}
	}
	j.queued = rest
	return due
}

// Work runs the jobs that are due, and the ones they queue. The delayed ones of
// those names run too, once. A job that fails isn't tried again. One
// that nobody declared fails the test.
func (j *Jobs) Work(tb TB, delayed ...string) {
	tb.Helper()
	for due := j.due(delayed); len(due) > 0; due = j.due(nil) {
		for _, job := range due {
			if job.Signal {
				continue
			}
			err := j.Registry().Dispatch(context.Background(), job.Envelope)
			if errors.Is(err, libjobs.ErrUnknownKind) {
				tb.Fatalf("%v", err)
			}
		}
	}
}

// TB is a testing.TB, or a *rapid.T.
type TB interface {
	Helper()
	Fatalf(format string, args ...any)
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
			tb.Fatalf("%s: %v", name, err)
		}
		out = append(out, arg)
	}
	return out
}

// Run runs the job of that name, one of those from declares, as the queue
// does. arg is nil for one that takes nothing.
func Run(tb TB, from libjobs.Lister, name string, arg any) error {
	tb.Helper()
	registry, err := libjobs.Collect([]libjobs.Lister{from})
	if err != nil {
		tb.Fatalf("%v", err)
	}
	env, err := libjobs.Encode(context.Background(), libjobs.New(name, arg))
	if err != nil {
		tb.Fatalf("encode %s: %v", name, err)
	}
	return registry.Dispatch(context.Background(), env)
}

// Run runs one job of what Start got, by name. arg is nil for one that takes
// nothing.
func (j *Jobs) Run(name string, arg any) error {
	env, err := libjobs.Encode(context.Background(), libjobs.New(name, arg))
	if err != nil {
		return err
	}
	return j.Registry().Dispatch(context.Background(), env)
}
