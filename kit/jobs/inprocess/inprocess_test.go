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

var fast = jobs.WithPolicy(jobs.Policy{MaxAttempts: 3, Backoff: jobs.Exponential(time.Millisecond, 10*time.Millisecond)})

type giveUp struct{}

func (giveUp) Kind() string { return "ping.give_up" }

// A job out of attempts runs its give-up, as on any carrier.
func TestGivesUpAfterTheAttempts(t *testing.T) {
	reg := jobs.NewRegistry(fast)
	var calls atomic.Int32
	gaveUp := make(chan struct{})
	jobs.Register(reg, func(context.Context, ping) error {
		calls.Add(1)
		return errors.New("down")
	}, jobs.GiveUpWith(func(ping) jobs.Job { return giveUp{} }))
	jobs.Register(reg, func(context.Context, giveUp) error {
		close(gaveUp)
		return nil
	})
	r := inprocess.New(reg, inprocess.Options{})
	r.Start()
	defer func() { _ = r.Stop(context.Background()) }()

	err := r.Enqueue(context.Background(), ping{})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-gaveUp:
	case <-time.After(2 * time.Second):
		t.Fatalf("no give-up; calls = %d", calls.Load())
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("calls = %d, want 3", got)
	}
}

func TestRetriesUntilSuccess(t *testing.T) {
	reg := jobs.NewRegistry(fast)
	var calls atomic.Int32
	done := make(chan struct{})
	jobs.Register(reg, func(context.Context, ping) error {
		if calls.Add(1) < 3 {
			return errors.New("transient")
		}
		close(done)
		return nil
	})
	r := inprocess.New(reg, inprocess.Options{})
	r.Start()
	defer func() { _ = r.Stop(context.Background()) }()

	err := r.Enqueue(context.Background(), ping{})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("job did not succeed; calls = %d", calls.Load())
	}
}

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
	r := inprocess.New(reg, inprocess.Options{})
	r.Start(jobs.Periodic{Job: ping{}, Every: time.Hour, RunOnStart: true})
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
	r := inprocess.New(reg, inprocess.Options{Workers: 1})
	r.Start()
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

func TestEnqueueAfterWaits(t *testing.T) {
	reg := jobs.NewRegistry()
	ran := make(chan time.Time, 1)
	jobs.Register(reg, func(context.Context, ping) error {
		ran <- time.Now()
		return nil
	})
	r := inprocess.New(reg, inprocess.Options{})
	r.Start()
	defer func() { _ = r.Stop(context.Background()) }()

	start := time.Now()
	err := r.EnqueueAfter(context.Background(), ping{}, 50*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case at := <-ran:
		if at.Sub(start) < 50*time.Millisecond {
			t.Fatalf("job ran after %s, before its delay", at.Sub(start))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("delayed job did not run")
	}
}

// A job that waits for its next try leaves its worker to the others: with one
// worker, a job behind a failing one still runs.
func TestARetryHoldsNoWorker(t *testing.T) {
	reg := jobs.NewRegistry(jobs.WithPolicy(jobs.Policy{MaxAttempts: 3, Backoff: func(int) time.Duration { return time.Hour }}))
	jobs.RegisterFunc(reg, "fails", func(context.Context, struct{}) error { return errors.New("not yet") })
	ran := make(chan struct{})
	jobs.Register(reg, func(context.Context, ping) error { close(ran); return nil })
	r := inprocess.New(reg, inprocess.Options{Workers: 1})
	r.Start()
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
