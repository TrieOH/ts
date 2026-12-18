package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/TrieOH/ts/internal/edits"
	"github.com/TrieOH/ts/internal/prompt"
)

// confirmEdits shows the edits ts proposes to files the user wrote, as a
// diff, and writes them only on a yes (or with -y). It reports whether it
// wrote them.
func confirmEdits(files []edits.File, yes bool) (bool, error) {
	if len(files) == 0 {
		return false, nil
	}
	cwd, _ := os.Getwd()
	diff := edits.Diff(cwd, files)
	if yes {
		fmt.Fprint(os.Stderr, colorDiff(diff))
		return true, edits.Apply(files)
	}
	if !prompt.IsTerminal() {
		fmt.Fprint(os.Stderr, colorDiff(diff))
		return false, errors.New("no terminal to ask in; pass -y to apply these changes")
	}
	step := prompt.Step{ID: "apply", Kind: prompt.Confirm, Label: "Apply these changes?", Preview: func(*prompt.Answers) []string {
		return strings.Split(strings.TrimRight(colorDiff(diff), "\n"), "\n")
	}}
	err := prompt.Run(func(*prompt.Answers) []prompt.Step { return []prompt.Step{step} }, prompt.NewAnswers(nil))
	if errors.Is(err, prompt.ErrCancelled) {
		fmt.Fprintln(os.Stderr, prompt.Dim("Left the files as they were."))
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, edits.Apply(files)
}

// colorDiff paints a unified diff's added and removed lines.
func colorDiff(diff string) string {
	lines := strings.Split(diff, "\n")
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "+++"), strings.HasPrefix(l, "---"):
			lines[i] = prompt.Bold(l)
		case strings.HasPrefix(l, "+"):
			lines[i] = prompt.Green(l)
		case strings.HasPrefix(l, "-"):
			lines[i] = prompt.Red(l)
		case strings.HasPrefix(l, "@@"):
			lines[i] = prompt.Dim(l)
		}
	}
	return strings.Join(lines, "\n")
}
