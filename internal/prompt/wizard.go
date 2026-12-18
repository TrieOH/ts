package prompt

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
)

// Run asks the flow's steps in the terminal and fills a. Esc goes back a
// step (← too, except while editing text); Ctrl+C, or no to a Confirm,
// returns ErrCancelled. It draws inline: the answered lines stay in
// scrollback.
func Run(flow Flow, a *Answers) error {
	if !IsTerminal() {
		return errors.New("no terminal to ask in; pass -y to run with the arguments, flags and defaults")
	}
	w := newWizard(flow, a)
	if w.quit {
		fmt.Fprint(os.Stderr, w.final)
		return w.err
	}
	m, err := tea.NewProgram(w, tea.WithOutput(os.Stderr), tea.WithoutSignalHandler()).Run()
	if errors.Is(err, tea.ErrInterrupted) {
		return ErrCancelled
	}
	if err != nil {
		return err
	}
	w = m.(*wizard)
	// The last lines are printed once the program is gone, so they reach
	// scrollback whole even when they're taller than the terminal.
	fmt.Fprint(os.Stderr, w.final)
	return w.err
}

type wizard struct {
	flow  Flow
	a     *Answers
	i     int
	st    Step
	input textinput.Model
	vp    viewport.Model // a Confirm's preview, when it has one
	cur   int            // select/multi cursor
	sel   map[string]bool
	yes   bool // confirm
	msg   string
	tried bool
	w, h  int

	quit  bool
	final string // what stays on screen once it's over
	err   error
}

func newWizard(flow Flow, a *Answers) *wizard {
	w := &wizard{flow: flow, a: a, w: 80, h: 24}
	w.enter(1)
	return w
}

func (w *wizard) Init() tea.Cmd { return nil }

// enter sets up step i, skipping Info steps in direction dir; past the last
// step it finishes.
func (w *wizard) enter(dir int) {
	steps := w.flow(w.a)
	for w.i >= 0 && w.i < len(steps) && steps[w.i].Kind == Info && !steps[w.i].Final {
		w.i += dir
		steps = w.flow(w.a)
	}
	if w.i < 0 {
		w.i = 0
		w.enter(1)
		return
	}
	if w.i >= len(steps) || steps[w.i].Final {
		n := w.i
		if n < len(steps) {
			n++
		}
		w.end(lines(w.done(steps[:n])), nil)
		return
	}
	w.st = steps[w.i]
	w.msg, w.tried = "", false
	switch w.st.Kind {
	case Text:
		w.input = newInput(w.st.textDefault(w.a), w.w)
	case Select:
		opts := w.st.options(w.a)
		w.cur = -1
		if v, ok := w.a.v[w.st.ID]; ok {
			w.cur = indexOf(opts, v)
		}
		if w.cur < 0 {
			w.cur = indexOf(opts, w.st.def(w.a))
		}
		if w.cur < 0 {
			w.cur = firstEnabled(opts)
		}
	case Multi:
		w.sel = map[string]bool{}
		l, ok := w.a.v[w.st.ID].([]string)
		if !ok {
			l, _ = w.st.def(w.a).([]string)
		}
		for _, v := range l {
			w.sel[v] = true
		}
		w.cur = max(0, firstEnabled(w.st.options(w.a)))
	case Confirm:
		w.yes = true
		if v, ok := w.a.v[w.st.ID].(bool); ok {
			w.yes = v
		}
		w.vp = viewport.New()
		if w.st.Preview != nil {
			w.vp.SetContentLines(w.st.Preview(w.a))
		}
		w.fit()
	}
}

func newInput(placeholder string, width int) textinput.Model {
	in := textinput.New()
	in.Prompt = ""
	in.Placeholder = placeholder
	s := in.Styles()
	s.Focused.Placeholder = dimStyle
	s.Focused.Text = plainStyle
	s.Cursor.Blink = false
	in.SetStyles(s)
	in.SetWidth(max(10, width-4))
	in.Focus()
	return in
}

// fit sizes a Confirm's preview: whole when it fits, else what fits above
// the question, scrolling.
func (w *wizard) fit() {
	w.vp.SetWidth(w.w)
	w.vp.SetHeight(max(1, min(w.vp.TotalLineCount(), w.h-3)))
}

func (w *wizard) scrolls() bool { return w.vp.TotalLineCount() > w.vp.Height() }

