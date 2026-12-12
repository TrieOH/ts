// Command ts makes and generates Go backends (ADR-0025).
//
//	ts gen [--spec-only] [dir...]   generate each Backend: the one you're
//	                                in, or every Backend below the current
//	                                folder; or the ones named
//	ts add migration <name>         the next goose migration
//	ts add problem <slug> ...       a problem, or a named error answered by
//	                                a shared one (--shared)
//	ts add feature <name>           a feature with no routes yet
//	ts add route <feature> <METHOD> <path> ...
//	                                an operation, its Operations stub and
//	                                the handler
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TrieOH/ts/internal/gluegen"
	"github.com/TrieOH/ts/internal/scaffold"

	"github.com/TrieOH/ts/internal/gen"
	"github.com/TrieOH/ts/internal/layout"
)

const usage = `usage: ts <command> [args]

commands:
  gen [--spec-only] [dir...]
      generate each Backend: the one you're in, or every Backend below the
      current folder; or the ones named. --spec-only writes only the bundled
      spec and the problems package (what the TypeScript clients need).
  add migration <name>
      write the Backend's next goose migration, db/migrations/NNN_<name>.sql.
  add problem <slug> --status N --detail TEXT [--title T] [--description D]
                     [--error ErrX] [--constraint c]... [--feature f]
      declare a problem in problems.yml, or in the feature's spec.yml.
  add problem <slug> --shared --error ErrX --detail TEXT [--constraint c]...
      answer a named error with the shared problem <slug> (x-shared-errors).
  add feature <name>
      write a feature with no routes yet: spec.yml, operations.go and a test,
      models/<name>.go, and with db its repo, port and queries; with problems
      too, its not-found error. Its first route wires it into Build.
  add route <feature> <METHOD> <path> [--op name] [--body Schema] [--response Schema]
      declare the operation in the feature's spec.yml, then gen; an operation
      with no Operations method gets a stub that fails until written, and
      the next gen writes its handler. --body and --response name component
      schemas; with no --response it answers 204. A feature's first route
      also passes the feature to newServer in Build.

add runs in the Backend you're in.`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "gen":
		err = runGen(context.Background(), os.Args[2:])
	case "add":
		err = runAdd(os.Args[2:])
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

func runAdd(args []string) error {
	if len(args) == 0 {
		return errors.New("add: name what to add (migration, problem, feature, route); see ts help")
	}
	root, err := layout.FindRoot(".")
	if err != nil {
		return err
	}
	switch args[0] {
	case "migration":
		if len(args) != 2 {
			return errors.New("usage: ts add migration <name>")
		}
		path, err := scaffold.Migration(root, args[1])
		if err != nil {
			return err
		}
		fmt.Println("wrote", rel(root, path))
		return nil
	case "problem":
		return addProblem(root, args[1:])
	case "route":
		return addRoute(root, args[1:])
	case "feature":
		return addFeature(root, args[1:])
	default:
		return fmt.Errorf("add: unknown kind %q (migration, problem, feature, route)", args[0])
	}
}

func addProblem(root string, args []string) error {
	var p scaffold.Problem
	fs := flag.NewFlagSet("ts add problem", flag.ContinueOnError)
	fs.IntVar(&p.Status, "status", 0, "the problem's HTTP status, 4xx or 5xx")
	fs.StringVar(&p.Title, "title", "", "the problem's title (default: the slug in title case)")
	fs.StringVar(&p.Description, "description", "", "what the problem means, for its docs (default: the title as a sentence)")
	fs.StringVar(&p.Error, "error", "", "the named error (default: Err + the problem's name)")
	fs.StringVar(&p.Detail, "detail", "", "the error's text, what clients read: lowercase, no final punctuation")
	fs.StringVar(&p.Feature, "feature", "", "declare it in this feature's spec.yml instead of problems.yml")
	fs.BoolVar(&p.Shared, "shared", false, "answer --error with the shared problem <slug> instead of declaring one")
	fs.Func("constraint", "a database constraint whose violation surfaces as the error (repeatable)", func(c string) error {
		p.Constraints = append(p.Constraints, c)
		return nil
	})
	positional, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(positional) != 1 {
		return errors.New("usage: ts add problem <slug> [flags]; see ts help")
	}
	p.Slug = positional[0]
	path, err := scaffold.AddProblem(root, p)
	if err != nil {
		return err
	}
	fmt.Println("wrote", rel(root, path))
	return nil
}

func addRoute(root string, args []string) error {
	var r scaffold.Route
	fs := flag.NewFlagSet("ts add route", flag.ContinueOnError)
	fs.StringVar(&r.Op, "op", "", "the operationId (default: from the method and the path)")
	fs.StringVar(&r.Body, "body", "", "the request body's schema, a component name")
	fs.StringVar(&r.Response, "response", "", "the success response's schema, a component name (default: none, a 204)")
	positional, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(positional) != 3 {
		return errors.New("usage: ts add route <feature> <METHOD> <path> [flags]; see ts help")
	}
	r.Feature, r.Method, r.Path = positional[0], positional[1], positional[2]
	op, err := scaffold.AddRoute(root, r)
	if err != nil {
		return err
	}
	fmt.Printf("wrote %s to %s\n", op, rel(root, filepath.Join(root, layout.FeaturesDir, r.Feature, layout.FeatureSpec)))
	ctx := context.Background()
	err = gen.Prepare(ctx, root)
	if err != nil {
		return err
	}
	stubs, err := gluegen.Stub(root)
	if err != nil {
		return err
	}
	for _, s := range stubs {
		fmt.Println("stubbed", s)
	}
	// Again, for the stubs' handlers and a new feature's newServer parameter.
	err = gen.Prepare(ctx, root)
	if err != nil {
		return err
	}
	err = wire(root)
	if err != nil {
		return err
	}
	return gen.Backend(ctx, root)
}

func addFeature(root string, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: ts add feature <name>")
	}
	files, err := scaffold.AddFeature(root, args[0])
	if err != nil {
		return err
	}
	slices.Sort(files)
	for _, f := range files {
		fmt.Println("wrote", f)
	}
	err = gen.Backend(context.Background(), root)
	if err != nil {
		return err
	}
	fmt.Printf("next: ts add route %s <METHOD> <path>\n", args[0])
	return nil
}

// wire passes new features to newServer in Build, or prints the lines.
func wire(root string) error {
	wired, err := scaffold.Wire(root)
	if errors.Is(err, scaffold.ErrWireByHand) {
		fmt.Fprintln(os.Stderr, err)
		return nil
	}
	if err != nil {
		return err
	}
	for _, f := range wired {
		fmt.Println("wired", f, "into newServer")
	}
	return nil
}

// parseInterspersed parses flags wherever they sit among the positional
// arguments, which it returns.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		err := fs.Parse(args)
		if err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return positional, nil
		}
		positional = append(positional, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func rel(root, path string) string {
	r, err := filepath.Rel(root, path)
	if err != nil {
		return path
	}
	return r
}
