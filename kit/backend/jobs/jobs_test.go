package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TrieOH/ts/kit/commit"
	"github.com/TrieOH/ts/kit/httpcache"
	libjobs "github.com/TrieOH/ts/kit/jobs"
)

type ping struct{}

func (ping) Kind() string { return "ping" }

func TestInProcessRunsAfterServe(t *testing.T) {
	c, err := newCarrier("", "")
	if err != nil {
		t.Fatal(err)
	}
	ran := make(chan struct{}, 1)
	reg := libjobs.NewRegistry()
	libjobs.Register(reg, func(context.Context, ping) error {
		ran <- struct{}{}
		return nil
	})
	c.Serve(reg)
	defer func() { _ = c.close(context.Background()) }()

	if !c.Served() || c.Handler() != nil {
		t.Fatalf("served = %v, handler = %v; want served with no handler in-process", c.Served(), c.Handler())
	}
	err = c.Enqueue(context.Background(), ping{})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ran:
	case <-time.After(2 * time.Second):
		t.Fatal("job did not run")
	}
}

func TestHTTPEnqueuesBeforeServeAndHandlesAfter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	c, err := newCarrier(srv.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	err = c.Enqueue(context.Background(), ping{})
	if err != nil {
		t.Fatalf("enqueue before Serve over HTTP: %v", err)
	}
	if c.Handler() != nil {
		t.Fatal("handler set before Serve")
	}
	c.Serve(libjobs.NewRegistry())
	if c.Handler() == nil {
		t.Fatal("no handler after Serve")
	}
}

func TestServeTwicePanics(t *testing.T) {
	c, err := newCarrier("http://example.invalid", "")
	if err != nil {
		t.Fatal(err)
	}
	c.Serve(libjobs.NewRegistry())
	defer func() {
		if recover() == nil {
			t.Fatal("expected a panic on the second Serve")
		}
	}()
	c.Serve(libjobs.NewRegistry())
}

// started is a manager in this process with the jobs given.
func started(t *testing.T, before func(*carrier), list ...libjobs.Entry) *carrier {
	t.Helper()
	c, err := newCarrier("", "")
	if err != nil {
		t.Fatal(err)
	}
	if before != nil {
		before(c)
	}
	err = c.Start(libjobs.List(list))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.close(context.Background()) })
	return c
}

func next[T any](t *testing.T, ch <-chan T, what string) T { //nolint:ireturn // T is the caller's
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(2 * time.Second):
		t.Fatalf("%s did not run", what)
		panic("unreachable")
	}
}

// What a feature queues while Build is still putting the others together
// waits for them.
func TestStartRunsWhatWasQueuedBefore(t *testing.T) {
	got := make(chan int, 1)
	started(t, func(c *carrier) {
		err := libjobs.Send(t.Context(), c, "add", 7)
		if err != nil {
			t.Fatal(err)
		}
	}, libjobs.On("add", func(_ context.Context, n int) error { got <- n; return nil }))
	if n := next(t, got, "the early job"); n != 7 {
		t.Fatalf("it got %d, want 7", n)
	}
}

func TestStartRunsTheSchedule(t *testing.T) {
	ran := make(chan string, 2)
	started(t, nil,
		libjobs.Daily("sweep", func(context.Context) error { ran <- "sweep"; return nil }),
		libjobs.Every(time.Hour, "check", func(context.Context) error { ran <- "check"; return nil }),
		libjobs.On("never", func(context.Context, int) error { ran <- "never"; return nil }),
	)
	got := []string{next(t, ran, "a scheduled job"), next(t, ran, "a scheduled job")}
	slices.Sort(got)
	if !slices.Equal(got, []string{"check", "sweep"}) {
		t.Fatalf("%v ran, want both scheduled jobs", got)
	}
}