func indexOf(opts []Option, v any) int {
	if v == nil {
		return -1
	}
	for i, o := range opts {
		if !o.Disabled && (o.Value == v || fmt.Sprint(o.Value) == fmt.Sprint(v)) {
			return i
		}
	}
	return -1
}

func firstEnabled(opts []Option) int {
	for i, o := range opts {
		if !o.Disabled {
			return i
		}
	}
	return -1
}

func (w *wizard) done(steps []Step) []string {
	out := make([]string, 0, len(steps))
	for _, st := range steps {
		out = append(out, DoneLine(st, w.a))
	}
	return out
}

func lines(l []string) string {
	if len(l) == 0 {
		return ""
	}
	return strings.Join(l, "\n") + "\n"
}

func (w *wizard) end(final string, err error) {
	w.quit, w.final, w.err = true, final, err
}

func (w *wizard) stop(msg string) {
	l := w.done(w.flow(w.a)[:w.i])
	l = append(l, Red("✖")+" "+Bold(w.st.Label), Red("✖ ")+msg)
	w.end(lines(l), ErrCancelled)
}

func (w *wizard) next() {
	w.i++
	w.enter(1)
}

func (w *wizard) back() {
	if w.i == 0 {
		return
	}
	steps := w.flow(w.a)
	j := w.i - 1
	for j > 0 && steps[j].Kind == Info {
		j--
	}
	if steps[j].Kind == Info {
		return
	}
	w.i = j
	w.enter(-1)
}

func (w *wizard) effective() string {
	if v := w.input.Value(); v != "" {
		return v
	}
	return w.st.textDefault(w.a)
}

func (w *wizard) textErr() string {
	v := w.effective()
	if v == "" {
		if w.tried && !w.st.Optional {
			return "required"
		}
		return ""
	}
	if w.st.Validate != nil {
		return w.st.Validate(v, w.a)
	}
	return ""
}

func (w *wizard) move(d int) {
	opts := w.st.options(w.a)
	if firstEnabled(opts) < 0 {
		return
	}
	j := w.cur
	for {
		j = (j + d + len(opts)) % len(opts)
		if !opts[j].Disabled {
			break
		}
	}
	w.cur = j
}

func (w *wizard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		w.w, w.h = msg.Width, msg.Height
		w.input.SetWidth(max(10, w.w-4))
		if w.st.Kind == Confirm {
			w.fit()
		}
		return w, nil
	case tea.KeyPressMsg:
		w.key(msg)
		if w.quit {
			return w, tea.Quit
		}
		return w, nil
	case tea.PasteMsg:
		if w.st.Kind == Text {
			var cmd tea.Cmd
			w.input, cmd = w.input.Update(msg)
			return w, cmd
		}
	case tea.MouseWheelMsg:
		if w.st.Kind == Confirm {
			var cmd tea.Cmd
			w.vp, cmd = w.vp.Update(msg)
			return w, cmd
		}
	}
	return w, nil
}

func (w *wizard) key(k tea.KeyPressMsg) {
	s := k.String()
	switch s {
	case "ctrl+c", "ctrl+d":
		w.stop("Cancelled. Nothing was written.")
		return
	case "esc":
		w.back()
		return
	case "left":
		// In text, ← edits; it goes back only from an empty answer.
		if w.st.Kind != Text || w.input.Value() == "" {
			w.back()
			return
		}
	}
	switch w.st.Kind {
	case Text:
		w.keyText(k, s)
	case Select:
		w.keySelect(s)
	case Multi:
		w.keyMulti(s)
	case Confirm:
		w.keyConfirm(k, s)
	}
}

func (w *wizard) keyText(k tea.KeyPressMsg, s string) {
	switch s {
	case "tab":
		w.input.SetValue(w.st.textDefault(w.a))
		w.input.CursorEnd()
	case "enter":
		w.tried = true
		if w.textErr() != "" {
			return
		}
		typed := w.input.Value() != ""
		w.a.v[w.st.ID] = w.effective()
		w.a.defaulted[w.st.ID] = !typed && w.st.def(w.a) != nil
		w.next()
	default:
		w.input, _ = w.input.Update(k)
	}
}

