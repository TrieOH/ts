package prompt

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/term"
)

// ErrCancelled is what Run returns when the answers were abandoned: Ctrl+C,
// or no to a confirmation. Nothing was written.
var ErrCancelled = errors.New("cancelled")

// Kind is what a step asks for.
type Kind int

const (
	Text    Kind = iota // a line of text; its answer is a string
	Select              // one option; its answer is the option's Value
	Multi               // any options; its answer is a []string of Values
	Confirm             // yes or no; its answer is a bool, and no cancels
	Info                // a line that asks nothing
)

// Option is one choice of a Select or a Multi.
type Option struct {
	Value    any
	Label    string
	Hint     string
	Disabled bool // shown, not pickable; in a Multi it reads as already on
}

// Step is one question.
type Step struct {
	ID    string
	Label string // the question; for Info, the line
	Kind  Kind
	// Default is the suggested answer when the step has none yet. A text
	// default shows dimmed: Enter takes it, Tab copies it in to edit.
	Default  func(*Answers) any
	Options  func(*Answers) []Option
	Validate func(string, *Answers) string // a text answer's problem, or ""
	Hint     func(*Answers) string         // shown under a text question
	Optional bool                          // a text answer may be empty
	Loop     bool                          // an empty optional answer reads "done"
	Min      int                           // a Multi needs this many on
	// Required names what's missing when -y meets a step with no answer
	// and no default; without it the first option or "" is taken.
	Required string
	// MissingErr, when set, is the exact error returned by Auto when this
	// step has no answer and no default.
	MissingErr string
	Preview    func(*Answers) []string // lines shown above a Confirm
	Final      bool                    // an Info that ends the questions
}

// Flow lists the steps for the answers so far: a step can depend on an
// earlier answer, and the list grows as answers come in.
type Flow func(*Answers) []Step

// Answers holds what was answered, or given up front (flags and args,
// which become the defaults).
type Answers struct {
	v         map[string]any
	defaulted map[string]bool // text answers taken from Default, recomputed when revisited
}

// NewAnswers starts from init; its nil values are left out.
func NewAnswers(init map[string]any) *Answers {
	a := &Answers{v: map[string]any{}, defaulted: map[string]bool{}}
	for k, v := range init {
		if v != nil {
			a.v[k] = v
		}
	}
	return a
}

func (a *Answers) Get(id string) (any, bool) { v, ok := a.v[id]; return v, ok }

// All is every answer, by step ID (a copy).
func (a *Answers) All() map[string]any  { return maps.Clone(a.v) }
func (a *Answers) Set(id string, v any) { a.v[id] = v }

func (a *Answers) Str(id string) string {
	s, _ := a.v[id].(string)
	return s
}

func (a *Answers) Bool(id string) bool {
	b, _ := a.v[id].(bool)
	return b
}

func (a *Answers) List(id string) []string {
	l, _ := a.v[id].([]string)
	return l
}

func (st Step) options(a *Answers) []Option {
	if st.Options == nil {
		return nil
	}
	return st.Options(a)
}

func (st Step) def(a *Answers) any {
	if st.Default == nil {
		return nil
	}
	return st.Default(a)
}

// textDefault is what Enter takes on an empty text question.
func (st Step) textDefault(a *Answers) string {
	if v, ok := a.v[st.ID]; ok && !a.defaulted[st.ID] {
		return fmt.Sprint(v)
	}
	if d, ok := st.def(a).(string); ok {
		return d
	}
	return ""
}

func label(opts []Option, v any) string {
	for _, o := range opts {
		if o.Value == v {
			return o.Label
		}
	}
	return fmt.Sprint(v)
}

// DoneLine is the answered step, as it stays on screen.
func DoneLine(st Step, a *Answers) string {
	if st.Kind == Info {
		return Dim("ℹ " + st.Label)
	}
	v, _ := a.v[st.ID]
	var s string
	switch st.Kind {
	case Multi:
		s = "none"
		if l := a.List(st.ID); len(l) > 0 {
			s = strings.Join(l, ", ")
		}
	case Confirm:
		s = "no"
		if a.Bool(st.ID) {
			s = "yes"
		}
	case Select:
		s = strings.TrimSuffix(label(st.options(a), v), "…")
	default:
		s = fmt.Sprint(v)
		if s == "" {
			s = Dim("(none)")
			if st.Loop {
				s = Dim("done")
			}
		}
	}
	return Green("✔") + " " + Bold(st.Label) + " " + Dim("…") + " " + s
}

