// Command problemgen runs the problemgen step on its own, for
// tools/go/generate.sh until it is replaced by ts gen.
//
//	problemgen <api-spec.yml> <bundled spec out> <problems package file out>
//	problemgen check <api-spec.yml>
package main

import (
	"fmt"
	"os"

	"github.com/TrieOH/ts/internal/problemgen"
)

func main() {
	var err error
	switch {
	case len(os.Args) == 3 && os.Args[1] == "check":
		err = problemgen.Check(os.Args[2])
	case len(os.Args) == 4:
		err = problemgen.Run(os.Args[1], os.Args[2], os.Args[3])
	default:
		fmt.Fprintln(os.Stderr, "usage: problemgen <api-spec.yml> <bundled spec out> <problems package file out>")
		fmt.Fprintln(os.Stderr, "       problemgen check <api-spec.yml>")
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "problemgen:", err)
		os.Exit(1)
	}
}
