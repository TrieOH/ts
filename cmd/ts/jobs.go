package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/TrieOH/ts/internal/jobgen"
	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/prompt"
	"github.com/TrieOH/ts/internal/scaffold"
)

// jobsCmd is ts jobs: the list, or one thing done by the backend you're in.
func jobsCmd(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "run", "failed", "retry":
			return askJobs(args)
		}
	}
	roots, err := backends(args)
	if err != nil {
		return err
	}
	cwd, _ := os.Getwd()
	for _, root := range roots {
		found, err := jobgen.Read(root)
		if err != nil {
			return err
		}
		if len(found) == 0 {
			continue
		}
		fmt.Println(prompt.Bold(layout.Name(root)))
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		for _, j := range found {
			_, _ = fmt.Fprintf(w, "  %s\t%s\t%s\t%s:%d\n", j.Name, j.When(), j.Func, filepath.ToSlash(rel(cwd, j.Pos.Filename)), j.Pos.Line)
		}
		err = w.Flush()
		if err != nil {
			return err
		}
	}
	return nil
}

var errOneBackend = errors.New("run it inside the backend's folder")

// askJobs starts the backend to do one thing with its jobs and stop
// (JOBS_COMMAND), with its .env.
func askJobs(args []string) error {
	root, err := layout.FindRoot(".")
	if err != nil {
		return errors.Join(errOneBackend, err)
	}
	switch {
	case args[0] == "run" && (len(args) < 2 || len(args) > 3):
		return errors.New("ts jobs run <name> [what it's queued with, as JSON]")
	case args[0] == "retry" && len(args) != 2:
		return errors.New("ts jobs retry <id>, from ts jobs failed")
	case args[0] == "failed" && len(args) != 1:
		return errors.New("ts jobs failed takes nothing")
	}
	if args[0] == "run" {
		found, err := jobgen.Read(root)
		if err != nil {
			return err
		}
		known := false
		for _, j := range found {
			known = known || j.Name == args[1]
		}
		if !known {
			return fmt.Errorf("no job is called %s (ts jobs lists them)", args[1])
		}
	}
	env, err := dotenv(filepath.Join(root, ".env"))
	if err != nil {
		return err
	}
	ctx, stop := interruptible()
	defer stop()
	return runWith(ctx, root, append(env, "JOBS_COMMAND="+strings.Join(args, " ")))
}

// dotenv reads a .env as KEY=value lines. What the terminal has wins, and a
// missing file is no error: the variables may all come from there.
func dotenv(path string) ([]string, error) {
	f, err := os.Open(path) //nolint:gosec // the backend's own .env
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var out []string
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		line := strings.TrimPrefix(strings.TrimSpace(lines.Text()), "export ")
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.HasPrefix(line, "#") {
			continue
		}
		key = strings.TrimSpace(key)
		if _, set := os.LookupEnv(key); set {
			continue
		}
		out = append(out, key+"="+envValue(value))
	}
	return out, lines.Err()
}

// envValue takes the quotes off a value, or the comment after one without.
func envValue(v string) string {
	v = strings.TrimSpace(v)
	if len(v) > 1 && (v[0] == '"' || v[0] == '\'') {
		end := strings.IndexByte(v[1:], v[0])
		if end >= 0 {
			return v[1 : end+1]
		}
	}
	if strings.HasPrefix(v, "#") {
		return ""
	}
	v, _, _ = strings.Cut(v, " #")
	return strings.TrimSpace(v)
}

// addJob is ts add job <feature> <name>.
func addJob(ctx context.Context, c *cli) error {
	root, err := layout.FindRoot(".")
	if err != nil {
		return errors.Join(errOneBackend, err)
	}
	if len(c.pos) != 4 {
		return errors.New("ts add job <feature> <name>, with --with <arg>:<type>, --daily or --every 6h (ts help add job)")
	}
	on, err := scaffold.DetectParts(root)
	if err != nil {
		return err
	}
	if !on.Jobs {
		return errors.New("the jobs part is off: ts add jobs")
	}
	j := scaffold.Job{Feature: c.pos[2], Name: c.pos[3], With: c.flags["with"], Every: c.flags["every"], GiveUp: c.flags["give-up"]}
	if c.bools["daily"] {
		j.Every = "24h"
	}
	name, err := scaffold.AddJob(root, j)
	if err != nil {
		return err
	}
	err = generate(ctx, root)
	if err != nil {
		return err
	}
	file := filepath.Join(layout.FeaturesDir, j.Feature, "jobs.go")
	fmt.Printf("%s %s, in %s\n", prompt.Green("✔"), name, file)
	fmt.Printf("  write %s there; it fails until you do\n", jobgen.Method(j.Name[strings.LastIndex(j.Name, ".")+1:]))
	if j.Every == "" {
		fmt.Printf("  queue it with o.Queue.%s(ctx, ...): Queue is a *jobs.Queue of gen/jobs in the feature's Deps\n", jobgen.Method(name))
	}
	return nil
}

// addFailedJobs is ts add failed-jobs: the table the job manager keeps failed
// jobs in.
func addFailedJobs() error {
	root, err := layout.FindRoot(".")
	if err != nil {
		return errors.Join(errOneBackend, err)
	}
	path, err := scaffold.FailedJobs(root)
	if err != nil {
		return err
	}
	fmt.Println(prompt.Green("✔") + " " + rel(".", path))
	fmt.Println("  turn it on in internal/app/app.go, with how long they are kept: jobs.Module(cfg.Jobs, append(queue, jobs.KeepFailed(30*24*time.Hour))...)")
	fmt.Println("  then just migrate " + layout.Name(root))
	return nil
}
