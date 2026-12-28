package main

import (
	"fmt"
	"strings"

	"github.com/TrieOH/ts/internal/gluegen"
	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/prompt"
)

// cacheCmd is ts cache: everything the backends keep, for how long, and what
// drops it.
func cacheCmd(args []string) error {
	roots, err := backends(args)
	if err != nil {
		return err
	}
	for _, root := range roots {
		kept, err := gluegen.ReadCached(root)
		if err != nil {
			return err
		}
		if len(kept) == 0 {
			continue
		}
		fmt.Println(prompt.Bold(layout.Name(root)))
		for _, c := range kept {
			name := c.Name
			if name == "" {
				name = "(no name: it only expires)"
			}
			fmt.Println("  " + name)
			fmt.Println("    kept by     " + orCode(c.Holds))
			if c.Name != "" {
				fmt.Println("    dropped by  " + orCode(c.Drops))
			}
		}
	}
	return nil
}

func orCode(list []string) string {
	if len(list) == 0 {
		return prompt.Dim("an operation, in its code")
	}
	return strings.Join(list, ", ")
}
