// Command gluegen writes the HTTP handlers that only translate: for every
// operation a feature's spec.yml declares, it writes the strict handler
// that unpacks the request, calls the feature's Operations method of the
// same name and wraps the result in the operation's success response, into
// internal/features/<feature>/handlers.gen.go.
//
// A handler is generated only when every step is exact: each request input
// lands in exactly one argument (matched by name and type), nothing in the
// request goes unused and the result converts to the one 2xx response. A
// 204 next to one 2xx with a body is answered when the result is a nil
// pointer. Anything else (headers, cookies, several success responses, logic in the
// handler) stays hand-written in the feature's handlers.go; a hand-written
// handler always wins. An operation with neither is listed with the
// reason, and the build fails until it has one, because the server must
// implement every route.
//
// It runs after oapi-codegen and before strictmount, from the Backend's
// directory:
//
//	go run tools/gluegen          write handlers.gen.go
//	go run tools/gluegen -compare also derive every hand-written handler
//	                              and report which ones it reproduces
//	go run tools/gluegen -prune   delete the hand-written handlers it
//	                              reproduces exactly, then write the rest
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/TrieOH/ts/internal/layout"
)

func main() {
	compare := flag.Bool("compare", false, "derive the hand-written handlers too and report which ones the generator reproduces")
	prune := flag.Bool("prune", false, "delete the hand-written handlers the generator reproduces exactly, then generate")
	flag.Parse()

	root, err := layout.FindRoot(".")
	if err != nil {
		fmt.Fprintln(os.Stderr, "gluegen:", err)
		os.Exit(1)
	}
	if *prune {
		n, err := pruneHandlers(root)
		if err != nil {
			fmt.Fprintln(os.Stderr, "gluegen:", err)
			os.Exit(1)
		}
		fmt.Printf("gluegen: pruned %d hand-written handlers\n", n)
	}
	err = run(root, *compare)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gluegen:", err)
		os.Exit(1)
	}
}

func run(dir string, compare bool) error {
	feats, err := readFeatures(filepath.Join(dir, layout.FeaturesDir))
	if err != nil {
		return err
	}
	// Stale output would count as hand-written; start from none.
	for _, f := range feats {
		err := os.Remove(filepath.Join(f.dir, genFile))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	w, err := load(dir)
	if err != nil {
		return err
	}

	var missing []string
	written, kept := 0, 0
	for _, f := range feats {
		if len(f.ops) == 0 {
			continue
		}
		fp, err := w.feature(f)
		if err != nil {
			return err
		}
		var gens []*handler
		for _, op := range f.ops {
			name := goName(op)
			if fp.handWritten[name] != nil {
				kept++
				if compare {
					w.compare(fp, name)
				}
				continue
			}
			h, err := w.derive(fp, name, name)
			if err != nil {
				missing = append(missing, fmt.Sprintf("%s.%s: %v", f.name, name, err))
				continue
			}
			gens = append(gens, h)
		}
		if len(gens) == 0 && fp.hasHandlersType {
			continue
		}
		src, err := w.render(fp, gens)
		if err != nil {
			return fmt.Errorf("%s: %w", f.name, err)
		}
		err = os.WriteFile(filepath.Join(f.dir, genFile), src, 0o600)
		if err != nil {
			return err
		}
		written += len(gens)
	}
	if compare {
		w.report()
	}
	fmt.Printf("gluegen: %d handlers generated, %d hand-written\n", written, kept)
	// Not an error: the operation may not be written yet, and the build
	// already fails until every route has a handler (the server must
	// implement StrictServerInterface). This says why gluegen didn't.
	if len(missing) > 0 {
		sort.Strings(missing)
		fmt.Fprintln(os.Stderr, "gluegen: no handler for these yet (write the operation, or the handler by hand):")
		for _, m := range missing {
			fmt.Fprintln(os.Stderr, "  "+m)
		}
	}
	return nil
}

const genFile = "handlers.gen.go"
