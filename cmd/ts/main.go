// Command ts makes and generates Go backends (ADR-0025). Every command asks
// for what it's missing, in a terminal; its arguments and flags become the
// answers' defaults, and -y takes them without asking.
//
//	ts                                 pick what to do from a menu
//	ts new app [dir]                   a repo with its first Backend
//	ts new backend [dir]               a Backend in this repo
//	ts new front [name]                a front end in this repo
//	ts add page [address]              a blank page in a front end
//	ts add lib [what]                  a library in a front end
//	ts add feature [name]              a feature with no routes yet
//	ts add route [feature] [METHOD] [path]
//	                                   an operation, its Operations stub and
//	                                   the handler
//	ts add problem [slug]              a problem, or a named error answered by
//	                                   a shared one
//	ts add migration [name]            the next goose migration
//	ts add [part...]                   turn parts on in an existing Backend
//	ts gen [--spec-only] [--fix] [dir...]
//	                                   generate each Backend: the one you're
//	                                   in, or every Backend below the current
//	                                   folder; or the ones named. --fix
//	                                   proposes the x-problems fixes
//	ts clean [dir...]                  strip the stub markers from written
//	                                   operations, after showing the diff
//	ts doctor [dir...]                 what a Backend declares and nothing
//	                                   uses; it fails when there is any
//	ts version                         show ts's version
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"

	"github.com/TrieOH/ts/internal/contract"
	"github.com/TrieOH/ts/internal/doctor"
	"github.com/TrieOH/ts/internal/edits"
	"github.com/TrieOH/ts/internal/front"
	"github.com/TrieOH/ts/internal/gen"
	"github.com/TrieOH/ts/internal/gluegen"
	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/problemgen"
	"github.com/TrieOH/ts/internal/prompt"
	"github.com/TrieOH/ts/internal/runlog"
	"github.com/TrieOH/ts/internal/scaffold"
	"github.com/TrieOH/ts/internal/sqlcplugin"
	"github.com/TrieOH/ts/internal/status"
)

const usage = `usage: ts [command] [args] [flags]

Every command asks for what's missing. Its arguments and flags become the
answers' defaults; -y takes them without asking.

  ts                                   pick what to do from a menu
  ts new app [dir]                     a repo (the app) with its first backend
  ts new backend [dir]                 another backend in this app
  ts new front [name]                  a front end in this app, with no look
  ts add page [address]                a blank page in a front end
  ts add lib [what]                    find a library and install it in a front end
  ts add feature [name]                a feature with no routes yet
  ts add route [feature] [METHOD] [path]
                                       an operation, its stub and its handler
  ts add problem [slug]                a problem, or an error a shared one answers
  ts add migration [name]              the next goose migration
  ts add query [feature] [Name]        a query skeleton
  ts add job <feature> <name>          something the feature does on its own
  ts add [part...]                     turn parts on: problems db auth jobs email cloudflare
  ts gen [--fix] [dir...]              generate the backend you're in, or all below
  ts clean [dir...]                    strip stub markers from written operations
  ts status [--json] [dir...]          what's left or wrong in this app (read-only)
  ts doctor [--json] [dir...]          what the backends declare and nothing uses; fails when there is any
  ts jobs [dir...]                     every job and when it runs; run <name>, failed, retry <id>
  ts cache [dir...]                    what is cached, for how long, and what drops it
  ts contract [--against REF] [dir...] what this branch changes for the backends' clients (read-only)
  ts log [-n N] [--path]               ts's log of the latest run here (answers, tools' output, errors)
  ts version                           show ts's version
  ts help [topic|command]              this help, a guide, or a command's page

  ts help <command> (or ts <command> --help) shows its flags, what ts
  writes and what's left for you, e.g. ts help add route.

  Topics: workflow, env, routes, features, models, migrations, queries, operations, jobs, spec, problems, parts

  -y, --yes      never ask: take the arguments, flags and defaults; fail
                 when something required is missing. Without a terminal
                 ts needs it.
  --verbose      show the tools' own output instead of spinners
  -v, --version  show ts's version`

// version may be set at build time with -ldflags "-X main.version=v1.2.3".
var version string

