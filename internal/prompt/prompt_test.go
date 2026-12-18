package prompt

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// flow asks a name, a kind, and for a widget its parts, like ts does.
func flow(a *Answers) []Step {
	s := []Step{
		{ID: "name", Label: "Name", Kind: Text, Validate: func(v string, _ *Answers) string {
			if strings.ToLower(v) != v {
				return "lowercase"
			}
			return ""
		}},
		{ID: "kind", Label: "Kind", Kind: Select, Options: func(*Answers) []Option {
			return []Option{{Value: "widget", Label: "widget"}, {Value: "gadget", Label: "gadget"}}
		}},
	}
	if a.Str("kind") == "widget" {
		s = append(s, Step{ID: "parts", Label: "Parts", Kind: Multi, Options: func(*Answers) []Option {
			return []Option{{Value: "a", Label: "a"}, {Value: "b", Label: "b"}}
		}})
	}
	return append(s, Step{ID: "note", Label: "Note", Kind: Text, Optional: true, Default: func(a *Answers) any { return a.Str("name") + "!" }},
		Step{ID: "go", Label: "Go?", Kind: Confirm})
}

func TestAuto(t *testing.T) {
	a := NewAnswers(map[string]any{"name": "shop"})
	err := Auto(flow, a)
	if err != nil {
		t.Fatal(err)
	}
	if a.Str("kind") != "widget" || a.Str("note") != "shop!" || len(a.List("parts")) != 0 || !a.Bool("go") {
		t.Errorf("answers: %+v", a.v)
	}
	err = Auto(flow, NewAnswers(nil))
	if err == nil || !strings.Contains(err.Error(), "missing name") {
		t.Errorf("no name: %v", err)
	}
	err = Auto(flow, NewAnswers(map[string]any{"name": "Shop"}))
	if err == nil || !strings.Contains(err.Error(), "lowercase") {
		t.Errorf("a bad name: %v", err)
	}
	err = Auto(flow, NewAnswers(map[string]any{"name": "shop", "kind": "doohickey"}))
	if err == nil || !strings.Contains(err.Error(), "isn't one of: widget, gadget") {
		t.Errorf("an unknown kind: %v", err)
	}
}

// msg turns a key, written as the terminal sends it, into what Bubble Tea
// delivers.
func msg(k string) tea.Msg {
	switch k {
	case "\r":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "\x1b":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "\x03":
		return tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	case "\t":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "\x7f":
		return tea.KeyPressMsg{Code: tea.KeyBackspace}
	case "\x1b[A":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "\x1b[B":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "\x1b[D":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "\x1b[H":
		return tea.KeyPressMsg{Code: tea.KeyHome}
	case "\x1b[6~":
		return tea.KeyPressMsg{Code: tea.KeyPgDown}
	case " ":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	}
	if p, ok := strings.CutPrefix(k, "paste:"); ok {
		return tea.PasteMsg{Content: p}
	}
	r := []rune(k)[0]
	return tea.KeyPressMsg{Code: r, Text: k}
}

// drive feeds a wizard on fl the keys and returns it once it's over.
func drive(t *testing.T, fl Flow, a *Answers, ks ...string) *wizard {
	t.Helper()
	w := newWizard(fl, a)
	for _, k := range ks {
		if w.quit {
			break
		}
		m, _ := w.Update(msg(k))
		w = m.(*wizard)
	}
	if !w.quit {
		t.Fatalf("the keys ran out at %s", w.st.ID)
	}
	return w
}

// keys feeds the test flow the keys, as the terminal would.
func keys(t *testing.T, a *Answers, ks ...string) error {
	t.Helper()
	return drive(t, flow, a, ks...).err
}

