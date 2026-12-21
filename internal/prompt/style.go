// Package prompt asks questions in a terminal the way create-vite does: one
// line per answered question, arrow keys, space to toggle, Esc to go back,
// Ctrl+C to cancel. It also runs the slow steps behind a spinner. The
// questions and the spinner are Bubble Tea programs drawn inline.
package prompt

import (
	"os"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/term"
)

// Colors are off when NO_COLOR is set or the output isn't a terminal.
var color = os.Getenv("NO_COLOR") == "" && term.IsTerminal(os.Stderr.Fd())

// style is s, or no style at all when colors are off.
func style(s lipgloss.Style) lipgloss.Style {
	if !color {
		s = lipgloss.NewStyle()
	}
	return s.TabWidth(lipgloss.NoTabConversion)
}

var (
	orange     = lipgloss.Color("208")
	plainStyle = style(lipgloss.NewStyle())
	dimStyle   = style(lipgloss.NewStyle().Faint(true))
	boldStyle  = style(lipgloss.NewStyle().Bold(true))
	orangeSty  = style(lipgloss.NewStyle().Foreground(orange))
	underSty   = style(lipgloss.NewStyle().Foreground(orange).Underline(true))
	greenSty   = style(lipgloss.NewStyle().Foreground(lipgloss.Green))
	redSty     = style(lipgloss.NewStyle().Foreground(lipgloss.Red))
	yellowSty  = style(lipgloss.NewStyle().Foreground(lipgloss.Yellow))
)

// Orange is TrieOH's accent: the active question and the selected item.
func Orange(s string) string { return orangeSty.Render(s) }

// underline is Orange underlined, for the item under the cursor.
func underline(s string) string { return underSty.Render(s) }

// Green marks what's done.
func Green(s string) string { return greenSty.Render(s) }

// Red marks errors.
func Red(s string) string { return redSty.Render(s) }

// Yellow marks a file that changes.
func Yellow(s string) string { return yellowSty.Render(s) }

// Dim is for hints and defaults.
func Dim(s string) string { return dimStyle.Render(s) }

// Bold is for question labels.
func Bold(s string) string { return boldStyle.Render(s) }

// IsTerminal reports whether ts can ask: stdin and stderr are terminals and
// TERM is not dumb.
func IsTerminal() bool {
	if os.Getenv("TERM") == "dumb" {
		return false
	}
	return isTTY(int(os.Stdin.Fd())) && isTTY(int(os.Stderr.Fd()))
}