func tsVersion() string {
	if version != "" {
		return version
	}
	info, ok := debug.ReadBuildInfo()
	if ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

func main() {
	// sqlc runs its plugins with no arguments but the method, and talks to
	// them over stdin and stdout.
	if len(os.Args) == 2 && slices.Contains([]string{sqlcplugin.Method, "sqlc-plugin"}, os.Args[1]) {
		sqlcplugin.Run()
		return
	}
	scaffold.TSVersion = tsVersion()
	startLog(os.Args[1:])
	err := runCLI(os.Args[1:])
	logPath := runlog.Finish(err)
	switch {
	case errors.Is(err, prompt.ErrCancelled):
		os.Exit(130)
	case err != nil:
		fmt.Fprintln(os.Stderr, prompt.Red("✖")+" ts: "+err.Error())
		if logPath != "" {
			fmt.Fprintln(os.Stderr, prompt.Dim("full log: "+tildeHome(latestLog(logPath))))
		}
		os.Exit(1)
	}
}

// startLog opens this run's log in the user's state folder, keyed by the
// app (or the backend, or the folder) ts runs in. ts log, help and version
// leave no log.
func startLog(args []string) {
	c, err := parse(args)
	if err != nil || len(c.pos) > 0 && slices.Contains([]string{"log", "help", "version"}, c.pos[0]) || c.bools["help"] || c.bools["version"] {
		return
	}
	runlog.Start(projectRoot(), tsVersion(), strings.Join(c.pos, " "), args)
	prompt.OnStep = runlog.Step
}

// projectRoot is what ts's state is kept by: the app around the current
// folder, else the backend around it, else the folder itself.
func projectRoot() string {
	cwd, _ := os.Getwd()
	app, ok := scaffold.FindApp(cwd)
	if ok {
		return app
	}
	root, err := layout.FindRoot(cwd)
	if err == nil {
		return root
	}
	return cwd
}

// latestLog is the project's latest.log next to the runs folder of path,
// which points at it.
func latestLog(path string) string {
	latest := filepath.Join(filepath.Dir(filepath.Dir(path)), "latest.log")
	_, err := os.Lstat(latest) //nolint:gosec // ts's own state folder
	if err == nil {
		return latest
	}
	return path
}

func tildeHome(path string) string {
	home, err := os.UserHomeDir()
	if err == nil && strings.HasPrefix(path, home+string(filepath.Separator)) {
		return "~" + path[len(home):]
	}
	return path
}

// cli is the parsed command line.
type cli struct {
	pos     []string
	flags   map[string]string
	multi   map[string][]string
	bools   map[string]bool
	yes     bool
	verbose bool
	given   []string // the --flags given, by name
}

var (
	valued   = []string{"module", "kit", "backend", "name", "op", "body", "response", "status", "title", "description", "error", "detail", "feature", "scope", "security", "tag", "n", "kind", "table", "against", "with", "every", "give-up", "front"}
	repeated = []string{"param", "query", "constraint"}
	switches = append([]string{"spec-only", "fix", "shared", "one", "list", "optional", "cache", "path", "json", "route", "add-query", "daily"}, scaffold.PartNames...)
)

func parse(args []string) (*cli, error) {
	c := &cli{flags: map[string]string{}, multi: map[string][]string{}, bools: map[string]bool{}}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-n" {
			a = "--n"
		}
		switch {
		case a == "-y" || a == "--yes":
			c.yes = true
		case a == "--verbose":
			c.verbose = true
		case a == "-h" || a == "--help":
			c.bools["help"] = true
		case a == "-v" || a == "--version":
			c.bools["version"] = true
		case strings.HasPrefix(a, "--"):
			next, err := c.long(a, args, i)
			if err != nil {
				return nil, err
			}
			i = next
		case strings.HasPrefix(a, "-") && a != "-":
			return nil, fmt.Errorf("unknown flag %s; see ts help", a)
		default:
			c.pos = append(c.pos, a)
		}
	}
	return c, nil
}

