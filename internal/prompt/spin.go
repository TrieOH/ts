package prompt

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/term"
)

// Verbose shows the tools' own output under each step instead of holding
// it back.
var Verbose bool

// isTTY is overridden in tests to exercise both TTY and non-TTY paths.
var isTTY = term.IsTerminal

// canSpin reports whether animated spinner frames should be emitted:
// stderr, stdout, and stdin must all be terminals, and neither TERM=dumb
// nor CI may be set.
func canSpin(out *os.File) bool {
	if os.Getenv("TERM") == "dumb" || os.Getenv("CI") != "" {
		return false
	}
	return isTTY(int(out.Fd())) && isTTY(int(os.Stdout.Fd())) && isTTY(int(os.Stdin.Fd()))
}

// Spin runs fn behind a spinner labelled label, then leaves a ✔ or ✖ line
// with the time it took. What fn prints, and what the commands it runs
// print, is held back and shown only when it fails (or with Verbose). When
// ctx is cancelled (Ctrl+C) it returns ErrCancelled.
func Spin(ctx context.Context, label string, fn func() error) error {
	out := os.Stderr
	tty := canSpin(out)
	start := time.Now()
	if Verbose {
		fmt.Fprintln(out, Orange("›")+" "+label)
		err := fn()
		return finish(ctx, out, label, start, err, nil, false)
	}

	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = w, w
	var held bytes.Buffer
	copied := make(chan struct{})
	go func() {
		_, _ = io.Copy(&held, r)
		close(copied)
	}()

	var stop, spun chan struct{}
	if tty {
		stop = make(chan struct{})
		spun = make(chan struct{})
		go func() {
			defer close(spun)
			frames := []string{"◐", "◓", "◑", "◒"}
			t := time.NewTicker(90 * time.Millisecond)
			defer t.Stop()
			for i := 0; ; i++ {
				fmt.Fprint(out, "\r\x1b[K"+Orange(frames[i%len(frames)])+" "+label)
				select {
				case <-stop:
					return
				case <-t.C:
				}
			}
		}()
	}

	err = fn()
	os.Stdout, os.Stderr = stdout, stderr
	_ = w.Close()
	<-copied
	_ = r.Close()
	if tty {
		close(stop)
		<-spun
	}
	return finish(ctx, out, label, start, err, &held, tty)
}

// OnStep is told about every step Spin ran, with everything it printed
// (even what the spinner held back): ts keeps it in its run log.
var OnStep = func(_ string, _ []byte, _ time.Duration, _ error) {}

func finish(ctx context.Context, out *os.File, label string, start time.Time, err error, held *bytes.Buffer, tty bool) error {
	var output []byte
	if held != nil {
		output = held.Bytes()
	}
	if ctx.Err() != nil && err == nil {
		OnStep(label, output, time.Since(start), ErrCancelled)
	} else {
		OnStep(label, output, time.Since(start), err)
	}
	took := Dim(fmt.Sprintf("%.1fs", time.Since(start).Seconds()))
	wipe := ""
	if tty {
		wipe = "\r\x1b[K"
	}
	if ctx.Err() != nil {
		fmt.Fprintln(out, wipe+Red("✖")+" "+label)
		return ErrCancelled
	}
	if err == nil {
		fmt.Fprintln(out, wipe+Green("✔")+" "+label+" "+took)
		return nil
	}
	fmt.Fprintln(out, wipe+Red("✖")+" "+label+" "+took)
	if held != nil {
		for l := range strings.SplitSeq(strings.TrimRight(held.String(), "\n"), "\n") {
			if l != "" {
				fmt.Fprintln(out, "  "+Red("│")+" "+l)
			}
		}
	}
	return err
}