// Auto answers every step without asking (-y): the answer given up front,
// else the default, else the first option; a step with Required and none of
// those is an error. It prints the answers as Run would leave them.
func Auto(flow Flow, a *Answers) error {
	var steps []Step
	i := 0
	for range 500 {
		steps = flow(a)
		if i >= len(steps) || steps[i].Final {
			break
		}
		st := steps[i]
		i++
		switch st.Kind {
		case Info:
			continue
		case Confirm:
			if _, ok := a.v[st.ID]; !ok {
				a.v[st.ID] = true
			}
			if !a.Bool(st.ID) {
				return fmt.Errorf("%s: no", st.Label)
			}
			continue
		}
		err := auto(st, a)
		if err != nil {
			return err
		}
	}
	for _, st := range steps {
		if st.Kind != Confirm && (st.Kind != Info || !st.Final) {
			if _, ok := a.v[st.ID]; ok || st.Kind == Info {
				fmt.Fprintln(os.Stderr, DoneLine(st, a))
			}
		}
	}
	return nil
}

// auto answers a text, select or multi step.
func auto(st Step, a *Answers) error {
	v, ok := a.v[st.ID]
	if !ok {
		v = st.def(a)
	}
	switch st.Kind {
	case Text:
		s := ""
		if v != nil {
			s = fmt.Sprint(v)
		}
		if s == "" && !st.Optional {
			return missing(st)
		}
		if s != "" && st.Validate != nil {
			if e := st.Validate(s, a); e != "" {
				return fmt.Errorf("%s %q: %s", strings.ToLower(st.Label), s, e)
			}
		}
		v = s
	case Select:
		opts := enabled(st.options(a))
		if v == nil {
			if st.Required != "" || st.MissingErr != "" || len(opts) == 0 {
				return missing(st)
			}
			v = opts[0].Value
		}
		if st.Validate != nil {
			if e := st.Validate(fmt.Sprint(v), a); e != "" {
				return fmt.Errorf("%s %q: %s", strings.ToLower(st.Label), fmt.Sprint(v), e)
			}
		}
		hit := slices.IndexFunc(opts, func(o Option) bool {
			return o.Value == v || strings.EqualFold(fmt.Sprint(o.Value), fmt.Sprint(v))
		})
		if hit < 0 {
			return notAnOption(st, v, opts)
		}
		v = opts[hit].Value
	case Multi:
		l, _ := v.([]string)
		if len(l) < st.Min {
			return missing(st)
		}
		v = l
	}
	a.v[st.ID] = v
	return nil
}

func notAnOption(st Step, v any, opts []Option) error {
	names := make([]string, 0, len(opts))
	for _, o := range opts {
		if s, ok := o.Value.(string); !ok || !strings.HasPrefix(s, "_") {
			names = append(names, o.Label)
		}
	}
	return fmt.Errorf("%s %q isn't one of: %s", strings.ToLower(st.Label), fmt.Sprint(v), strings.Join(names, ", "))
}

func missing(st Step) error {
	if st.MissingErr != "" {
		return errors.New(st.MissingErr)
	}
	what := st.Required
	if what == "" {
		what = strings.ToLower(st.Label)
	}
	return fmt.Errorf("missing %s: with -y it has to come from the arguments or flags", what)
}

func enabled(opts []Option) []Option {
	out := make([]Option, 0, len(opts))
	for _, o := range opts {
		if !o.Disabled {
			out = append(out, o)
		}
	}
	return out
}

// Run asks the flow's steps in the terminal and fills a. Esc or ← goes back
// a step; Ctrl+C, or no to a Confirm, returns ErrCancelled.
func Run(flow Flow, a *Answers) error {
	s, err := openScreen()
	if err != nil {
		return err
	}
	defer s.close()
	w := &wizard{flow: flow, a: a, s: s}
	return w.run()
}

type wizard struct {
	flow  Flow
	a     *Answers
	s     *screen
	i     int
	st    Step
	text  []rune
	cur   int             // select/multi cursor
	sel   map[string]bool // multi
	yes   bool            // confirm
	err   string
	tried bool
}

func (w *wizard) run() error {
	done, err := w.enter(1)
	if done || err != nil {
		return err
	}
	for {
		k, err := w.s.key()
		if err != nil {
			return err
		}
		done, err := w.handle(k)
		if done || err != nil {
			return err
		}
	}
}

