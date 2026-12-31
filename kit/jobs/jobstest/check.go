package jobstest

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/TrieOH/ts/kit/jobs"
	"github.com/TrieOH/ts/kit/telemetry"
)

// Provider is a queue to check, empty.
type Provider struct {
	// Open connects a process to the queue. Doing it again is that process
	// started again.
	Open func() jobs.Queue
	// Wait lets time pass: time.Sleep, if nil.
	Wait func(d time.Duration)
	// InMemory says that the queue loses its jobs with the process.
	InMemory bool
}

// attempts is how often the checks try a job that fails.
const attempts = 3

// Check checks that a queue does what jobs.Queue promises. provider makes one
// for each check.
func Check(t *testing.T, provider func(t *testing.T) Provider) {
	t.Helper()
	telemetry.Log() // its first use isn't safe in parallel
	for name, check := range map[string]func(*testing.T, Provider){
		"a job runs once with its argument":         runsOnce,
		"a job queued before Start runs":            queuedBeforeStart,
		"a job can queue another":                   queuesAnother,
		"a delay is respected":                      delayed,
		"a job that fails is tried again":           triedAgain,
		"a job out of attempts is given up":         givenUp,
		"a job that can't work isn't tried again":   permanent,
		"a job outlives the process that queued it": outlives,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			check(t, provider(t))
		})
	}
}

func runsOnce(t *testing.T, p Provider) {
	t.Helper()
	var ran log
	q := p.start(t, p.Open(), jobs.On("say", ran.add))
	send(t, q, "say", "hello")
	p.until(t, &ran, "hello")
	p.wait(2 * time.Second)
	p.until(t, &ran, "hello")
}

func queuedBeforeStart(t *testing.T, p Provider) {
	t.Helper()
	var ran log
	q := p.Open()
	send(t, q, "say", "early")
	p.start(t, q, jobs.On("say", ran.add))
	p.until(t, &ran, "early")
}

func queuesAnother(t *testing.T, p Provider) {
	t.Helper()
	var ran log
	q := p.Open()
	p.start(t, q,
		jobs.On("first", func(ctx context.Context, arg string) error { return jobs.Send(ctx, q, "second", arg+", again") }),
		jobs.On("second", ran.add),
	)
	send(t, q, "first", "hello")
	p.until(t, &ran, "hello, again")
}

func delayed(t *testing.T, p Provider) {
	t.Helper()
	var ran log
	q := p.start(t, p.Open(), jobs.On("say", ran.add))
	send(t, q, "say", "later", jobs.After(3*time.Second))
	send(t, q, "say", "now")
	p.until(t, &ran, "now")
	p.wait(time.Second)
	p.until(t, &ran, "now") // still
	p.until(t, &ran, "now", "later")
}

func triedAgain(t *testing.T, p Provider) {
	t.Helper()
	var ran log
	q := p.start(t, p.Open(), jobs.On("say", func(ctx context.Context, arg string) error {
		_ = ran.add(ctx, arg)
		if len(ran.all()) < attempts {
			return errors.New("not yet")
		}
		return nil
	}, jobs.GiveUp(func(ctx context.Context, _ string) error { return ran.add(ctx, "gave up") })))
	send(t, q, "say", "hello")
	p.until(t, &ran, "hello", "hello", "hello")
	p.wait(2 * time.Second)
	p.until(t, &ran, "hello", "hello", "hello")
}

func givenUp(t *testing.T, p Provider) {
	t.Helper()
	var ran log
	q := p.start(t, p.Open(), jobs.On("say", func(ctx context.Context, arg string) error {
		_ = ran.add(ctx, arg)
		return errors.New("never")
	}, jobs.GiveUp(func(ctx context.Context, arg string) error { return ran.add(ctx, "gave up "+arg) })))
	send(t, q, "say", "hello")
	p.until(t, &ran, "hello", "hello", "hello", "gave up hello")
	p.wait(2 * time.Second)
	p.until(t, &ran, "hello", "hello", "hello", "gave up hello")
}

func permanent(t *testing.T, p Provider) {
	t.Helper()
	var ran log
	q := p.start(t, p.Open(), jobs.On("say", func(ctx context.Context, arg string) error {
		_ = ran.add(ctx, arg)
		return jobs.Permanent(errors.New("no such address"))
	}))
	send(t, q, "say", "hello")
	p.until(t, &ran, "hello")
	p.wait(2 * time.Second)
	p.until(t, &ran, "hello")
}

func outlives(t *testing.T, p Provider) {
	t.Helper()
	if p.InMemory {
		t.Skip("this queue loses its jobs with the process")
	}
	var before, after log
	q := p.start(t, p.Open(), jobs.On("say", before.add))
	send(t, q, "say", "hello", jobs.After(time.Second))
	err := q.Stop(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	p.start(t, p.Open(), jobs.On("say", after.add))
	p.until(t, &after, "hello")
	p.until(t, &before)
}

func (p Provider) start(t *testing.T, q jobs.Queue, list ...jobs.Entry) jobs.Queue { //nolint:ireturn // the one given
	t.Helper()
	registry, err := jobs.Collect([]jobs.Lister{jobs.List(list)}, jobs.WithPolicy(jobs.Policy{
		MaxAttempts: attempts, Backoff: func(int) time.Duration { return 10 * time.Millisecond },
	}))
	if err != nil {
		t.Fatal(err)
	}
	q.Start(registry)
	t.Cleanup(func() { _ = q.Stop(context.Background()) })
	return q
}

func (p Provider) wait(d time.Duration) {
	if p.Wait == nil {
		time.Sleep(d)
		return
	}
	p.Wait(d)
}

// until waits for exactly those runs, and fails at once with others.
func (p Provider) until(t *testing.T, ran *log, want ...string) {
	t.Helper()
	const tick, limit = 10 * time.Millisecond, 20 * time.Second
	for waited := time.Duration(0); ; waited += tick {
		got := ran.all()
		if slices.Equal(got, want) {
			return
		}
		if waited >= limit || len(got) >= len(want) {
			t.Fatalf("ran %q, want %q", got, want)
		}
		p.wait(tick)
	}
}

func send(t *testing.T, q jobs.Queue, name, arg string, opts ...jobs.SendOption) {
	t.Helper()
	err := jobs.Send(t.Context(), q, name, arg, opts...)
	if err != nil {
		t.Fatal(err)
	}
}

// log is what ran, in order. Its add is a job.
type log struct {
	mu  sync.Mutex
	ran []string
}

func (l *log) add(_ context.Context, arg string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ran = append(l.ran, arg)
	return nil
}

func (l *log) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.ran)
}