// long reads the --flag a at args[i] (and its value, when it takes one),
// and returns where the next argument is.
func (c *cli) long(a string, args []string, i int) (int, error) {
	if a == "--" {
		if i+1 < len(args) && knownFlag(args[i+1]) {
			return i, fmt.Errorf("unknown flag \"--\" — did you mean --%s? (no space after --)", args[i+1])
		}
		return i, errors.New("unknown flag --; see ts help")
	}
	name, v, hasValue := strings.Cut(a[2:], "=")
	c.given = append(c.given, name)
	switch {
	case slices.Contains(switches, name):
		if hasValue {
			switch strings.ToLower(v) {
			case "true", "1":
				c.bools[name] = true
			case "false", "0":
				c.bools[name] = false
			default:
				return i, fmt.Errorf("--%s expects true or false, got %q", name, v)
			}
		} else {
			c.bools[name] = true
		}
	case slices.Contains(valued, name) || slices.Contains(repeated, name):
		if !hasValue {
			if i+1 >= len(args) {
				return i, fmt.Errorf("--%s needs a value", name)
			}
			i++
			v = args[i]
		}
		if slices.Contains(repeated, name) {
			c.multi[name] = append(c.multi[name], v)
		} else {
			c.flags[name] = v
		}
	default:
		s, ok := closest(name, allFlags())
		if ok {
			return i, fmt.Errorf("unknown flag --%s — did you mean --%s?", name, s)
		}
		return i, fmt.Errorf("unknown flag --%s; see ts help", name)
	}
	return i, nil
}

// knownFlag reports whether name is one of ts's flags, without its dashes.
func knownFlag(name string) bool { return slices.Contains(allFlags(), name) }

func allFlags() []string {
	return slices.Concat(valued, repeated, switches, []string{"yes", "verbose", "help", "version"})
}

// checkFlags refuses a flag the command doesn't take, naming its page.
func (c *cli) checkFlags() error {
	cmd, ok := lookupCommand(c.pos)
	if !ok {
		return nil
	}
	takes := cmd.flagNames()
	for _, f := range c.given {
		if slices.Contains([]string{"yes", "verbose", "help", "version"}, f) || slices.Contains(takes, f) {
			continue
		}
		return fmt.Errorf("--%s isn't a flag of ts %s; see ts help %s", f, cmd.path, cmd.path)
	}
	return nil
}

func (c *cli) arg(i int) any {
	if i < len(c.pos) {
		return c.pos[i]
	}
	return nil
}

func (c *cli) flag(name string) any {
	v, ok := c.flags[name]
	if ok {
		return v
	}
	return nil
}

// parts is the part flags given, or nil.
func (c *cli) parts() any {
	var on []string
	for _, n := range scaffold.PartNames {
		if c.bools[n] {
			on = append(on, n)
		}
	}
	if on == nil {
		return nil
	}
	return on
}

// backendCmd runs the commands that act on backends as they are (gen,
// status, clean): where gen may run, or on the backends named.
func backendCmd(c *cli, p *place) (bool, error) {
	cmd, _ := c.arg(0).(string)
	if !slices.Contains([]string{"gen", "status", "clean", "contract", "doctor", "check", "jobs", "cache"}, cmd) {
		return addCmd(c, cmd)
	}
	switch cmd {
	case "jobs":
		return true, jobsCmd(c.pos[1:])
	case "cache":
		return true, cacheCmd(c.pos[1:])
	}
	if len(c.pos) == 1 {
		err := p.allowed(flowGen)
		if err != nil {
			return true, err
		}
	}
	dirs := c.pos[1:]
	switch {
	case cmd == "doctor" || cmd == "check":
		return true, doctorCmd(dirs, c.bools["json"])
	case cmd == "contract":
		return true, contractCmd(dirs, c.flags["against"])
	case cmd == "status":
		return true, statusCmd(dirs, c.bools["json"], p.app)
	case cmd == "clean":
		return true, cleanCmd(dirs, c.yes)
	case c.bools["fix"]:
		return true, genFixCmd(dirs, c.yes)
	}
	return true, genCmd(dirs, c.bools["spec-only"])
}

