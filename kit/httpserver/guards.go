package httpserver

import (
	"fmt"
	"net/http"

	"github.com/TrieOH/ts/kit/openapispec"
)

// Guard is a middleware a Backend adds to its operations' auth chains, by
// operationId as the spec writes it.
type Guard struct {
	Name string // for the boot error
	With func(http.Handler) http.Handler
	// Only are the operations it guards; Except the ones it leaves alone.
	// With neither, it guards all of them.
	Only, Except []string
	// Before puts it ahead of the chain so far, so it runs before
	// authentication. Otherwise it runs after.
	Before bool
}

// AddGuards adds guards to chains, in order: a later one runs outside an
// earlier one when it's Before, and inside it when it isn't. An operationId
// the spec doesn't have is an error, so renaming an operation fails the boot
// instead of leaving it unguarded.
func AddGuards(chains map[string][]func(http.Handler) http.Handler, guards ...Guard) error {
	for _, g := range guards {
		if len(g.Only) > 0 && len(g.Except) > 0 {
			return fmt.Errorf("%s: Only and Except don't go together", g.Name)
		}
		listed := map[string]bool{}
		for _, id := range append(g.Only, g.Except...) {
			id = openapispec.GeneratedID(id)
			if _, ok := chains[id]; !ok {
				return fmt.Errorf("%s: operation %q not found in the spec", g.Name, id)
			}
			listed[id] = true
		}
		for id, chain := range chains {
			switch {
			case listed[id] != (len(g.Only) > 0):
			case g.Before:
				chains[id] = append([]func(http.Handler) http.Handler{g.With}, chain...)
			default:
				chains[id] = append(chain, g.With)
			}
		}
	}
	return nil
}
