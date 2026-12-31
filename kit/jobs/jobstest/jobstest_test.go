package jobstest_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/TrieOH/ts/kit/backend"
	backendjobs "github.com/TrieOH/ts/kit/backend/jobs"
	"github.com/TrieOH/ts/kit/commit"
	"github.com/TrieOH/ts/kit/config"
	"github.com/TrieOH/ts/kit/httpcache"
	"github.com/TrieOH/ts/kit/jobs"
	"github.com/TrieOH/ts/kit/jobs/jobstest"
)

func TestQueue(t *testing.T) {
	jobstest.Check(t, func(t *testing.T) jobstest.Provider {
		t.Helper()
		queue := jobstest.New()
		return jobstest.Provider{
			Open: func() jobs.Queue { return queue },
			Wait: func(d time.Duration) { queue.Advance(t, d) },
		}
	})
}

// open puts the production job manager on a test queue.
func open(t *testing.T, list ...jobs.Entry) (*jobstest.Queue, backend.Jobs) {
	t.Helper()
	queue, d := jobstest.New(), &backend.Deps{}
	_, err := backendjobs.Module(config.Jobs{}, backendjobs.OnQueue(queue)).Open(t.Context(), d)
	if err != nil {
		t.Fatal(err)
	}
	err = d.Jobs.Start(jobs.List(list))
	if err != nil {
		t.Fatal(err)
	}
	return queue, d.Jobs
}

func send(ctx context.Context, t *testing.T, q jobs.DelayedEnqueuer, arg string, opts ...jobs.SendOption) {
	t.Helper()
	err := jobs.Send(ctx, q, "say", arg, opts...)
	if err != nil {
		t.Fatal(err)
	}
}

func nothing(context.Context, string) error { return nil }

func TestARolledBackTransactionQueuesNothing(t *testing.T) {
	queue, q := open(t, jobs.On("say", nothing))
	rolledBack, _ := commit.Hold(t.Context())
	send(rolledBack, t, q, "rolled back")
	committed, release := commit.Hold(t.Context())
	send(committed, t, q, "committed")
	if n := len(queue.Take()); n != 0 {
		t.Fatalf("%d jobs were queued before the commit", n)
	}
	release()
	if got := jobstest.Args[string](t, queue.Take(), "say"); !slices.Equal(got, []string{"committed"}) {
		t.Fatalf("queued %q, want only the committed one", got)
	}
}

func TestWorkRunsADelayedJobOnlyWhenNamed(t *testing.T) {
	ran := 0
	queue, q := open(t, jobs.On("say", func(context.Context, string) error { ran++; return nil }))
	send(t.Context(), t, q, "", jobs.After(48*time.Hour))
	queue.Work(t)
	if ran != 0 {
		t.Fatal("it ran before its time")
	}
	queue.Work(t, "say")
	if ran != 1 {
		t.Fatalf("it ran %d times when named, want 1", ran)
	}
}

func TestTakeSaysHowLongAJobStillWaits(t *testing.T) {
	queue, q := open(t, jobs.On("say", nothing))
	send(t.Context(), t, q, "", jobs.After(48*time.Hour))
	queue.Advance(t, 40*time.Hour)
	if got := queue.Take(); len(got) != 1 || got[0].Kind != "say" || got[0].After != 8*time.Hour {
		t.Fatalf("queued %+v, want say in 8h", got)
	}
}

func TestRunAndGiveUpSayHowItWent(t *testing.T) {
	var gaveUp string
	queue, _ := open(t,
		jobs.On("works", nothing),
		jobs.On("fails", func(context.Context, string) error { return errors.New("no answer") },
			jobs.GiveUp(func(_ context.Context, arg string) error { gaveUp = arg; return nil })),
	)
	if got := queue.Run(t, "works", ""); got != jobs.Done {
		t.Errorf("a job that works: %s", got)
	}
	if got := queue.Run(t, "fails", ""); got != jobs.Retry {
		t.Errorf("a job that fails: %s", got)
	}
	if got := queue.GiveUp(t, "fails", "the last one"); got != jobs.Drop || gaveUp != "the last one" {
		t.Errorf("a job given up: %s, with %q", got, gaveUp)
	}
}

func TestASignalIsQueuedButNeverRuns(t *testing.T) {
	queue, q := open(t)
	signal := func() {
		t.Helper()
		err := q.Enqueue(t.Context(), httpcache.Purged("todos"))
		if err != nil {
			t.Fatal(err)
		}
	}
	signal()
	if got := queue.Take(); len(got) != 1 || !got[0].Signal {
		t.Fatalf("queued %+v, want one signal", got)
	}
	signal()
	queue.Work(t)
	if n := len(queue.Take()); n != 0 {
		t.Fatalf("%d left on the queue", n)
	}
}