func TestWizard(t *testing.T) {
	a := NewAnswers(nil)
	err := keys(t, a, "s", "h", "o", "p", "\r", "\r", " ", "\x1b[B", " ", "\x1b[A", " ", "\r", "\r", "\r")
	if err != nil {
		t.Fatal(err)
	}
	if a.Str("name") != "shop" || a.Str("kind") != "widget" || strings.Join(a.List("parts"), ",") != "b" || a.Str("note") != "shop!" {
		t.Errorf("answers: %+v", a.v)
	}

	// Back, a refused answer, and the default recomputed on the way.
	a = NewAnswers(nil)
	err = keys(t, a, "x", "\r", "\x1b[B", "\r", "\x1b", "\x1b", "\x7f", "Y", "\r", "\x7f", "y", "\r", "\r", "\r", "\r")
	if err != nil {
		t.Fatal(err)
	}
	if a.Str("name") != "y" || a.Str("kind") != "gadget" || a.Str("note") != "y!" {
		t.Errorf("answers: %+v", a.v)
	}

	err = keys(t, NewAnswers(nil), "a", "\x03")
	if !errors.Is(err, ErrCancelled) {
		t.Errorf("Ctrl+C: %v", err)
	}
	err = keys(t, NewAnswers(nil), "a", "\r", "\x1b[B", "\r", "\r", "n", "\r")
	if !errors.Is(err, ErrCancelled) {
		t.Errorf("no: %v", err)
	}
}

func TestWizardEditing(t *testing.T) {
	// A pasted newline doesn't submit; ← and Home edit instead of going back.
	a := NewAnswers(nil)
	err := keys(t, a, "paste:sh\nop", "\x1b[D", "\x1b[D", "\x1b[H", "x", "\x7f", "\r", "\r", "\r", "\r", "\r")
	if err != nil {
		t.Fatal(err)
	}
	if a.Str("name") != "sh op" {
		t.Errorf("name %q", a.Str("name"))
	}

	// ← on an empty text answer goes back, as Esc does.
	a = NewAnswers(nil)
	err = keys(t, a, "a", "\r", "\x1b[B", "\r", "\x1b[D", "\x1b[D", "\t", "b", "\r", "\r", "\r", "\r")
	if err != nil {
		t.Fatal(err)
	}
	if a.Str("name") != "ab" || a.Str("kind") != "gadget" {
		t.Errorf("answers: %+v", a.v)
	}
}

func TestWizardFinalLines(t *testing.T) {
	w := drive(t, flow, NewAnswers(nil), "s", "\r", "\x1b[B", "\r", "\r", "\r")
	if w.err != nil {
		t.Fatal(err(w))
	}
	for _, want := range []string{"Name", "s", "Kind", "gadget", "Note", "s!", "Go?", "yes"} {
		if !strings.Contains(w.final, want) {
			t.Errorf("final lines miss %q:\n%s", want, w.final)
		}
	}
	if w.View().Content != "" {
		t.Error("the program should draw nothing once it's over")
	}

	w = drive(t, flow, NewAnswers(nil), "s", "\x03")
	if !errors.Is(w.err, ErrCancelled) || !strings.Contains(w.final, "Cancelled. Nothing was written.") {
		t.Errorf("Ctrl+C: %v\n%s", w.err, w.final)
	}
}

func err(w *wizard) error { return w.err }

func TestConfirmPreviewScrolls(t *testing.T) {
	preview := make([]string, 100)
	for i := range preview {
		preview[i] = fmt.Sprintf("+line %d", i)
	}
	fl := func(*Answers) []Step {
		return []Step{{ID: "apply", Label: "Apply?", Kind: Confirm, Preview: func(*Answers) []string { return preview }}}
	}
	w := newWizard(fl, NewAnswers(nil))
	m, _ := w.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
	w = m.(*wizard)
	if w.vp.Height() != 17 || !w.scrolls() {
		t.Fatalf("the preview should fit the terminal: height %d", w.vp.Height())
	}
	v := w.View().Content
	if strings.Contains(v, "+line 50") || !strings.Contains(v, "scroll") {
		t.Errorf("first screen:\n%s", v)
	}
	for _, k := range []string{"\x1b[6~", "\x1b[6~", "\x1b[6~"} {
		m, _ = w.Update(msg(k))
		w = m.(*wizard)
	}
	if !strings.Contains(w.View().Content, "+line 60") {
		t.Error("pgdn didn't scroll")
	}
	// ↓ scrolls a long preview instead of flipping the answer.
	m, _ = w.Update(msg("\x1b[B"))
	w = m.(*wizard)
	if !w.yes {
		t.Error("↓ flipped the answer")
	}
	m, _ = w.Update(msg("n"))
	m, _ = m.Update(msg("\r"))
	w = m.(*wizard)
	if !errors.Is(w.err, ErrCancelled) || strings.Contains(w.final, "+line") {
		t.Errorf("no: %v\n%s", w.err, w.final)
	}
}
