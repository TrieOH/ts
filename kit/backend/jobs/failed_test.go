package jobs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TrieOH/ts/kit/backend"
	"github.com/TrieOH/ts/kit/database"
	"github.com/TrieOH/ts/kit/internal/pgtest"
	libjobs "github.com/TrieOH/ts/kit/jobs"
	"github.com/TrieOH/ts/kit/jobs/jobstest"
)

// A job that fails for good is kept, listed without what it was queued with,
// and run again once: it leaves when that works, and comes back when it
// doesn't.
func TestFailedJobsAreKept(t *testing.T) {
	dir := t.TempDir()
	err := os.WriteFile(filepath.Join(dir, "001_failed_jobs.sql"), []byte(FailedMigration), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	pool := pgtest.Start(t)
	err = database.RunMigrations(pool, dir)
	if err != nil {
		t.Fatal(err)
	}
	works := false
	c := &carrier{queue: jobstest.New(), keep: libjobs.Day, failed: &failedTable{deps: &backend.Deps{DB: pool}}, command: "failed"}
	err = c.Start(libjobs.List{libjobs.On("mail.send", func(_ context.Context, link string) error {
		if !works {
			return libjobs.Permanent(errors.New("no such address"))
		}
		if link != "https://reset.test/secret" {
			t.Errorf("it ran again with %q", link)
		}
		return nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.close(context.Background()) })

	run := func(command string) (string, error) {
		t.Helper()
		var out strings.Builder
		c.command = command
		done, err := c.Command(t.Context(), &out)
		if !done {
			t.Fatalf("%q did nothing", command)
		}
		return out.String(), err
	}
	env, err := libjobs.Encode(t.Context(), libjobs.New("mail.send", "https://reset.test/secret"))
	if err != nil {
		t.Fatal(err)
	}
	c.registry.Handle(t.Context(), libjobs.Delivery{Envelope: env, Attempt: 1})

	list, err := run("failed")
	if err != nil || !strings.Contains(list, "mail.send") || !strings.Contains(list, "no such address") || strings.Contains(list, "secret") {
		t.Fatalf("failed = %q, %v; want the job and its error, and never its link", list, err)
	}
	id, _, _ := strings.Cut(list, " ")
	_, err = run("retry " + id)
	if err == nil || !strings.Contains(err.Error(), "failed again") {
		t.Fatalf("retry = %v, want that it failed again", err)
	}
	works = true
	out, err := run("retry " + id)
	if err != nil || out != "mail.send ran\n" {
		t.Fatalf("retry = %q, %v", out, err)
	}
	list, err = run("failed")
	if err != nil || list != "no failed jobs\n" {
		t.Fatalf("failed = %q, %v; want none left", list, err)
	}

	works = false
	c.registry.Handle(t.Context(), libjobs.Delivery{Envelope: env, Attempt: 1})
	err = c.failed.Forget(t.Context(), time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	list, _ = run("failed")
	if list != "no failed jobs\n" {
		t.Fatalf("past their time these stay: %q", list)
	}
}

func TestCommandRunsOneJob(t *testing.T) {
	c := &carrier{queue: jobstest.New(), command: `run greet "Ana"`}
	var greeted []string
	err := c.Start(libjobs.List{
		libjobs.On("greet", func(_ context.Context, name string) error { greeted = append(greeted, name); return nil }),
		libjobs.Daily("sweep", func(context.Context) error { greeted = append(greeted, "the schedule"); return nil }),
	})
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	done, err := c.Command(t.Context(), &out)
	_ = c.close(t.Context())
	if err != nil || !done || len(greeted) != 1 || greeted[0] != "Ana" || !strings.HasPrefix(out.String(), "greet ran in ") {
		t.Fatalf("ran %v, said %q (%v), want only greet, with Ana", greeted, out.String(), err)
	}
	for command, want := range map[string]string{
		"run nope":      "unknown job kind",
		"run greet Ana": "isn't JSON",
		"failed":        "doesn't keep failed jobs",
		"retry 1":       "doesn't keep failed jobs",
		"dance":         "JOBS_COMMAND is",
	} {
		c.command = command
		done, err := c.Command(t.Context(), &out)
		if !done || err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", command, err, want)
		}
	}
}

func TestKeepFailedNeedsADatabase(t *testing.T) {
	c := &carrier{failed: &failedTable{deps: &backend.Deps{}}}
	err := c.Start()
	if !errors.Is(err, ErrNoDatabase) {
		t.Fatalf("err = %v, want ErrNoDatabase", err)
	}
}
