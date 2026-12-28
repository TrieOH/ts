package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"
	"uuid"

	libjobs "github.com/TrieOH/ts/kit/jobs"
)

var (
	errCommand = errors.New(`JOBS_COMMAND is "run <name> [arg as JSON]", "failed" or "retry <id>"`)
	errNotKept = errors.New("this backend doesn't keep failed jobs (jobs.KeepFailed)")
)

// failedListed is how many failed jobs the list shows.
const failedListed = 50

// Command does what JOBS_COMMAND says, right here and once: a job that fails
// says so instead of being retried.
func (c *carrier) Command(ctx context.Context, out io.Writer) (bool, error) {
	if c.command == "" {
		return false, nil
	}
	verb, rest, _ := strings.Cut(strings.TrimSpace(c.command), " ")
	rest = strings.TrimSpace(rest)
	switch {
	case verb == "run" && rest != "":
		name, arg, _ := strings.Cut(rest, " ")
		return true, c.runNow(ctx, out, name, strings.TrimSpace(arg))
	case verb == "failed" && rest == "":
		return true, c.listFailed(ctx, out)
	case verb == "retry" && rest != "":
		return true, c.retry(ctx, out, rest)
	}
	return true, errCommand
}

func (c *carrier) runNow(ctx context.Context, out io.Writer, name, arg string) error {
	env := libjobs.Envelope{Kind: name}
	if arg != "" {
		if !json.Valid([]byte(arg)) {
			return fmt.Errorf("the argument of %s isn't JSON: put text in quotes, like '\"%s\"'", name, arg)
		}
		env.Args = json.RawMessage(arg)
	}
	started := time.Now()
	err := c.registry.Dispatch(ctx, env)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	_, err = fmt.Fprintf(out, "%s ran in %s\n", name, time.Since(started).Round(time.Millisecond))
	return err
}

// listFailed never shows what a job was queued with: it can be private.
func (c *carrier) listFailed(ctx context.Context, out io.Writer) error {
	if c.failed == nil {
		return errNotKept
	}
	list, err := c.failed.List(ctx, failedListed)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		_, err = fmt.Fprintln(out, "no failed jobs")
		return err
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for _, f := range list {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\ttried %d times\t%s\n", f.ID, f.At.Format(time.DateTime), f.Name, f.Attempts, f.Error)
	}
	return w.Flush()
}

// retry runs a failed job again. One that fails again goes back.
func (c *carrier) retry(ctx context.Context, out io.Writer, raw string) error {
	if c.failed == nil {
		return errNotKept
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return fmt.Errorf("%q isn't the id of a failed job: ts jobs failed lists them", raw)
	}
	f, err := c.failed.Take(ctx, id)
	if err != nil {
		return err
	}
	err = c.registry.Dispatch(ctx, libjobs.Envelope{Kind: f.Name, Args: f.Args})
	if err != nil {
		f.Error, f.Attempts, f.At = err.Error(), f.Attempts+1, time.Now()
		return errors.Join(fmt.Errorf("%s failed again: %w", f.Name, err), c.failed.Save(context.WithoutCancel(ctx), *f))
	}
	_, err = fmt.Fprintln(out, f.Name+" ran")
	return err
}
