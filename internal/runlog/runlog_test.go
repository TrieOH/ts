package runlog

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLogKeepsAnswersOutputAndError(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	project := filepath.Join(t.TempDir(), "My App")
	l := Start(project, "v1.2.3", "add route", []string{"add", "route", "--detail", "API_KEY=abc"})
	if l == nil {
		t.Fatal("no log")
	}
	Answers(map[string]any{"rOp": "listTodos", "dbPassword": "hunter2"})
	Step("sqlc", []byte("db/queries/todos.sql:1:1: boom\nTODO_POSTGRES_PASSWORD=secret\n"), time.Second, errors.New("sqlc exited with 1"))
	path := Finish(fmt.Errorf("todo: %w", errors.New("sqlc exited with 1")))
	raw, err := os.ReadFile(path) //nolint:gosec // test file
	if err != nil {
		t.Fatal(err)
	}
	got := string(raw)
	for _, want := range []string{"ts v1.2.3", "argv: add route --detail API_KEY=[redacted]", "rOp = listTodos", "dbPassword = [redacted]", "-- sqlc (failed: sqlc exited with 1", "boom", "TODO_POSTGRES_PASSWORD=[redacted]", "== error\ntodo: sqlc exited with 1\nsqlc exited with 1"} {
		if !strings.Contains(got, want) {
			t.Errorf("log lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "hunter2") || strings.Contains(got, "=secret") || strings.Contains(got, "abc") {
		t.Errorf("a secret reached the log:\n%s", got)
	}
	dir, _ := ProjectDir(project)
	if !strings.HasPrefix(filepath.Base(dir), "my-app-") {
		t.Errorf("project folder %s, want my-app-<hash>", dir)
	}
	target, err := os.Readlink(filepath.Join(dir, "latest.log"))
	if err != nil || filepath.Join(dir, target) != path {
		t.Errorf("latest.log → %q (%v), want %s", target, err, path)
	}
	runs, err := Runs(project)
	if err != nil || len(runs) != 1 || runs[0] != path {
		t.Errorf("Runs = %v, %v", runs, err)
	}
}

func TestPruneKeepsTheLastRuns(t *testing.T) {
	runs := t.TempDir()
	for i := range Keep + 5 {
		err := os.WriteFile(filepath.Join(runs, fmt.Sprintf("2026-01-01T00-00-%03d-x.log", i)), nil, 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}
	prune(runs)
	files, _ := filepath.Glob(filepath.Join(runs, "*.log"))
	if len(files) != Keep-1 {
		t.Errorf("%d runs left, want %d (room for the new one)", len(files), Keep-1)
	}
}
