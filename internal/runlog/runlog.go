// Package runlog keeps ts's own log of each run, outside the project, in
// the user's state folder ($XDG_STATE_HOME/ts, ~/.local/state/ts by
// default): the command line, every answer, the plan and whether it was
// confirmed, every step's full output (even what a spinner hid) and the
// final error. ts log reads it back.
package runlog

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// Keep is how many runs a project's log folder holds; older ones are
// pruned when a run starts.
const Keep = 50

// StateDir is ts's folder in the user's state folder.
func StateDir() (string, error) {
	if d := os.Getenv("XDG_STATE_HOME"); d != "" && filepath.IsAbs(d) {
		return filepath.Join(d, "ts"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "ts"), nil
}

// ProjectDir is the state folder of the project at root: its runs and
// whatever else ts keeps about it (like the migrations it has seen).
func ProjectDir(root string) (string, error) {
	state, err := StateDir()
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(abs))
	slug := regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(filepath.Base(abs)), "-")
	return filepath.Join(state, "projects", strings.Trim(slug, "-")+"-"+hex.EncodeToString(sum[:])[:4]), nil
}

// Log is one run's log file.
type Log struct {
	f    *os.File
	Path string
	dir  string
}

// current is this run's log, or nil when there is none.
var current *Log

// Start opens a new log for a run of the project at root (the app, or
// wherever ts runs outside one), writes its header and prunes old runs.
// Logging is best effort: a failure leaves the run without a log.
func Start(root, version, cmd string, argv []string) *Log {
	dir, err := ProjectDir(root)
	if err != nil {
		return nil
	}
	runs := filepath.Join(dir, "runs")
	if os.MkdirAll(runs, 0o700) != nil {
		return nil
	}
	now := time.Now()
	name := now.Format("2006-01-02T15-04-05.000") + "-" + fileSafe(cmd) + ".log"
	f, err := os.OpenFile(filepath.Join(runs, name), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600) //nolint:gosec // ts's own state folder
	if err != nil {
		return nil
	}
	l := &Log{f: f, Path: f.Name(), dir: dir}
	cwd, _ := os.Getwd()
	l.printf("ts %s\ntime: %s\ncwd: %s\nproject: %s\nargv: %s\n", version, now.Format(time.RFC3339), cwd, root, strings.Join(redactArgs(argv), " "))
	latest := filepath.Join(dir, "latest.log")
	_ = os.Remove(latest)
	_ = os.Symlink(filepath.Join("runs", name), latest)
	prune(runs)
	current = l
	return l
}

func (l *Log) printf(format string, args ...any) {
	if l == nil {
		return
	}
	_, _ = fmt.Fprintf(l.f, format, args...)
}

// Section starts a titled part of the current log.
func Section(title string) { current.printf("\n== %s\n", title) }

// Printf adds a line to the current log.
func Printf(format string, args ...any) { current.printf(format+"\n", args...) }

