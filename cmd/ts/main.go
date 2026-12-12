// Command ts makes and generates Go backends (ADR-0025).
//
//	ts new backend <dir> [--part...] a new Backend, with the parts named
//	ts new app <dir> [--part...]     a repo with one Backend
//	ts gen [--spec-only] [dir...]   generate each Backend: the one you're
//	                                in, or every Backend below the current
//	                                folder; or the ones named
//	ts add migration <name>         the next goose migration
//	ts add problem <slug> ...       a problem, or a named error answered by
//	                                a shared one (--shared)
//	ts add feature <name>           a feature with no routes yet
//	ts add <part>                   turn a part on in an existing Backend
//	ts add route <feature> <METHOD> <path> ...
//	                                an operation, its Operations stub and
//	                                the handler
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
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
  new backend <dir> [--module M] [--problems] [--db] [--auth] [--jobs] [--email] [--cloudflare]
      write a Backend at <dir>: the core (a server with /health and /docs)
      and the parts named; with none named, ts asks for each when run in a
      terminal. It joins the go.work above it, which must use the kit, gets
      generated and tidied, and builds right away. With problems, a repo
      without ../problems.yml gets one.
  new app <dir> [--kit K] [--backend B] [--module M] [--problems] [--db] ...
      write a repo at <dir>: a go.work using the kit, a justfile, a README
      and a .gitignore, then its first Backend, api/<B> (default: the
      folder's name), as new backend makes it. Until ts is published the
      kit comes from a checkout: K, or the kit of the go.work around the
      current folder. It becomes a git repo unless it sits inside one.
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
      models/<name>.go, and with db its table's migration, repo, port and
      queries; with problems too, its not-found error. Its first route wires it into Build.
  add problems|db|auth|jobs|email|cloudflare
      turn a part on in an existing Backend: its files, its lines in main.go,
      internal/config, Build, the spec and .example.env, then gen and tidy.
      What it can't place (an unexpected shape, the Worker's config) it
      prints for you to paste.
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
	case "new":
		err = runNew(context.Background(), os.Args[2:])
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
		return errors.New("add: name what to add (migration, problem, feature, route, or a part); see ts help")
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
	case "problems", "db", "auth", "jobs", "email", "cloudflare":
		if len(args) != 1 {
			return fmt.Errorf("usage: ts add %s", args[0])
		}
		return addPart(context.Background(), root, args[0])
	default:
		return fmt.Errorf("add: unknown kind %q (migration, problem, feature, route, or a part: %s)", args[0], strings.Join(scaffold.PartNames, ", "))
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
	err = gen.Backend(ctx, root)
	if err != nil {
		return err
	}
	// The first route brings in oapi-codegen's runtime, as indirect.
	return run(ctx, root, "go", "mod", "tidy")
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
	ctx := context.Background()
	err = gen.Backend(ctx, root)
	if err != nil {
		return err
	}
	// The first feature's sqlc code brings in pgx, as indirect.
	err = run(ctx, root, "go", "mod", "tidy")
	if err != nil {
		return err
	}
	fmt.Printf("next: ts add route %s <METHOD> <path>\n", args[0])
	return nil
}