func runCLI(args []string) error {
	c, err := parse(args)
	if err != nil {
		return err
	}
	prompt.Verbose = c.verbose
	topic, isHelp := helpTopicArg(args, c)
	if isHelp {
		return runHelp(topic)
	}
	err = c.checkFlags()
	if err != nil {
		return err
	}
	if c.bools["version"] || c.arg(0) == "version" {
		fmt.Println("ts " + tsVersion())
		return nil
	}
	if c.arg(0) == "log" {
		return logCmd(c.flags["n"], c.bools["path"])
	}
	p, err := here()
	if err != nil {
		return err
	}
	n := p.legacyNote()
	if n != "" {
		fmt.Fprintln(os.Stderr, prompt.Dim("note: "+n))
	}
	handled, err := backendCmd(c, p)
	if handled {
		return err
	}
	flow, init, err := c.request()
	if err != nil {
		return err
	}
	err = p.allowed(flow)
	if err != nil {
		return err
	}
	a := prompt.NewAnswers(init)
	steps := func(a *prompt.Answers) []prompt.Step { return p.steps(flow, a) }
	switch {
	case c.yes:
		err = prompt.Auto(steps, a)
	case !prompt.IsTerminal():
		return errors.New("no terminal to ask in; pass -y to run with the arguments, flags and defaults")
	default:
		err = prompt.Run(steps, a)
	}
	runlog.Answers(a.All())
	if err != nil {
		return err
	}
	f := resolve(flow, a)
	err = p.allowed(f)
	if err != nil {
		return err
	}
	if slices.Contains(frontFlows, f) {
		return runFront(f, p, c, init)
	}
	switch f {
	case flowHelp:
		fmt.Println(usage)
		return nil
	case flowGen:
		return genCmd(nil, false)
	default:
		return execute(p.plan(f, a))
	}
}

// addCmd runs the ts add commands that ask nothing.
func addCmd(c *cli, cmd string) (bool, error) {
	what, _ := c.arg(1).(string)
	if cmd != "add" {
		return false, nil
	}
	switch what {
	case "job":
		ctx, stop := interruptible()
		defer stop()
		return true, addJob(ctx, c)
	case "failed-jobs":
		return true, addFailedJobs()
	}
	return false, nil
}

// request maps the command line to a flow and the answers it gives.
func (c *cli) request() (flowName, map[string]any, error) {
	init := map[string]any{}
	switch c.arg(0) {
	case nil:
		return flowMenu, init, nil
	case "new":
		switch c.arg(1) {
		case nil:
			return flowNew, init, nil
		case "app":
			init["appModule"], init["appBackend"], init["appParts"] = c.flag("module"), c.flag("backend"), c.parts()
			k := c.flag("kit")
			if k != nil {
				init["appKit"] = abs(k.(string))
			}
			d := c.arg(2)
			if d != nil {
				init["appDir"], init["appName"] = abs(d.(string)), filepath.Base(d.(string))
			}
			return flowNewApp, init, nil
		case "front":
			init["frName"] = c.arg(2)
			return flowNewFront, init, nil
		case "backend":
			init["nbModule"], init["nbParts"] = c.flag("module"), c.parts()
			k := c.flag("kit")
			if k != nil {
				init["nbKit"] = abs(k.(string))
			}
			n := c.flag("name")
			if n != nil {
				init["nbName"] = n
			}
			d := c.arg(2)
			if d != nil {
				init["nbArg"] = d.(string)
			}
			return flowNewBE, init, nil
		}
		return "", nil, fmt.Errorf("ts new %s: app, backend or front", c.pos[1])
	case "add":
		return c.addRequest(init)
	}
	return "", nil, fmt.Errorf("unknown command %q; see ts help", c.pos[0])
}

// addRequest maps ts add <what> to its flow and the answers it gives.
func (c *cli) addRequest(init map[string]any) (flowName, map[string]any, error) {
	switch kind := c.arg(1); kind {
	case nil:
		return flowAdd, init, nil
	case "feature":
		init["fName"] = c.arg(2)
		return flowFeature, init, nil
	case "page":
		init["pgPath"], init["pgTitle"], init["front"] = c.arg(2), c.flag("title"), c.flag("front")
		return flowPage, init, nil
	case "lib":
		init["front"] = c.flag("front")
		if len(c.pos) > 2 {
			init["lib"] = strings.Join(c.pos[2:], " ")
		}
		return flowLib, init, nil
	case "migration":
		init["mName"] = c.arg(2)
		return flowMigration, init, nil
	case "query":
		init["qFeature"], init["qName"], init["qKind"], init["qTable"] = c.arg(2), c.arg(3), c.flag("kind"), c.flag("table")
		if v, ok := c.bools["route"]; ok {
			if v {
				init["qRoute"] = "yes"
			} else {
				init["qRoute"] = "no"
			}
		}
		return flowQuery, init, nil
	case "route":
		return flowRoute, c.routeAnswers(init), nil
	case "problem":
		return flowProblem, c.problemAnswers(init), nil
	default:
		for _, p := range c.pos[1:] {
			if !slices.Contains(scaffold.PartNames, p) {
				return "", nil, fmt.Errorf("ts add %s: feature, route, problem, migration, query, page, lib, or a part (%s)", p, strings.Join(scaffold.PartNames, ", "))
			}
		}
		init["parts"] = c.pos[1:]
		return flowParts, init, nil
	}
}