// Answers records the run's answers, step ID → value, sorted, with the
// values of secret-looking ones redacted.
func Answers(v map[string]any) {
	if current == nil || len(v) == 0 {
		return
	}
	ids := make([]string, 0, len(v))
	for id := range v {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	Section("answers")
	for _, id := range ids {
		val := fmt.Sprint(v[id])
		if secret.MatchString(id) {
			val = "[redacted]"
		}
		current.printf("%s = %s\n", id, val)
	}
}

// Step records one step: its label, what it printed (all of it) and how
// it ended.
func Step(label string, output []byte, took time.Duration, err error) {
	if current == nil {
		return
	}
	status := "ok"
	if err != nil {
		status = "failed: " + err.Error()
	}
	current.printf("\n-- %s (%s, %.1fs)\n", label, status, took.Seconds())
	if out := strings.TrimRight(string(output), "\n"); out != "" {
		current.printf("%s\n", redactLines(out))
	}
}

// Command records a tool the run ran, with its exit code.
func Command(dir, name string, args []string, err error) {
	if current == nil {
		return
	}
	code := 0
	if err != nil {
		code = -1
		var exit interface{ ExitCode() int }
		if errors.As(err, &exit) {
			code = exit.ExitCode()
		}
	}
	current.printf("$ (cd %s && %s %s)  exit %d\n", dir, name, strings.Join(args, " "), code)
}

// Relocate moves the current run's log into the state folder of root (used
// when ts new app creates a project outside any existing one).
func Relocate(root string) {
	l := current
	if l == nil {
		return
	}
	dir, err := ProjectDir(root)
	if err != nil || dir == l.dir {
		return
	}
	runs := filepath.Join(dir, "runs")
	if os.MkdirAll(runs, 0o700) != nil {
		return
	}
	oldPath, oldDir := l.Path, l.dir
	name := filepath.Base(oldPath)
	newPath := filepath.Join(runs, name)
	_ = l.f.Close()
	if os.Rename(oldPath, newPath) != nil {
		f, err := os.OpenFile(oldPath, os.O_WRONLY|os.O_APPEND, 0o600) //nolint:gosec // ts's own state folder
		if err == nil {
			l.f = f
		}
		return
	}
	f, err := os.OpenFile(newPath, os.O_WRONLY|os.O_APPEND, 0o600) //nolint:gosec // ts's own state folder
	if err != nil {
		current = nil
		return
	}
	l.f, l.Path, l.dir = f, newPath, dir
	latest := filepath.Join(dir, "latest.log")
	_ = os.Remove(latest)
	_ = os.Symlink(filepath.Join("runs", name), latest)
	prune(runs)
	// Clean up the previous project folder if this run was its only entry.
	oldLatest := filepath.Join(oldDir, "latest.log")
	target, err := os.Readlink(oldLatest)
	if err == nil && target == filepath.Join("runs", name) {
		_ = os.Remove(oldLatest)
	}
	_ = os.Remove(filepath.Join(oldDir, "runs"))
	_ = os.Remove(oldDir)
}

// Finish records how the run ended and closes the log. It returns the log's
// path.
func Finish(err error) string {
	l := current
	if l == nil {
		return ""
	}
	current = nil
	if err == nil {
		l.printf("\n== done\n")
	} else {
		l.printf("\n== error\n%s\n", err.Error())
	}
	_ = l.f.Close()
	return l.Path
}

// Runs are the project's log files, newest first.
func Runs(root string) ([]string, error) {
	dir, err := ProjectDir(root)
	if err != nil {
		return nil, err
	}
	files, err := filepath.Glob(filepath.Join(dir, "runs", "*.log"))
	if err != nil {
		return nil, err
	}
	slices.Sort(files)
	slices.Reverse(files)
	return files, nil
}

func prune(runs string) {
	files, err := filepath.Glob(filepath.Join(runs, "*.log"))
	if err != nil || len(files) < Keep {
		return
	}
	slices.Sort(files)
	for _, f := range files[:len(files)-Keep+1] {
		_ = os.Remove(f)
	}
}

// secret matches the names of answers, flags and variables whose values
// stay out of the log.
var secret = regexp.MustCompile(`(?i)PASSWORD|SECRET|TOKEN|KEY`)

var secretAssign = regexp.MustCompile(`(?i)\b([A-Z0-9_]*(?:PASSWORD|SECRET|TOKEN|KEY)[A-Z0-9_]*)=\S+`)

func redactLines(s string) string { return secretAssign.ReplaceAllString(s, "$1=[redacted]") }

func redactArgs(argv []string) []string {
	out := slices.Clone(argv)
	for i, a := range out {
		out[i] = redactLines(a)
	}
	return out
}

func fileSafe(s string) string {
	s = regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(s), "-")
	if s = strings.Trim(s, "-"); s == "" {
		return "menu"
	}
	return s
}
