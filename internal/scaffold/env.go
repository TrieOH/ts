package scaffold

import (
	"regexp"
	"strings"
)

// envLine is an .example.env assignment with a trailing comment.
var envLine = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*=\S*)\s+(#.*)$`)

// blankEnvLine is one with no value. Compose would read the comment as the
// value, so alignEnv moves it to the line above.
var blankEnvLine = regexp.MustCompile(`(?m)^([A-Za-z_][A-Za-z0-9_]*=)[ \t]+(#.*)$`)

// envColumn is the widest assignment whose comment lines up with the
// others; a longer one keeps a single space before its comment, so one
// long value doesn't push every comment of its block to the right.
const envColumn = 36

// alignEnv lines up the comments of each block of .example.env (lines
// between blank lines) after rendering, whatever the values' lengths.
func alignEnv(src string) string {
	src = blankEnvLine.ReplaceAllString(src, "$2\n$1")
	lines := strings.Split(src, "\n")
	for start := 0; start < len(lines); {
		end := start
		for end < len(lines) && strings.TrimSpace(lines[end]) != "" {
			end++
		}
		width := 0
		for _, l := range lines[start:end] {
			if m := envLine.FindStringSubmatch(l); m != nil && len(m[1]) <= envColumn {
				width = max(width, len(m[1]))
			}
		}
		for i := start; i < end; i++ {
			m := envLine.FindStringSubmatch(lines[i])
			if m == nil {
				continue
			}
			pad := 1
			if len(m[1]) <= envColumn {
				pad = width - len(m[1]) + 1
			}
			lines[i] = m[1] + strings.Repeat(" ", pad) + m[2]
		}
		start = end + 1
	}
	return strings.Join(lines, "\n")
}
