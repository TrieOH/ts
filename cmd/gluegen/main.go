// Command gluegen runs the gluegen step on its own, from inside a Backend,
// for tools/go/generate.sh until it is replaced by ts gen. -compare and
// -prune are the maintenance modes (see package gluegen).
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/TrieOH/ts/internal/gluegen"
	"github.com/TrieOH/ts/internal/layout"
)

func main() {
	compare := flag.Bool("compare", false, "derive the hand-written handlers too and report which ones the generator reproduces")
	prune := flag.Bool("prune", false, "delete the hand-written handlers the generator reproduces exactly, then generate")
	flag.Parse()
	err := run(*compare, *prune)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gluegen:", err)
		os.Exit(1)
	}
}

func run(compare, prune bool) error {
	root, err := layout.FindRoot(".")
	if err != nil {
		return err
	}
	if prune {
		n, err := gluegen.Prune(root)
		if err != nil {
			return err
		}
		fmt.Printf("gluegen: pruned %d hand-written handlers\n", n)
	}
	return gluegen.Run(root, compare)
}
