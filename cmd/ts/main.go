// Command ts makes and generates Go backends (ADR-0025).
//
//	ts gen [--spec-only] [dir...]   generate each Backend: the one you're
//	                                in, or every Backend below the current
//	                                folder; or the ones named
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/TrieOH/ts/internal/gen"
	"github.com/TrieOH/ts/internal/layout"
)

const usage = `usage: ts <command> [args]

commands:
  gen [--spec-only] [dir...]
      generate each Backend: the one you're in, or every Backend below the
      current folder; or the ones named. --spec-only writes only the bundled
      spec and the problems package (what the TypeScript clients need).`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "gen":
		err = runGen(context.Background(), os.Args[2:])
	case "help", "-h", "--help":
		fmt.Println(usage)
		return
	default:
		fmt.Fprintf(os.Stderr, "ts: unknown command %q\n\n%s\n", os.Args[1], usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "ts:", err)
		os.Exit(1)
	}
}

func runGen(ctx context.Context, args []string) error {
	specOnly := false
	dirs := make([]string, 0, len(args))
	for _, a := range args {
		switch {
		case a == "--spec-only":
			specOnly = true
		case strings.HasPrefix(a, "-"):
			return fmt.Errorf("gen: unknown flag %q\n\n%s", a, usage)
		default:
			dirs = append(dirs, a)
		}
	}
	roots, err := backends(dirs)
	if err != nil {
		return err
	}
	for _, root := range roots {
		fmt.Println("==>", root)
		if specOnly {
			err = gen.Spec(root)
		} else {
			err = gen.Backend(ctx, root)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", root, err)
		}
	}
	return nil
}

// backends resolves gen's arguments to Backend roots: each named folder's
// Backend; with none, the Backend around the current folder, or every
// Backend below it.
func backends(dirs []string) ([]string, error) {
	if len(dirs) > 0 {
		roots := make([]string, 0, len(dirs))
		for _, d := range dirs {
			root, err := layout.FindRoot(d)
			if err != nil {
				return nil, err
			}
			roots = append(roots, root)
		}
		return roots, nil
	}
	root, err := layout.FindRoot(".")
	if err == nil {
		return []string{root}, nil
	}
	roots, walkErr := layout.FindBackends(".")
	if walkErr != nil {
		return nil, walkErr
	}
	if len(roots) == 0 {
		return nil, errors.New("no Backend here: no " + layout.SpecFile + " in this folder, above it or below it")
	}
	return roots, nil
}