func (c *cli) routeAnswers(init map[string]any) map[string]any {
	init["rFeature"], init["rPath"] = c.arg(2), c.arg(4)
	m := c.arg(3)
	if m != nil {
		init["rMethod"] = strings.ToUpper(m.(string))
	}
	init["rOp"], init["rDesc"], init["rScope"], init["rStatus"], init["rTag"] = c.flag("op"), c.flag("description"), c.flag("scope"), c.flag("status"), c.flag("tag")
	for _, f := range []struct{ flag, id string }{{"body", "rBody"}, {"response", "rResp"}} {
		v, ok := c.flags[f.flag]
		if ok {
			if v == "none" {
				v = ""
			}
			init[f.id] = v
		}
	}
	for _, shape := range []string{shapeOne, shapeList, shapeOptional} {
		if c.bools[shape] {
			init["rShape"] = shape
		}
	}
	if v, ok := c.bools["cache"]; ok {
		init["rCache"] = v
	}
	if v, ok := c.bools["add-query"]; ok {
		if v {
			init["rQuery"] = "yes"
		} else {
			init["rQuery"] = "no"
		}
	}
	switch s, ok := c.flags["security"]; {
	case !ok:
	case s == "default":
		init["rAuth"] = optDefault
	case s == "public":
		init["rAuth"] = optPublic
	default:
		init["rAuth"] = s
	}
	for _, p := range c.multi["param"] {
		name, t, _ := strings.Cut(p, "=")
		setType(init, "rParam_"+name, t)
	}
	mergeRouteQueries(init, c.multi["query"], c.yes)
	return init
}

// mergeRouteQueries combines path query shorthand (?status&limit) with --query
// flags, preserving order, avoiding duplicates, and letting --query override
// types/requiredness without dropping path-only params.
func mergeRouteQueries(init map[string]any, flags []string, yes bool) {
	type querySpec struct {
		name     string
		typ      string
		required bool
		fromFlag bool
	}
	var merged []querySpec
	idxByName := map[string]int{}
	p, ok := init["rPath"].(string)
	if ok {
		_, fromPath := splitPath(p)
		for _, name := range fromPath {
			_, exists := idxByName[name]
			if !exists {
				idxByName[name] = len(merged)
				merged = append(merged, querySpec{name: name})
			}
		}
	}
	for _, q := range flags {
		spec, required := strings.CutSuffix(q, ",required")
		name, t, _ := strings.Cut(spec, "=")
		idx, exists := idxByName[name]
		if exists {
			if t != "" {
				merged[idx].typ = t
			}
			if required {
				merged[idx].required = true
			}
			merged[idx].fromFlag = true
		} else {
			idxByName[name] = len(merged)
			merged = append(merged, querySpec{name: name, typ: t, required: required, fromFlag: true})
		}
	}
	for i, q := range merged {
		id := "rQ" + strconv.Itoa(i)
		init[id] = q.name
		if q.fromFlag {
			init[id+"r"] = q.required
			setType(init, id+"t", q.typ)
		}
	}
	if len(merged) > 0 && yes {
		init["rQ"+strconv.Itoa(len(merged))] = "" // no more
	}
}

// setType answers a type question: a type the menu has, or another Go
// type (type@import).
func setType(init map[string]any, id, t string) {
	if t == "" {
		return
	}
	t, imp, _ := strings.Cut(t, "@")
	elem := strings.TrimLeft(t, "[]")
	if slices.Contains(scaffold.ParamTypes, t) || strings.HasPrefix(t, "schema:") || strings.HasPrefix(t, "param:") {
		init[id] = t
		return
	}
	init[id], init[id+"_go"] = optOther, t
	if strings.Contains(elem, ".") && !slices.Contains(scaffold.ParamTypes, elem) {
		init[id+"_imp"] = imp
	}
}