func (w *wizard) keySelect(s string) {
	switch s {
	case "up", "shift+tab", "k":
		w.move(-1)
	case "down", "tab", "j":
		w.move(1)
	case "enter":
		opts := w.st.options(w.a)
		if w.cur < 0 || opts[w.cur].Disabled {
			return
		}
		w.a.v[w.st.ID] = opts[w.cur].Value
		w.next()
	}
}

func (w *wizard) keyMulti(s string) {
	opts := w.st.options(w.a)
	switch s {
	case "up", "shift+tab", "k":
		w.move(-1)
	case "down", "tab", "j":
		w.move(1)
	case "space":
		if w.cur < 0 || opts[w.cur].Disabled {
			return
		}
		v := fmt.Sprint(opts[w.cur].Value)
		w.sel[v] = !w.sel[v]
		w.msg = ""
	case "enter":
		var l []string
		for _, o := range opts {
			if v := fmt.Sprint(o.Value); w.sel[v] && !o.Disabled {
				l = append(l, v)
			}
		}
		if len(l) < w.st.Min {
			w.msg = "pick at least one (space toggles)"
			return
		}
		w.a.v[w.st.ID] = l
		w.next()
	}
}

func (w *wizard) keyConfirm(k tea.KeyPressMsg, s string) {
	switch s {
	case "tab", "space", "right":
		w.yes = !w.yes
	case "y", "Y":
		w.yes = true
	case "n", "N":
		w.yes = false
	case "enter":
		w.a.v[w.st.ID] = w.yes
		if !w.yes {
			w.stop("Stopped. Nothing was written.")
			return
		}
		w.next()
	case "up", "down":
		if !w.scrolls() {
			w.yes = !w.yes
			return
		}
		w.vp, _ = w.vp.Update(k)
	default: // pgup/pgdn, home/end scroll the preview
		w.vp, _ = w.vp.Update(k)
	}
}

func (w *wizard) View() tea.View {
	if w.quit {
		return tea.NewView("")
	}
	done := w.done(w.flow(w.a)[:w.i])
	cur := w.current()
	// Keep the question on screen: drop the oldest answered lines when it
	// all doesn't fit (they're printed whole at the end).
	if extra := len(done) + len(cur) - w.h; extra > 0 {
		done = done[min(extra+1, len(done)):]
		done = append([]string{Dim("…")}, done...)
	}
	return tea.NewView(strings.Join(append(done, cur...), "\n"))
}

// current is the lines of the step being asked.
func (w *wizard) current() []string {
	st := w.st
	q := Orange("?") + " " + Bold(st.Label) + " " + Dim("›") + " "
	var out []string
	switch st.Kind {
	case Text:
		out = append(out, q+w.input.View())
		if e := w.textErr(); e != "" {
			out = append(out, "  "+Red("✖ "+e))
		} else if st.Hint != nil {
			if h := st.Hint(w.a); h != "" {
				out = append(out, "  "+Dim(h))
			}
		}
	case Select:
		out = append(out, q+Dim("- ↑↓ to move, ⏎ to pick"))
		for j, o := range st.options(w.a) {
			out = append(out, optionLine(j == w.cur, "", o))
		}
	case Multi:
		out = append(out, q+Dim("- space to toggle, ⏎ to submit"))
		for j, o := range st.options(w.a) {
			box := Dim("◯")
			switch {
			case o.Disabled:
				box = Green("✔")
			case w.sel[fmt.Sprint(o.Value)]:
				box = Orange("◉")
			}
			out = append(out, optionLine(j == w.cur, box+" ", o))
		}
		if w.msg != "" {
			out = append(out, "  "+Red("✖ "+w.msg))
		}
	case Confirm:
		if st.Preview != nil {
			out = append(out, w.vp.View())
		}
		yn := "no"
		if w.yes {
			yn = "yes"
		}
		out = append(out, q+Dim("(Y/n)")+" "+underline(yn))
		if w.scrolls() {
			out = append(out, Dim(fmt.Sprintf("  ↑↓ pgup pgdn to scroll · %d%%", int(w.vp.ScrollPercent()*100))))
		}
	}
	return out
}

func optionLine(on bool, box string, o Option) string {
	pointer := "  "
	if on {
		pointer = Orange("❯") + " "
	}
	lbl := o.Label
	switch {
	case o.Disabled:
		lbl = Dim(lbl)
	case on:
		lbl = underline(lbl)
	}
	if o.Hint != "" {
		lbl += "  " + Dim(o.Hint)
	}
	return pointer + box + lbl
}
