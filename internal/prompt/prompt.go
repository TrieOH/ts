package prompt

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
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
