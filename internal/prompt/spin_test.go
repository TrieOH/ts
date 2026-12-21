package prompt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func captureSpin(t *testing.T, label string, fn func() error) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stderr
	os.Stderr = w
	spinErr := Spin(context.Background(), label, fn)
	os.Stderr = orig
	_ = w.Close()
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	_ = r.Close()
	return buf.String(), spinErr
}

func TestSpinNonTTY(t *testing.T) {
	origTTY := isTTY
	t.Cleanup(func() { isTTY = origTTY })
	isTTY = func(int) bool { return false }

	out, err := captureSpin(t, "building", func() error {
		time.Sleep(120 * time.Millisecond)
		fmt.Println("suppressed stdout")
		return nil
	})
	if err != nil {
		t.Fatalf("Spin returned error: %v", err)
	}
	for _, bad := range []string{"\r", "\x1b[K", "◐", "◓", "◑", "◒", "suppressed stdout"} {
		if strings.Contains(out, bad) {
			t.Errorf("non-TTY Spin output contains %q: %q", bad, out)
		}
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], "✔") || !strings.Contains(lines[0], "building") {
		t.Errorf("non-TTY Spin output = %q, want single ✔ line", out)
	}

	// Failure prints single ✖ line plus held output, still no spinner frames.
	out, err = captureSpin(t, "failing", func() error {
		fmt.Println("boom details")
		return errors.New("boom")
	})
	if err == nil || err.Error() != "boom" {
		t.Fatalf("Spin error = %v, want boom", err)
	}
	for _, bad := range []string{"\r", "\x1b[K", "◐", "◓", "◑", "◒"} {
		if strings.Contains(out, bad) {
			t.Errorf("non-TTY failing Spin output contains %q: %q", bad, out)
		}
	}
	if !strings.Contains(out, "✖") || !strings.Contains(out, "failing") || !strings.Contains(out, "boom details") {
		t.Errorf("non-TTY failing Spin output = %q", out)
	}
}

func TestCanSpinEnvAndTTY(t *testing.T) {
	origTTY := isTTY
	t.Cleanup(func() { isTTY = origTTY })

	t.Setenv("TERM", "xterm-256color")
	t.Setenv("CI", "")
	isTTY = func(int) bool { return true }
	if !canSpin(os.Stderr) {
		t.Error("canSpin = false when all streams are TTY and TERM/CI are clean; want true")
	}

	// TERM=dumb disables spinning.
	t.Setenv("TERM", "dumb")
	if canSpin(os.Stderr) {
		t.Error("canSpin = true with TERM=dumb; want false")
	}
	t.Setenv("TERM", "xterm-256color")

	// CI disables spinning.
	t.Setenv("CI", "true")
	if canSpin(os.Stderr) {
		t.Error("canSpin = true with CI=true; want false")
	}
	t.Setenv("CI", "")

	// Non-TTY stdout disables spinning even if stderr and stdin are TTYs.
	stdoutFd := int(os.Stdout.Fd())
	isTTY = func(fd int) bool { return fd != stdoutFd }
	if canSpin(os.Stderr) {
		t.Error("canSpin = true when stdout is not a TTY; want false")
	}
}

func TestIsTerminalDumbTerm(t *testing.T) {
	origTTY := isTTY
	t.Cleanup(func() { isTTY = origTTY })
	isTTY = func(int) bool { return true }

	t.Setenv("TERM", "xterm-256color")
	if !IsTerminal() {
		t.Error("IsTerminal() = false with TERM=xterm-256color on a TTY; want true")
	}

	t.Setenv("TERM", "dumb")
	if IsTerminal() {
		t.Error("IsTerminal() = true with TERM=dumb; want false")
	}
}

func TestSpinTTY(t *testing.T) {
	origTTY := isTTY
	t.Cleanup(func() { isTTY = origTTY })
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("CI", "")
	isTTY = func(int) bool { return true }
	spinSize = &[2]int{80, 24}
	t.Cleanup(func() { spinSize = nil })

	out, err := captureSpin(t, "working", func() error {
		time.Sleep(120 * time.Millisecond)
		return nil
	})
	if err != nil {
		t.Fatalf("Spin returned error: %v", err)
	}
	if !strings.ContainsAny(out, "◐◓◑◒") {
		t.Errorf("TTY Spin output missing spinner frame: %q", out)
	}
	if !strings.Contains(out, "✔") || !strings.Contains(out, "working") {
		t.Errorf("TTY Spin output missing final result: %q", out)
	}
}