func (c *cli) problemAnswers(init map[string]any) map[string]any {
	init["pSlug"], init["pTitle"], init["pDetail"], init["pError"] = c.arg(2), c.flag("title"), c.flag("detail"), c.flag("error")
	s := c.flag("status")
	if s != nil {
		init["pStatus"] = s
	}
	switch {
	case c.bools["shared"]:
		init["pWhere"], init["pShared"] = "shared", c.arg(2)
	case c.flag("feature") != nil:
		init["pWhere"], init["pFeature"] = "feature", c.flag("feature")
	}
	cs := c.multi["constraint"]
	if len(cs) > 0 {
		init["pConstraint"] = strings.Join(cs, ", ")
	}
	return init
}

// genCmd generates each Backend: the one around the current folder, or
// every one below it, or the ones named; each phase behind a spinner.
func genCmd(args []string, specOnly bool) error {
	fronts, args := splitFronts(args)
	if len(fronts) > 0 {
		err := genFronts(fronts)
		if err != nil || len(args) == 0 {
			return err
		}
	}
	roots, err := backends(args)
	if err != nil {
		return err
	}
	ctx, stop := interruptible()
	defer stop()
	setGenHooks(ctx)
	cwd, _ := os.Getwd()
	for _, root := range roots {
		name := layout.Name(root)
		fmt.Fprintln(os.Stderr, prompt.Dim("==>")+" "+name+"  "+prompt.Dim(rel(cwd, root)))
		if specOnly {
			err = gen.Step("problemgen", func() error { return gen.Spec(root) })
			if err == nil {
				err = gen.Step("frontgen", func() error { return gen.Fronts(root) })
			}
		} else {
			err = gen.Backend(ctx, root)
			if err == nil {
				err = gen.Step("constraints check", func() error {
					return problemgen.CheckConstraints(filepath.Join(root, layout.SpecFile))
				})
			}
		}
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

// setGenHooks shows gen's phases behind spinners and its notices as
// warnings.
func setGenHooks(ctx context.Context) {
	gen.Step = func(name string, fn func() error) error { return prompt.Spin(ctx, name, fn) }
	gen.Notice = func(s string) { fmt.Fprintln(os.Stderr, prompt.Yellow("⚠ "+s)) }
	gen.UnboundEnums = func(root string) ([]string, error) {
		enums, err := scaffold.UnboundEnums(root)
		names := make([]string, 0, len(enums))
		for _, e := range enums {
			names = append(names, e.Feature+"."+e.Name)
		}
		return names, err
	}
}

// genFixCmd is ts gen --fix: it generates each Backend, proposes the
// mechanical fixes for where x-problems and the code disagree, shows the
// diff and, once confirmed, writes them and generates again.
func genFixCmd(args []string, yes bool) error {
	roots, err := backends(args)
	if err != nil {
		return err
	}
	ctx, stop := interruptible()
	defer stop()
	setGenHooks(ctx)
	// The queries' types come first: nothing else generates without them.
	files, err := overrideFixes(ctx, roots)
	if err != nil {
		return err
	}
	if len(files) > 0 {
		wrote, err := confirmEdits(files, yes)
		if err != nil || !wrote {
			return err
		}
	}
	files = nil
	var fixed []string
	rewired := false
	for _, root := range roots {
		f, wired, err := codeFixes(ctx, root)
		if err != nil {
			return fmt.Errorf("%s: %w", layout.Name(root), err)
		}
		rewired = rewired || wired
		files = append(files, f...)
		if len(f) > 0 {
			fixed = append(fixed, root)
		}
	}
	if len(files) == 0 {
		fmt.Fprintln(os.Stderr, prompt.Green("✔")+" nothing to fix")
		return genCmd(args, false)
	}
	wrote, err := confirmEdits(files, yes)
	if err != nil || !wrote {
		return err
	}
	if rewired {
		// An operation that calls its query now returns what the query does:
		// its x-problems changes with it, which another round proposes.
		return genFixCmd(fixed, yes)
	}
	return genCmd(fixed, false)
}

// codeFixes generates the backend at root and proposes its fixes: where
// x-problems and the code disagree, the enums with no Go type, and the
// operations a query was written for (wired).
func codeFixes(ctx context.Context, root string) (files []edits.File, wired bool, err error) {
	err = gen.Prepare(ctx, root)
	if err != nil {
		return nil, false, err
	}
	var ms []problemgen.Mismatch
	err = gen.Step("problemgen check", func() error {
		var err error
		ms, err = problemgen.Mismatches(filepath.Join(root, layout.SpecFile))
		return err
	})
	if err != nil {
		return nil, false, err
	}
	fixes := make([]scaffold.XProblemsFix, 0, len(ms))
	for _, m := range ms {
		fixes = append(fixes, scaffold.XProblemsFix{OpID: m.OpID, Add: m.Missing, Remove: m.Extra})
	}
	files, err = scaffold.FixXProblems(root, fixes)
	if err != nil {
		return nil, false, err
	}
	enums, err := scaffold.UnboundEnums(root)
	if err != nil {
		return nil, false, err
	}
	if len(enums) > 0 {
		files, err = scaffold.BindEnums(root, enums, files)
		if err != nil {
			return nil, false, err
		}
	}
	calls, err := scaffold.WireQueries(root)
	return append(files, calls...), len(calls) > 0, err
}

// overrideFixes binds the columns the Backends' models have a type for.
func overrideFixes(ctx context.Context, roots []string) ([]edits.File, error) {
	var files []edits.File
	for _, root := range roots {
		db, err := layout.HasDB(root)
		if err != nil {
			return nil, err
		}
		if !db {
			continue
		}
		f, err := sqlcplugin.FixOverrides(ctx, root)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", layout.Name(root), err)
		}
		files = append(files, f...)
	}
	return files, nil
}

// statusCmd reports what's left or wrong in each backend gen would run on:
// read-only, grouped per backend, with the command that fixes each finding.
func statusCmd(args []string, asJSON bool, app string) error {
	fronts, rest := splitFronts(args)
	var roots []string
	if len(fronts) == 0 || len(rest) > 0 {
		var err error
		roots, err = backends(rest)
		if err != nil {
			return err
		}
	}
	cwd, _ := os.Getwd()
	if len(args) == 0 && len(fronts) == 0 && app != "" && abs(app) == cwd {
		fronts, _ = front.List(app)
	}
	ctx, stop := interruptible()
	defer stop()
	r := status.Check(ctx, roots, status.Options{App: app, TSVersion: tsVersion(), Database: true})
	for _, f := range fronts {
		r.Fronts = append(r.Fronts, f.Status())
	}
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(r)
	}
	if len(r.Tools) > 0 {
		fmt.Println(prompt.Bold("tools"))
		printFindings(r.Tools)
	}
	for _, b := range slices.Concat(r.Backends, r.Fronts) {
		fmt.Println(prompt.Bold(b.Name) + "  " + prompt.Dim(rel(cwd, b.Dir)))
		if len(b.Findings) == 0 {
			fmt.Println("  " + prompt.Green("✔") + " nothing left to do")
		}
		printFindings(b.Findings)
		for _, s := range b.Skipped {
			fmt.Println("  " + prompt.Dim("– skipped "+s))
		}
	}
	return nil
}

