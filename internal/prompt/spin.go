package prompt

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/term"
)

// Verbose shows the tools' own output under each step instead of holding
// it back.
var Verbose bool

// spinSize, when set, is the terminal size the spinner assumes (tests,
// whose output isn't a terminal).
var spinSize *[2]int

// isTTY is overridden in tests to exercise both TTY and non-TTY paths.
var isTTY = func(fd int) bool { return term.IsTerminal(uintptr(fd)) }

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
		return finish(ctx, out, label, start, err, nil)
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

	var spun chan struct{}
	var p *tea.Program
	if tty {
		opts := []tea.ProgramOption{tea.WithOutput(out), tea.WithInput(nil), tea.WithoutSignalHandler()}
		if spinSize != nil {
			opts = append(opts, tea.WithWindowSize(spinSize[0], spinSize[1]))
		}
		p = tea.NewProgram(spinModel{s: spinner.New(spinner.WithSpinner(frames), spinner.WithStyle(orangeSty)), label: label}, opts...)
		spun = make(chan struct{})
		go func() {
			defer close(spun)
			_, _ = p.Run() // the spinner only draws; its error changes nothing
		}()
	}

	err = fn()
	os.Stdout, os.Stderr = stdout, stderr
	_ = w.Close()
	<-copied
	_ = r.Close()
	if tty {
		p.Send(stopSpin{})
		<-spun
	}
	return finish(ctx, out, label, start, err, &held)
}

// OnStep is told about every step Spin ran, with everything it printed
// (even what the spinner held back): ts keeps it in its run log.
var OnStep = func(_ string, _ []byte, _ time.Duration, _ error) {}

func finish(ctx context.Context, out *os.File, label string, start time.Time, err error, held *bytes.Buffer) error {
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
	if ctx.Err() != nil {
		fmt.Fprintln(out, Red("✖")+" "+label)
		return ErrCancelled
	}
	if err == nil {
		fmt.Fprintln(out, Green("✔")+" "+label+" "+took)
		return nil
	}
	fmt.Fprintln(out, Red("✖")+" "+label+" "+took)
	if held != nil {
		for l := range strings.SplitSeq(strings.TrimRight(held.String(), "\n"), "\n") {
			if l != "" {
				fmt.Fprintln(out, "  "+Red("│")+" "+l)
			}
		}
	}
	return err
}

var frames = spinner.Spinner{Frames: []string{"◐", "◓", "◑", "◒"}, FPS: 90 * time.Millisecond}

// stopSpin ends the spinner once fn returns.
type stopSpin struct{}

// spinModel is the spinner line; it draws nothing once it quits, so the ✔
// or ✖ line takes its place.
type spinModel struct {
	s     spinner.Model
	label string
	done  bool
}

func (m spinModel) Init() tea.Cmd { return m.s.Tick }

func (m spinModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if _, ok := msg.(stopSpin); ok {
		m.done = true
		return m, tea.Quit
	}
	var cmd tea.Cmd
	m.s, cmd = m.s.Update(msg)
	return m, cmd
}

func (m spinModel) View() tea.View {
	if m.done {
		return tea.NewView("")
	}
	return tea.NewView(m.s.View() + " " + m.label)
}
