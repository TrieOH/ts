// Package prompt asks questions in a terminal the way create-vite does: one
// line per answered question, arrow keys, space to toggle, Esc to go back,
// Ctrl+C to cancel. It also runs the slow steps behind a spinner.
package prompt

import (
	"os"
	"regexp"
	"unicode/utf8"

	"golang.org/x/term"
)

// Colors are off when NO_COLOR is set or the output isn't a terminal.
var color = os.Getenv("NO_COLOR") == "" && term.IsTerminal(int(os.Stderr.Fd()))

func paint(code, s string) string {
	if !color || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

// Orange is TrieOH's accent: the active question and the selected item.
func Orange(s string) string { return paint("38;5;208", s) }

// Underline is Orange underlined, for the item under the cursor.
func underline(s string) string { return paint("4;38;5;208", s) }

// Green marks what's done.
func Green(s string) string { return paint("32", s) }

// Red marks errors.
func Red(s string) string { return paint("31", s) }

// Yellow marks a file that changes.
func Yellow(s string) string { return paint("33", s) }

// Dim is for hints and defaults.
func Dim(s string) string { return paint("2", s) }

// Bold is for question labels.
func Bold(s string) string { return paint("1", s) }

var ansi = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

// width is how many columns s takes, without its escapes.
func width(s string) int { return utf8.RuneCountInString(ansi.ReplaceAllString(s, "")) }

// IsTerminal reports whether ts can ask: stdin and stderr are terminals.
func IsTerminal() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd()))
}