// addPart turns a part on in the Backend at root, then generates and tidies
// it.
func addPart(ctx context.Context, root, part string) error {
	res, err := scaffold.AddPart(root, part)
	if res != nil {
		for _, f := range res.Wrote {
			fmt.Println("wrote", f)
		}
		for _, f := range res.Edited {
			fmt.Println("edited", f)
		}
	}
	if err != nil {
		return err
	}
	err = gen.Prepare(ctx, root)
	if err != nil {
		return err
	}
	err = run(ctx, root, "go", "mod", "tidy")
	if err != nil {
		return err
	}
	err = gen.Backend(ctx, root)
	if err != nil {
		return err
	}
	if len(res.ByHand) > 0 {
		fmt.Fprintln(os.Stderr, "by hand:")
		for _, h := range res.ByHand {
			fmt.Fprintln(os.Stderr, "  "+strings.ReplaceAll(h, "\n", "\n    "))
		}
	}
	if part == "cloudflare" {
		fmt.Println("next: pnpm install, for the Worker in cloudflare/")
	}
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

func runNew(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "backend" && args[0] != "app" {
		return errors.New("usage: ts new backend|app <dir> [flags]; see ts help")
	}
	what := args[0]
	var parts scaffold.Parts
	var module, kit, backend string
	picked := false
	fs := flag.NewFlagSet("ts new "+what, flag.ContinueOnError)
	fs.StringVar(&module, "module", "", "the Backend's Go module (default: its folder's name)")
	if what == "app" {
		fs.StringVar(&kit, "kit", "", "the ts checkout's kit folder (default: the kit of the go.work around the current folder)")
		fs.StringVar(&backend, "backend", "", "the first Backend's name (default: the app's folder name)")
	}
	for _, name := range scaffold.PartNames {
		fs.BoolFunc(name, "turn the "+name+" part on", func(string) error {
			picked = true
			return parts.Set(name)
		})
	}
	positional, err := parseInterspersed(fs, args[1:])
	if err != nil {
		return err
	}
	if len(positional) != 1 {
		return fmt.Errorf("usage: ts new %s <dir> [flags]; see ts help", what)
	}
	dir, err := filepath.Abs(positional[0])
	if err != nil {
		return err
	}
	if what == "app" {
		if kit == "" {
			kit, err = scaffold.FindKit(".")
			if err != nil {
				return err
			}
		}
		if backend == "" {
			backend = filepath.Base(dir)
		}
	}
	if !picked && interactive() {
		parts, err = askParts()
		if err != nil {
			return err
		}
	}
	if what == "backend" {
		return newBackend(ctx, dir, module, parts)
	}
	files, err := scaffold.NewApp(dir, kit, backend)
	for _, f := range files {
		fmt.Println("wrote", f)
	}
	if err != nil {
		return err
	}
	err = newBackend(ctx, filepath.Join(dir, "api", backend), module, parts)
	if err != nil {
		return err
	}
	return gitInit(ctx, dir)
}

// newBackend makes a Backend at dir in the go.work above it, generated,
// tidied and building.
func newBackend(ctx context.Context, dir, module string, parts scaffold.Parts) error {
	w, err := scaffold.FindWorkspace(filepath.Dir(dir))
	if err != nil {
		return err
	}
	files, err := scaffold.NewBackend(w, dir, module, parts)
	for _, f := range files {
		fmt.Println("wrote", f)
	}
	if err != nil {
		return err
	}
	self, err := joinWorkspace(ctx, w, dir)
	if err != nil {
		return err
	}
	err = gen.Prepare(ctx, dir)
	if err != nil {
		return err
	}
	err = run(ctx, dir, "go", "mod", "tidy")
	if err != nil {
		return err
	}
	err = gen.Backend(ctx, dir)
	if err != nil {
		return err
	}
	fmt.Printf("next: cp %s/.example.env %s/.env, then ts add feature <name> in %s\n", self, self, self)
	if parts.Cloudflare {
		fmt.Println("      pnpm install, for the Worker in", filepath.Join(self, "cloudflare"))
	}
	return nil
}

// gitInit makes the new app a git repo, unless it sits inside one already
// or git isn't installed.
func gitInit(ctx context.Context, dir string) error {
	_, err := exec.LookPath("git")
	if err != nil {
		return nil //nolint:nilerr // no git, no repo; nothing else depends on it
	}
	inside := exec.CommandContext(ctx, "git", "-C", filepath.Dir(dir), "rev-parse", "--is-inside-work-tree") //nolint:gosec // git, on the folder ts was asked to write
	if inside.Run() == nil {
		return nil
	}
	err = run(ctx, dir, "git", "init", "--quiet")
	if err != nil {
		return err
	}
	fmt.Println("made", filepath.Base(dir), "a git repo")
	return nil
}

// joinWorkspace adds the Backend at dir to go.work and its go.mod to the
// other Backends' Dockerfiles, and returns its path in the workspace.
func joinWorkspace(ctx context.Context, w *scaffold.Workspace, dir string) (string, error) {
	self, err := filepath.Rel(w.Root, dir)
	if err != nil {
		return "", err
	}
	err = run(ctx, w.Root, "go", "work", "use", "./"+filepath.ToSlash(self))
	if err != nil {
		return "", err
	}
	fmt.Println("added", self, "to go.work")
	changed, err := scaffold.AddToDockerfiles(w, self)
	for _, f := range changed {
		fmt.Println("added its go.mod to", f)
	}
	if errors.Is(err, scaffold.ErrWireByHand) {
		fmt.Fprintln(os.Stderr, err)
		return self, nil
	}
	return self, err
}

// interactive reports whether ts can ask: stdin is a terminal.
func interactive() bool {
	fi, err := os.Stdin.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// askParts asks for each part in turn.
func askParts() (scaffold.Parts, error) {
	var parts scaffold.Parts
	in := bufio.NewReader(os.Stdin)
	for _, name := range scaffold.PartNames {
		fmt.Printf("%s? [y/N] ", name)
		answer, err := in.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return parts, err
		}
		if a := strings.ToLower(strings.TrimSpace(answer)); a == "y" || a == "yes" {
			err = parts.Set(name)
			if err != nil {
				return parts, err
			}
		}
	}
	return parts, nil
}

// run runs a command in dir with ts's own output.
func run(ctx context.Context, dir, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // go itself, with ts's own arguments
	cmd.Dir = dir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	err := cmd.Run()
	if err != nil {
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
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
