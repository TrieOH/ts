// Package gluegen writes the HTTP handlers that only translate: for every
// operation a feature's spec.yml declares, it writes the strict handler
// that unpacks the request, calls the feature's Operations method of the
// same name and wraps the result in the operation's success response, into
// gen/server/handlers_<feature>.gen.go.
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
// ts gen runs it after oapi-codegen and before strictmount (Run). Compare
// also derives every hand-written handler and reports which ones it
// reproduces; Prune deletes the ones it reproduces exactly.
package gluegen

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/queries"
)

// Prune deletes the hand-written handlers of the Backend at root that the
// generator reproduces exactly, and reports how many.
func Prune(root string) (int, error) { return pruneHandlers(root) }

// Run writes the handlers of every feature of the Backend at root. With
// compare it also derives every hand-written handler and reports which ones
// it reproduces.
func Run(root string, compare bool) error { return run(root, compare) }

func run(dir string, compare bool) error {
	feats, w, err := read(dir)
	if err != nil {
		return err
	}
	err = removeStale(dir)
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
			name := goName(op.id)
			if fp.handWritten[name] != nil {
				if len(op.tags)+len(op.purges) > 0 {
					return fmt.Errorf("%s.%s: x-cache-tags and x-cache-purge only work on a generated handler, and this one is hand-written", f.name, name)
				}
				kept++
				if compare {
					w.compare(fp, op)
				}
				continue
			}
			h, err := w.derive(fp, op, name, false)
			if errors.Is(err, errTag) {
				return fmt.Errorf("%s.%s: %w", f.name, name, err)
			}
			if err != nil {
				missing = append(missing, fmt.Sprintf("%s.%s: %v", f.name, name, err))
				continue
			}
			gens = append(gens, h)
		}
		if len(gens) == 0 && len(fp.handWritten) > 0 {
			continue
		}
		src, err := w.render(fp, gens)
		if err != nil {
			return fmt.Errorf("%s: %w", f.name, err)
		}
		err = os.WriteFile(filepath.Join(dir, layout.HandlersFile(f.name)), src, 0o644) //nolint:gosec // generated Go source, readable like the rest of the tree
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

// read loads the features, once the cache names they use are written.
func read(dir string) ([]feat, *world, error) {
	feats, err := readFeatures(dir)
	if err != nil {
		return nil, nil, err
	}
	qs, err := queries.Read(dir)
	if err != nil {
		return nil, nil, err
	}
	err = writeNames(dir, feats, qs)
	if err != nil {
		return nil, nil, err
	}
	w, err := load(dir)
	if err != nil {
		return nil, nil, err
	}
	return feats, w, w.checkNames(feats, qs)
}

// removeStale deletes the last run's handlers, some of a feature that may be
// gone, and makes sure the folder is there.
func removeStale(dir string) error {
	old, err := filepath.Glob(filepath.Join(dir, layout.HandlersFile("*")))
	if err != nil {
		return err
	}
	for _, f := range old {
		err := os.Remove(f)
		if err != nil {
			return err
		}
	}
	return os.MkdirAll(filepath.Join(dir, layout.ServerDir), 0o750)
}
