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

// Spin runs fn behind a spinner labelled label, then leaves a ✔ or ✖ line
// with the time it took. What fn prints, and what the commands it runs
// print, is held back and shown only when it fails (or with Verbose). When
// ctx is cancelled (Ctrl+C) it returns ErrCancelled.
func Spin(ctx context.Context, label string, fn func() error) error {
	out := os.Stderr
	tty := term.IsTerminal(int(out.Fd()))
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

	stop := make(chan struct{})
	spun := make(chan struct{})
	go func() {
		defer close(spun)
		if !tty {
			return
		}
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

	err = fn()
	os.Stdout, os.Stderr = stdout, stderr
	_ = w.Close()
	<-copied
	_ = r.Close()
	close(stop)
	<-spun
	return finish(ctx, out, label, start, err, &held, tty)
}

func finish(ctx context.Context, out *os.File, label string, start time.Time, err error, held *bytes.Buffer, tty bool) error {
	took := Dim(fmt.Sprintf("%.1fs", time.Since(start).Seconds()))
	clear := ""
	if tty {
		clear = "\r\x1b[K"
	}
	if ctx.Err() != nil {
		fmt.Fprintln(out, clear+Red("✖")+" "+label)
		return ErrCancelled
	}
	if err == nil {
		fmt.Fprintln(out, clear+Green("✔")+" "+label+" "+took)
		return nil
	}
	fmt.Fprintln(out, clear+Red("✖")+" "+label+" "+took)
	if held != nil {
		for _, l := range strings.Split(strings.TrimRight(held.String(), "\n"), "\n") {
			if l != "" {
				fmt.Fprintln(out, "  "+Red("│")+" "+l)
			}
		}
	}
	return err
}
