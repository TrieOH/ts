// Command strictmount runs the strictmount step on its own, from inside a
// Backend, for tools/go/generate.sh until it is replaced by ts gen.
//
//	strictmount <mount output> <server output>
package main

import (
	"fmt"
	"os"

	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/strictmount"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: strictmount <mount output> <server output>")
		os.Exit(2)
	}
	root, err := layout.FindRoot(".")
	if err == nil {
		err = strictmount.Run(root, os.Args[1], os.Args[2])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "strictmount:", err)
		os.Exit(1)
	}
}