func printFindings(fs []status.Finding) {
	for _, f := range fs {
		l := "  " + prompt.Yellow("⚠") + " " + f.What
		if f.Fix != "" {
			l += prompt.Dim(" → " + f.Fix)
		}
		fmt.Println(l)
	}
}

// contractCmd prints what each backend changes for its clients since the
// revision against, origin/main by default.
func contractCmd(args []string, against string) error {
	roots, err := backends(args)
	if err != nil {
		return err
	}
	if against == "" {
		against = "origin/main"
	}
	for _, root := range roots {
		changes, err := contract.Against(context.Background(), root, against)
		if errors.Is(err, contract.ErrNewBackend) {
			fmt.Println(prompt.Bold(layout.Name(root)) + prompt.Dim(" is new since "+against))
			continue
		}
		if err != nil {
			return fmt.Errorf("%s: %w", layout.Name(root), err)
		}
		if len(changes) == 0 {
			fmt.Println(prompt.Green("✔") + " " + layout.Name(root) + prompt.Dim(": the same for its clients as "+against))
			continue
		}
		fmt.Println(prompt.Bold(layout.Name(root)) + prompt.Dim(": what changes for its clients since "+against))
		for _, c := range changes {
			fmt.Println("  " + c)
		}
	}
	return nil
}