// enter sets up step i, skipping Info steps in direction dir; it reports
// whether the flow is done.
func (w *wizard) enter(dir int) (bool, error) {
	steps := w.flow(w.a)
	for w.i >= 0 && w.i < len(steps) && steps[w.i].Kind == Info && !steps[w.i].Final {
		w.i += dir
		steps = w.flow(w.a)
	}
	if w.i < 0 {
		w.i = 0
		return w.enter(1)
	}
	if w.i >= len(steps) || steps[w.i].Final {
		n := w.i
		if n < len(steps) {
			n++
		}
		w.finish(steps[:n])
		return true, nil
	}
	w.st = steps[w.i]
	w.err, w.tried, w.text = "", false, nil
	switch w.st.Kind {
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
	}
	w.render()
	return false, nil
}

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
	lines := make([]string, 0, len(steps))
	for _, st := range steps {
		lines = append(lines, DoneLine(st, w.a))
	}
	return lines
}

func (w *wizard) finish(steps []Step) {
	w.s.commit(w.done(steps))
}

func (w *wizard) stop(msg string) error {
	steps := w.flow(w.a)
	lines := w.done(steps[:w.i])
	lines = append(lines, Red("✖")+" "+Bold(w.st.Label), Red("✖ ")+msg)
	w.s.commit(lines)
	return ErrCancelled
}

func (w *wizard) next() (bool, error) {
	w.i++
	return w.enter(1)
}

func (w *wizard) back() (bool, error) {
	if w.i == 0 {
		return false, nil
	}
	steps := w.flow(w.a)
	j := w.i - 1
	for j > 0 && steps[j].Kind == Info {
		j--
	}
	if steps[j].Kind == Info {
		return false, nil
	}
	w.i = j
	return w.enter(-1)
}

