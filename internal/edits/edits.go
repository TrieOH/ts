// Package edits is a change ts proposes to files the user wrote: it shows
// them as a unified diff before writing anything, so ts clean and
// ts gen --fix never edit user code without a confirmation.
package edits

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// File is one file's proposed change.
type File struct {
	Path     string // absolute
	Old, New []byte
}

// Apply writes every change, creating files (and parent directories) that
// don't exist yet.
func Apply(files []File) error {
	for _, f := range files {
		mode := os.FileMode(0o644)
		info, err := os.Stat(f.Path)
		switch {
		case err == nil:
			mode = info.Mode().Perm()
		case errors.Is(err, os.ErrNotExist):
			err = os.MkdirAll(filepath.Dir(f.Path), 0o750)
			if err != nil {
				return err
			}
		default:
			return err
		}
		err = os.WriteFile(f.Path, f.New, mode)
		if err != nil {
			return err
		}
	}
	return nil
}

// Diff is the unified diff of every change, paths relative to base.
func Diff(base string, files []File) string {
	var b strings.Builder
	for _, f := range files {
		name := f.Path
		r, err := filepath.Rel(base, f.Path)
		if err == nil && !strings.HasPrefix(r, "..") {
			name = r
		}
		b.WriteString(Unified("a/"+filepath.ToSlash(name), "b/"+filepath.ToSlash(name), string(f.Old), string(f.New)))
	}
	return b.String()
}

// context is how many unchanged lines a hunk shows around a change.
const context = 3

type op struct {
	kind byte // ' ', '-' or '+'
	line string
}

// Unified is the unified diff from old to next (empty when they're equal).
func Unified(oldName, newName, old, next string) string {
	if old == next {
		return ""
	}
	ops := diffLines(splitLines(old), splitLines(next))
	var b strings.Builder
	fmt.Fprintf(&b, "--- %s\n+++ %s\n", oldName, newName)
	// Group the ops into hunks: each change with up to context lines around.
	for i := 0; i < len(ops); {
		if ops[i].kind == ' ' {
			i++
			continue
		}
		start := max(0, i-context)
		end := i
		for end < len(ops) {
			if ops[end].kind != ' ' {
				end++
				continue
			}
			run := end
			for run < len(ops) && ops[run].kind == ' ' {
				run++
			}
			if run == len(ops) || run-end > 2*context {
				end = min(len(ops), end+context)
				break
			}
			end = run
		}
		oldStart, newStart := 1, 1
		for _, o := range ops[:start] {
			if o.kind != '+' {
				oldStart++
			}
			if o.kind != '-' {
				newStart++
			}
		}
		oldLen, newLen := 0, 0
		for _, o := range ops[start:end] {
			if o.kind != '+' {
				oldLen++
			}
			if o.kind != '-' {
				newLen++
			}
		}
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", oldStart, oldLen, newStart, newLen)
		for _, o := range ops[start:end] {
			b.WriteByte(o.kind)
			b.WriteString(o.line)
			b.WriteByte('\n')
		}
		i = end
	}
	return b.String()
}

func splitLines(s string) []string {
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// diffLines is the edit script from a to b, by longest common subsequence
// (files ts edits are small).
func diffLines(a, b []string) []op {
	n, m := len(a), len(b)
	lcs := make([][]int, n+1)
	for i := range lcs {
		lcs[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var out []op
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case a[i] == b[j]:
			out = append(out, op{' ', a[i]})
			i++
			j++
		case lcs[i+1][j] >= lcs[i][j+1]:
			out = append(out, op{'-', a[i]})
			i++
		default:
			out = append(out, op{'+', b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		out = append(out, op{'-', a[i]})
	}
	for ; j < m; j++ {
		out = append(out, op{'+', b[j]})
	}
	return out
}
