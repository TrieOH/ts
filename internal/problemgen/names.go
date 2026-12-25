package problemgen

import (
	"slices"
	"strings"
	"unicode"
)

// oneWord are the names with a capital inside.
var oneWord = [][]string{{"O", "Auth"}, {"Git", "Hub"}}

// Names are what a problem's name already says, so its x-problem only writes
// what differs: APIKeyExpired has the slug api-key-expired, the title API Key
// Expired and the error ErrAPIKeyExpired. With members the error is a type,
// APIKeyExpiredError.
func Names(name string, members bool) (slug, title, goErr string) {
	words := nameWords(name)
	slug = strings.ToLower(strings.Join(words, "-"))
	title = strings.Join(words, " ")
	if members {
		return slug, title, name + "Error"
	}
	return slug, title, "Err" + name
}

// nameWords splits a Go name where a word starts: at a capital after a small
// letter or a digit, and at the last capital of a run (API|Key).
func nameWords(name string) []string {
	var out []string
	runes, start := []rune(name), 0
	for i := 1; i < len(runes); i++ {
		afterRun := unicode.IsUpper(runes[i-1]) && i+1 < len(runes) && unicode.IsLower(runes[i+1])
		if unicode.IsUpper(runes[i]) && (!unicode.IsUpper(runes[i-1]) || afterRun) {
			out = append(out, string(runes[start:i]))
			start = i
		}
	}
	out = append(out, string(runes[start:]))
	for _, w := range oneWord {
		for i := 0; i+1 < len(out); i++ {
			if slices.Equal(out[i:i+2], w) {
				out = slices.Replace(out, i, i+2, w[0]+w[1])
			}
		}
	}
	return out
}