func (w *wizard) effective() string {
	if len(w.text) > 0 {
		return string(w.text)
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

func (w *wizard) handle(k key) (bool, error) { //nolint:gocyclo // one flat case per key
	switch k.name {
	case "ctrlc":
		return true, w.stop("Cancelled. Nothing was written.")
	case "esc", "left":
		return w.back()
	}
	switch w.st.Kind {
	case Text:
		switch k.name {
		case "tab":
			w.text = []rune(w.st.textDefault(w.a))
		case "backspace":
			if len(w.text) > 0 {
				w.text = w.text[:len(w.text)-1]
			}
		case "ctrlu":
			w.text = nil
		case "enter":
			w.tried = true
			if w.textErr() != "" {
				break
			}
			typed := len(w.text) > 0
			w.a.v[w.st.ID] = w.effective()
			w.a.defaulted[w.st.ID] = !typed && w.st.def(w.a) != nil
			return w.next()
		case "":
			w.text = append(w.text, k.text...)
		}
	case Select:
		switch k.name {
		case "up":
			w.move(-1)
		case "down", "tab":
			w.move(1)
		case "enter":
			opts := w.st.options(w.a)
			if w.cur < 0 || opts[w.cur].Disabled {
				break
			}
			w.a.v[w.st.ID] = opts[w.cur].Value
			return w.next()
		}
	case Multi:
		opts := w.st.options(w.a)
		switch k.name {
		case "up":
			w.move(-1)
		case "down", "tab":
			w.move(1)
		case "":
			if string(k.text) != " " || w.cur < 0 || opts[w.cur].Disabled {
				break
			}
			v := fmt.Sprint(opts[w.cur].Value)
			w.sel[v] = !w.sel[v]
			w.err = ""
		case "enter":
			var l []string
			for _, o := range opts {
				if v := fmt.Sprint(o.Value); w.sel[v] && !o.Disabled {
					l = append(l, v)
				}
			}
			if len(l) < w.st.Min {
				w.err = "pick at least one (space toggles)"
				break
			}
			w.a.v[w.st.ID] = l
			return w.next()
		}
	case Confirm:
		switch k.name {
		case "up", "down", "tab":
			w.yes = !w.yes
		case "":
			switch strings.ToLower(string(k.text)) {
			case "y":
				w.yes = true
			case "n":
				w.yes = false
			case " ":
				w.yes = !w.yes
			}
		case "enter":
			w.a.v[w.st.ID] = w.yes
			if !w.yes {
				return true, w.stop("Stopped. Nothing was written.")
			}
			return w.next()
		}
	}
	w.render()
	return false, nil
}

func (w *wizard) render() {
	steps := w.flow(w.a)
	lines := w.done(steps[:w.i])
	st := w.st
	q := Orange("?") + " " + Bold(st.Label) + " " + Dim("›") + " "
	switch st.Kind {
	case Text:
		d := st.textDefault(w.a)
		line := q + string(w.text) + cursor()
		if len(w.text) == 0 && d != "" {
			line += Dim(d)
		}
		lines = append(lines, line)
		if e := w.textErr(); e != "" {
			lines = append(lines, "  "+Red("✖ "+e))
		} else if st.Hint != nil {
			if h := st.Hint(w.a); h != "" {
				lines = append(lines, "  "+Dim(h))
			}
		}
	case Select:
		lines = append(lines, q+Dim("- ↑↓ to move, ⏎ to pick"))
		for j, o := range st.options(w.a) {
			lines = append(lines, optionLine(j == w.cur, "", o))
		}
	case Multi:
		lines = append(lines, q+Dim("- space to toggle, ⏎ to submit"))
		for j, o := range st.options(w.a) {
			box := Dim("◯")
			switch {
			case o.Disabled:
				box = Green("✔")
			case w.sel[fmt.Sprint(o.Value)]:
				box = Orange("◉")
			}
			lines = append(lines, optionLine(j == w.cur, box+" ", o))
		}
		if w.err != "" {
			lines = append(lines, "  "+Red("✖ "+w.err))
		}
	case Confirm:
		if st.Preview != nil {
			lines = append(lines, st.Preview(w.a)...)
		}
		yn := "no"
		if w.yes {
			yn = "yes"
		}
		lines = append(lines, q+Dim("(Y/n)")+" "+underline(yn)+cursor())
	}
	w.s.draw(lines)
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

func cursor() string {
	if color {
		return "\x1b[7m \x1b[27m"
	}
	return "_"
}

// screen is the terminal in raw mode, redrawing the questions in place.
type screen struct {
	in   *os.File
	out  *os.File
	old  *term.State
	rows int
	buf  []byte
}

func openScreen() (*screen, error) {
	if !IsTerminal() {
		return nil, errors.New("no terminal to ask in; pass -y to run with the arguments, flags and defaults")
	}
	old, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		return nil, err
	}
	s := &screen{in: os.Stdin, out: os.Stderr, old: old}
	fmt.Fprint(s.out, "\x1b[?25l")
	return s, nil
}

func (s *screen) close() {
	fmt.Fprint(s.out, "\x1b[?25h")
	_ = term.Restore(int(s.in.Fd()), s.old)
}

func (s *screen) draw(lines []string) {
	var b strings.Builder
	if s.rows > 1 {
		fmt.Fprintf(&b, "\x1b[%dA", s.rows-1)
	}
	b.WriteString("\r\x1b[J")
	cols, _, err := term.GetSize(int(s.out.Fd()))
	if err != nil {
		cols = 0
	}
	rows := 0
	for i, l := range lines {
		if i > 0 {
			b.WriteString("\r\n")
		}
		b.WriteString(l)
		n, r := width(l), 1
		if cols > 0 && n > cols {
			r = (n + cols - 1) / cols
		}
		rows += r
	}
	s.rows = rows
	fmt.Fprint(s.out, b.String())
}

// commit draws lines for the last time and moves below them.
func (s *screen) commit(lines []string) {
	s.draw(lines)
	fmt.Fprint(s.out, "\r\n")
	s.rows = 0
}

type key struct {
	name string // "" for text
	text []rune
}

func (s *screen) key() (key, error) {
	for {
		if len(s.buf) > 0 {
			k, n := parseKey(s.buf)
			s.buf = s.buf[n:]
			return k, nil
		}
		b := make([]byte, 64)
		n, err := s.in.Read(b)
		if err != nil {
			return key{}, err
		}
		s.buf = append(s.buf, b[:n]...)
	}
}

func parseKey(b []byte) (key, int) {
	switch b[0] {
	case 3:
		return key{name: "ctrlc"}, 1
	case 4:
		return key{name: "ctrlc"}, 1
	case '\r', '\n':
		return key{name: "enter"}, 1
	case '\t':
		return key{name: "tab"}, 1
	case 127, 8:
		return key{name: "backspace"}, 1
	case 21:
		return key{name: "ctrlu"}, 1
	case 0x1b:
		if len(b) >= 3 && (b[1] == '[' || b[1] == 'O') {
			n := 2
			for n < len(b) && (b[n] < '@' || b[n] > '~') {
				n++
			}
			if n >= len(b) {
				return key{name: "?"}, len(b)
			}
			name, ok := map[byte]string{'A': "up", 'B': "down", 'C': "right", 'D': "left", 'Z': "up"}[b[n]]
			if !ok {
				name = "?"
			}
			return key{name: name}, n + 1
		}
		return key{name: "esc"}, 1
	}
	if b[0] < 32 {
		return key{name: "?"}, 1
	}
	r, n := utf8.DecodeRune(b)
	if r == utf8.RuneError && !utf8.FullRune(b) {
		return key{name: "?"}, len(b)
	}
	return key{text: []rune{r}}, n
}