func TestQueueRefusesAnUnknownJob(t *testing.T) {
	c := started(t, nil)
	err := c.Enqueue(t.Context(), ping{})
	if !errors.Is(err, libjobs.ErrUnknownKind) {
		t.Fatalf("err = %v, want ErrUnknownKind", err)
	}
	err = c.Enqueue(t.Context(), httpcache.Purged("todos"))
	if err != nil {
		t.Fatalf("a signal has nobody to go to here, and that's fine: %v", err)
	}
}

func TestStartRefusesTwoJobsWithOneName(t *testing.T) {
	c, err := newCarrier("", "")
	if err != nil {
		t.Fatal(err)
	}
	job := libjobs.Daily("sweep", func(context.Context) error { return nil })
	err = c.Start(libjobs.List{job}, libjobs.List{job})
	if !errors.Is(err, libjobs.ErrTwice) || c.Served() {
		t.Fatalf("err = %v, served = %v, want ErrTwice before anything runs", err, c.Served())
	}
}

// A job queued in a transaction goes once that commits, never when it rolls
// back, and at once when it asks to.
func TestQueueWaitsForTheCommit(t *testing.T) {
	ran := make(chan string, 4)
	c := started(t, nil, libjobs.On("say", func(_ context.Context, s string) error { ran <- s; return nil }))
	say := func(ctx context.Context, s string, opts ...libjobs.SendOption) {
		t.Helper()
		err := libjobs.Send(ctx, c, "say", s, opts...)
		if err != nil {
			t.Fatal(err)
		}
	}
	rolledBack, _ := commit.Hold(t.Context())
	say(rolledBack, "rolled back")
	inside, release := commit.Hold(t.Context())
	say(inside, "committed")
	say(inside, "at once", libjobs.BeforeCommit())
	if got := next(t, ran, "the job that doesn't wait"); got != "at once" {
		t.Fatalf("%q ran before the commit", got)
	}
	release()
	if got := next(t, ran, "the job of the commit"); got != "committed" {
		t.Fatalf("%q ran, want the committed one", got)
	}
	select {
	case got := <-ran:
		t.Fatalf("%q ran too", got)
	case <-time.After(50 * time.Millisecond):
	}
}

// Over HTTP the clock is outside: it names an interval, and every job of it is
// queued on its own.
func TestHTTPScheduleQueuesEachJob(t *testing.T) {
	queued := make(chan libjobs.Envelope, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env libjobs.Envelope
		_ = json.NewDecoder(r.Body).Decode(&env)
		queued <- env
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	c, err := newCarrier(srv.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	none := func(context.Context) error { return nil }
	err = c.Start(libjobs.List{libjobs.Daily("a", none), libjobs.Daily("b", none), libjobs.Every(6*time.Hour, "c", none)})
	if err != nil {
		t.Fatal(err)
	}
	deliver := func(job libjobs.Job) string {
		t.Helper()
		env, err := libjobs.Encode(t.Context(), job)
		if err != nil {
			t.Fatal(err)
		}
		body, err := json.Marshal(env)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		c.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/_jobs", bytes.NewReader(body)))
		return rec.Body.String()
	}
	deliver(libjobs.ScheduledMessage{Every: "24h"})
	got := []string{next(t, queued, "a").Kind, next(t, queued, "b").Kind}
	slices.Sort(got)
	if !slices.Equal(got, []string{"a", "b"}) || len(queued) != 0 {
		t.Fatalf("queued %v and %d more, want the two daily jobs", got, len(queued))
	}
	if out := deliver(libjobs.ScheduledMessage{Every: "1h"}); !strings.Contains(out, "drop") {
		t.Fatalf("an interval nobody has: %s, want a drop", out)
	}

	// A wait longer than the queue holds a message goes in hops.
	err = libjobs.Send(t.Context(), c, "a", nil, libjobs.After(20*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if hop := next(t, queued, "the hop"); hop.Kind != "jobs.later" || !strings.Contains(string(hop.Args), `"kind":"a"`) {
		t.Fatalf("queued %s %s, want a hop that carries the job", hop.Kind, hop.Args)
	}
}