// doctorCmd fails with what doctor.Check finds in each backend, and in the
// front ends it is asked about: at the app root it only checks the backends,
// so a CI that runs it there doesn't start failing on the front ends.
func doctorCmd(args []string, asJSON bool) error {
	fronts, rest := splitFronts(args)
	var targets []checked
	for _, f := range fronts {
		targets = append(targets, checked{f.Dir, filepath.Base(f.Dir), f.Doctor})
	}
	if len(fronts) == 0 || len(rest) > 0 {
		roots, err := backends(rest)
		if err != nil {
			return err
		}
		for _, root := range roots {
			targets = append(targets, checked{root, layout.Name(root), func() ([]doctor.Finding, error) { return doctor.Check(root) }})
		}
	}
	cwd, _ := os.Getwd()
	total := 0
	report := map[string][]doctor.Finding{}
	for _, t := range targets {
		root := t.dir
		found, err := t.check()
		if err != nil {
			return fmt.Errorf("%s: %w", t.name, err)
		}
		total += len(found)
		report[rel(cwd, root)] = append([]doctor.Finding{}, found...)
		if asJSON {
			continue
		}
		if len(found) == 0 {
			fmt.Println(prompt.Green("✔") + " " + t.name)
			continue
		}
		fmt.Println(prompt.Red("✖") + " " + prompt.Bold(t.name))
		for _, f := range found {
			f.File = filepath.ToSlash(rel(cwd, filepath.Join(root, f.File)))
			fmt.Println("  " + f.String() + prompt.Dim(" → "+f.Fix))
		}
	}
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		err := enc.Encode(report)
		if err != nil {
			return err
		}
	}
	if total > 0 {
		return fmt.Errorf("%d to fix (ts help doctor)", total)
	}
	return nil
}

// checked is something doctorCmd checks.
type checked struct {
	dir, name string
	check     func() ([]doctor.Finding, error)
}

// logCmd prints the latest run's log in this project (or the last n), or
// only the log folder.
func logCmd(n string, pathOnly bool) error {
	root := projectRoot()
	if pathOnly {
		dir, err := runlog.ProjectDir(root)
		if err != nil {
			return err
		}
		fmt.Println(dir)
		return nil
	}
	count := 1
	if n != "" {
		var err error
		count, err = strconv.Atoi(n)
		if err != nil || count < 1 {
			return fmt.Errorf("-n %s: a number of runs, 1 or more", n)
		}
	}
	runs, err := runlog.Runs(root)
	if err != nil {
		return err
	}
	if len(runs) == 0 {
		return errors.New("no runs logged for " + root + " yet")
	}
	runs = runs[:min(count, len(runs))]
	slices.Reverse(runs) // oldest first, the latest last
	for i, r := range runs {
		raw, err := os.ReadFile(r) //nolint:gosec // ts's own log
		if err != nil {
			return err
		}
		if i > 0 {
			fmt.Println()
		}
		fmt.Println(prompt.Dim("# " + tildeHome(r)))
		fmt.Print(string(raw))
	}
	return nil
}

// cleanCmd strips the stub markers from the operations that are written
// now, in each Backend gen would run on, after showing the diff.
func cleanCmd(args []string, yes bool) error {
	roots, err := backends(args)
	if err != nil {
		return err
	}
	var files []edits.File
	for _, root := range roots {
		f, err := gluegen.Clean(root)
		if err != nil {
			return fmt.Errorf("%s: %w", layout.Name(root), err)
		}
		files = append(files, f...)
	}
	if len(files) == 0 {
		fmt.Fprintln(os.Stderr, prompt.Green("✔")+" no written operation carries a stub marker")
		return nil
	}
	wrote, err := confirmEdits(files, yes)
	if err == nil && wrote {
		fmt.Fprintln(os.Stderr, prompt.Green("Done.")+" stripped the stub markers")
	}
	return err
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
		return nil, errors.New("no backend here: no " + layout.SpecFile + " in this folder, above it or below it")
	}
	return roots, nil
}
