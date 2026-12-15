package prompt

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func devNull(t *testing.T) *os.File {
	t.Helper()
	f, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func TestParseKey(t *testing.T) {
	for in, want := range map[string]string{
		"\r": "enter", "\x03": "ctrlc", "\t": "tab", "\x7f": "backspace", "\x1b": "esc",
		"\x1b[A": "up", "\x1b[B": "down", "\x1b[D": "left", "\x1bOA": "up", "\x1b[3~": "?",
	} {
		k, n := parseKey([]byte(in))
		if k.name != want || n != len(in) {
			t.Errorf("parseKey(%q) = %q, %d; want %q, %d", in, k.name, n, want, len(in))
		}
	}
	k, n := parseKey([]byte("é rest"))
	if string(k.text) != "é" || n != 2 {
		t.Errorf("parseKey(é) = %q, %d", string(k.text), n)
	}
}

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
	if err := Auto(flow, a); err != nil {
		t.Fatal(err)
	}
	if a.Str("kind") != "widget" || a.Str("note") != "shop!" || len(a.List("parts")) != 0 || !a.Bool("go") {
		t.Errorf("answers: %+v", a.v)
	}
	if err := Auto(flow, NewAnswers(nil)); err == nil || !strings.Contains(err.Error(), "missing name") {
		t.Errorf("no name: %v", err)
	}
	if err := Auto(flow, NewAnswers(map[string]any{"name": "Shop"})); err == nil || !strings.Contains(err.Error(), "lowercase") {
		t.Errorf("a bad name: %v", err)
	}
	if err := Auto(flow, NewAnswers(map[string]any{"name": "shop", "kind": "doohickey"})); err == nil || !strings.Contains(err.Error(), "isn't one of: widget, gadget") {
		t.Errorf("an unknown kind: %v", err)
	}
}

// keys feeds a wizard the keys, as the terminal would.
func keys(t *testing.T, a *Answers, ks ...string) error {
	t.Helper()
	w := &wizard{flow: flow, a: a, s: &screen{out: devNull(t)}}
	if done, err := w.enter(1); done || err != nil {
		return err
	}
	for _, k := range ks {
		key, _ := parseKey([]byte(k))
		done, err := w.handle(key)
		if done || err != nil {
			return err
		}
	}
	t.Fatalf("the keys ran out at %s", w.st.ID)
	return nil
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

	if err := keys(t, NewAnswers(nil), "a", "\x03"); !errors.Is(err, ErrCancelled) {
		t.Errorf("Ctrl+C: %v", err)
	}
	if err := keys(t, NewAnswers(nil), "a", "\r", "\x1b[B", "\r", "\r", "n", "\r"); !errors.Is(err, ErrCancelled) {
		t.Errorf("no: %v", err)
	}
}
