package inprocess_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TrieOH/ts/kit/jobs"
	"github.com/TrieOH/ts/kit/jobs/inprocess"
)

type ping struct{}

func (ping) Kind() string { return "ping" }

func TestPeriodicRunOnStart(t *testing.T) {
	reg := jobs.NewRegistry()
	ran := make(chan struct{}, 1)
	jobs.Register(reg, func(context.Context, ping) error {
		select {
		case ran <- struct{}{}:
		default:
		}
		return nil
	})
	r := inprocess.New(inprocess.Options{})
	r.Start(reg)
	r.Schedule(jobs.Periodic{Job: ping{}, Every: time.Hour, RunOnStart: true})
	defer func() { _ = r.Stop(context.Background()) }()

	select {
	case <-ran:
	case <-time.After(2 * time.Second):
		t.Fatal("periodic job did not run on start")
	}
}

func TestStopDrainsAndRefuses(t *testing.T) {
	reg := jobs.NewRegistry()
	var calls atomic.Int32
	jobs.Register(reg, func(context.Context, ping) error {
		time.Sleep(10 * time.Millisecond)
		calls.Add(1)
		return nil
	})
	r := inprocess.New(inprocess.Options{Workers: 1})
	r.Start(reg)
	for range 3 {
		err := r.Enqueue(context.Background(), ping{})
		if err != nil {
			t.Fatal(err)
		}
	}
	err := r.Stop(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatalf("drained %d jobs, want 3", calls.Load())
	}
	err = r.Enqueue(context.Background(), ping{})
	if !errors.Is(err, inprocess.ErrStopped) {
		t.Fatalf("enqueue after stop = %v, want ErrStopped", err)
	}
}

// A job that waits for its next try leaves its worker to the others: with one
// worker, a job behind a failing one still runs.
func TestARetryHoldsNoWorker(t *testing.T) {
	reg := jobs.NewRegistry(jobs.WithPolicy(jobs.Policy{MaxAttempts: 3, Backoff: func(int) time.Duration { return time.Hour }}))
	jobs.RegisterFunc(reg, "fails", func(context.Context, struct{}) error { return errors.New("not yet") })
	ran := make(chan struct{})
	jobs.Register(reg, func(context.Context, ping) error { close(ran); return nil })
	r := inprocess.New(inprocess.Options{Workers: 1})
	r.Start(reg)
	defer func() { _ = r.Stop(context.Background()) }()

	for _, job := range []jobs.Job{jobs.New("fails", nil), ping{}} {
		err := r.Enqueue(t.Context(), job)
		if err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-ran:
	case <-time.After(2 * time.Second):
		t.Fatal("the job behind a failing one never ran")
	}
}
