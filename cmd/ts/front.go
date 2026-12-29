package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TrieOH/ts/internal/front"
	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/prompt"
	"github.com/TrieOH/ts/internal/runlog"
)

const (
	flowNewFront flowName = "new-front"
	flowPage     flowName = "add-page"
	flowLib      flowName = "add-lib"
)

// frontFlows are the ones that act on a front end, which ask their own
// questions: they have no backend to pick.
var frontFlows = []flowName{flowNewFront, flowPage, flowLib}

// fronts are the front ends of the app.
func (p *place) fronts() []front.Front {
	if p.app == "" {
		return nil
	}
	list, err := front.List(p.app)
	if err != nil {
		return nil
	}
	return list
}

func runFront(f flowName, p *place, c *cli, init map[string]any) error {
	ctx, stop := interruptible()
	defer stop()
	a := prompt.NewAnswers(init)
	ask := func(flow prompt.Flow) error {
		var err error
		if c.yes {
			err = prompt.Auto(flow, a)
		} else {
			err = prompt.Run(flow, a)
		}
		runlog.Answers(a.All())
		return err
	}
	if f == flowNewFront {
		return newFront(ctx, p, a, ask)
	}
	var at front.Front
	if p.front != nil {
		at = *p.front
	} else {
		fronts := p.fronts()
		if len(fronts) == 0 {
			return errors.New("this app has no front end yet: ts new front")
		}
		pick := prompt.Step{ID: "front", Label: "Which front end?", Kind: prompt.Select, MissingErr: "which front end? name it with --front, or run this inside its folder", Options: func(*prompt.Answers) []prompt.Option {
			opts := make([]prompt.Option, 0, len(fronts))
			for _, one := range fronts {
				opts = append(opts, prompt.Option{Value: filepath.Base(one.Dir), Label: filepath.Base(one.Dir)})
			}
			return opts
		}}
		err := ask(func(*prompt.Answers) []prompt.Step { return []prompt.Step{pick} })
		if err != nil {
			return err
		}
		at = fronts[slices.IndexFunc(fronts, func(one front.Front) bool { return filepath.Base(one.Dir) == a.Str("front") })]
	}
	if f == flowLib {
		return addLib(ctx, p, at, c.yes, a, ask)
	}
	return addPage(p, at, a, ask)
}

type asker = func(prompt.Flow) error

func confirm(label string, lines func(*prompt.Answers) []string) prompt.Step {
	return prompt.Step{ID: "go", Kind: prompt.Confirm, Label: label, Preview: lines}
}

func addPage(p *place, at front.Front, a *prompt.Answers, ask asker) error {
	plan := func(a *prompt.Answers) (front.Page, error) {
		address, err := front.Address(a.Str("pgPath"))
		if err != nil {
			return front.Page{}, err
		}
		return at.NewPage(address, a.Str("pgTitle"))
	}
	err := ask(func(*prompt.Answers) []prompt.Step {
		return []prompt.Step{
			{
				ID: "pgPath", Label: "Address", Kind: prompt.Text, Required: "the page's address, like /events/:eventId",
				Hint: hint("like /events/:eventId"),
				Validate: func(v string, _ *prompt.Answers) string {
					address, err := front.Address(v)
					if err == nil {
						_, err = at.NewPage(address, "")
					}
					if err != nil {
						return err.Error()
					}
					return ""
				},
			},
			{ID: "pgTitle", Label: "Title", Kind: prompt.Text, Default: func(a *prompt.Answers) any {
				address, err := front.Address(a.Str("pgPath"))
				if err != nil {
					return nil
				}
				return front.Title(address)
			}},
			confirm("Write it?", func(a *prompt.Answers) []string {
				page, err := plan(a)
				if err != nil {
					return []string{err.Error()}
				}
				return []string{"  " + prompt.Dim("Will write:"), "  " + prompt.Green("+") + " " + p.rel(page.File), ""}
			}),
		}
	})
	if err != nil {
		return err
	}
	page, err := plan(a)
	if err != nil {
		return err
	}
	err = page.Write()
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, prompt.Green("Done.")+" The page is in "+p.rel(page.File)+", and it's yours.")
	if page.Outside != "" {
		fmt.Fprintln(os.Stderr, prompt.Yellow("⚠ "+page.Outside+" doesn't show pages inside of it (it has no <Outlet />), so this one stands apart: what "+page.Outside+" checks before opening isn't checked here"))
	}
	return nil
}

func addLib(ctx context.Context, p *place, at front.Front, yes bool, a *prompt.Answers, ask asker) error {
	err := ask(func(*prompt.Answers) []prompt.Step {
		return []prompt.Step{{ID: "lib", Label: "What do you need?", Kind: prompt.Text, Hint: hint("a library's name, or what it should do: qr code"), Required: "what you need, or a library's name"}}
	})
	if err != nil {
		return err
	}
	what := strings.TrimSpace(a.Str("lib"))
	libs, err := findLibs(ctx, at, what, yes)
	if err != nil {
		return err
	}
	if yes {
		a.Set("pick", what)
	}
	chosen := func(a *prompt.Answers) front.Lib {
		return libs[slices.IndexFunc(libs, func(l front.Lib) bool { return l.Name == a.Str("pick") })]
	}
	if yes && at.Has(what) {
		fmt.Fprintln(os.Stderr, prompt.Green("✔")+" "+what+" is installed already")
		return nil
	}
	err = ask(func(*prompt.Answers) []prompt.Step {
		return []prompt.Step{{ID: "pick", Label: "Which one?", Kind: prompt.Select, Options: func(*prompt.Answers) []prompt.Option {
			opts := make([]prompt.Option, 0, len(libs))
			for _, l := range libs {
				opts = append(opts, prompt.Option{Value: l.Name, Label: l.Name, Hint: libHint(at, l), Disabled: l.Wont != "" || at.Has(l.Name)})
			}
			return opts
		}}}
	})
	if err != nil {
		return err
	}
	err = install(ctx, p, at, chosen(a))
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, prompt.Green("Done.")+" "+a.Str("pick")+" is in "+p.rel(filepath.Join(at.Dir, "package.json")))
	return nil
}

// findLibs is what may do, with -y only the library called what.
func findLibs(ctx context.Context, at front.Front, what string, yes bool) ([]front.Lib, error) {
	var libs []front.Lib
	named := false
	err := prompt.Spin(ctx, "Looking for "+what, func() error {
		exact, ok, err := at.Lookup(ctx, what)
		if err != nil {
			return err
		}
		named = ok
		if ok && yes {
			libs = []front.Lib{exact}
			return nil
		}
		libs, err = at.Find(ctx, what)
		if ok && !slices.ContainsFunc(libs, func(l front.Lib) bool { return l.Name == exact.Name }) {
			libs = append([]front.Lib{exact}, libs...)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	var works []string
	for _, l := range libs {
		if l.Wont == "" {
			works = append(works, l.Name)
		}
	}
	switch {
	case yes && named && len(works) == 0:
		return nil, fmt.Errorf("%s is %s", what, libs[0].Wont)
	case yes && !named && len(works) > 0:
		return nil, fmt.Errorf("no library is called %q; with -y it has to be the exact name. These may do: %s", what, strings.Join(works[:min(6, len(works))], ", "))
	case len(libs) == 0:
		return nil, fmt.Errorf("nothing found for %q", what)
	case len(works) == 0:
		return nil, fmt.Errorf("everything found for %q is for another framework or version", what)
	}
	return libs, nil
}

// install adds lib to the front end, and puts the package.json files back
// when that fails.
func install(ctx context.Context, p *place, at front.Front, lib front.Lib) error {
	keep := []string{filepath.Join(at.Dir, "package.json"), filepath.Join(p.app, "package.json")}
	snap, err := takeSnapshot(keep)
	if err != nil {
		return err
	}
	defer snap.discard()
	cmds, err := at.Install(ctx, lib)
	for _, cmd := range cmds {
		fmt.Fprintln(os.Stderr, prompt.Dim("$ "+strings.Join(cmd, " ")))
		err = run(ctx, at.Dir, cmd[0], cmd[1:]...)
		if err != nil {
			break
		}
	}
	if err != nil {
		return errors.Join(err, snap.restore())
	}
	return nil
}

func libHint(at front.Front, l front.Lib) string {
	var parts []string
	switch {
	case at.Has(l.Name):
		parts = append(parts, "installed")
	case l.Wont != "":
		parts = append(parts, l.Wont)
	case l.Ours:
		parts = append(parts, "this app uses it")
	}
	switch {
	case l.Weekly >= 1_000_000:
		parts = append(parts, fmt.Sprintf("%dM a week", l.Weekly/1_000_000))
	case l.Weekly >= 1000:
		parts = append(parts, fmt.Sprintf("%dk a week", l.Weekly/1000))
	case l.Weekly > 0:
		parts = append(parts, fmt.Sprintf("%d a week", l.Weekly))
	}
	about := []rune(strings.Join(strings.Fields(l.About), " "))
	if len(about) > 60 {
		about = append(about[:59], '…')
	}
	if len(about) > 0 {
		parts = append(parts, string(about))
	}
	return strings.Join(parts, " · ")
}

func newFront(ctx context.Context, p *place, a *prompt.Answers, ask asker) error {
	err := ask(func(*prompt.Answers) []prompt.Step {
		return []prompt.Step{
			{
				ID: "frName", Label: "Name", Kind: prompt.Text, Required: "the front end's name",
				Hint: hint("a backend's name, for the front end that uses it"),
				Default: func(*prompt.Answers) any {
					// The first backend with no front end of its name.
					fronts := p.fronts()
					for _, b := range p.below {
						name := filepath.Base(b)
						if !slices.ContainsFunc(fronts, func(f front.Front) bool { return f.ShortName() == name }) && front.CheckName(p.app, name) == nil {
							return name
						}
					}
					return nil
				},
				Validate: func(v string, _ *prompt.Answers) string {
					err := front.CheckName(p.app, v)
					if err != nil {
						return err.Error()
					}
					return ""
				},
			},
			confirm("Create it?", func(a *prompt.Answers) []string {
				n, err := front.Create(p.app, a.Str("frName"))
				if err != nil {
					return []string{err.Error()}
				}
				lines := []string{"  " + prompt.Dim("Will write:"), "  " + prompt.Green("+") + " " + p.rel(n.Dir) + "/"}
				for _, f := range n.Files() {
					lines = append(lines, "      "+prompt.Dim(f))
				}
				return append(lines, "  "+prompt.Dim("and run: "+strings.Join(n.Install, " ")), "")
			}),
		}
	})
	if err != nil {
		return err
	}
	n, err := front.Create(p.app, a.Str("frName"))
	if err != nil {
		return err
	}
	err = n.Write()
	if err == nil {
		err = run(ctx, n.Dir, n.Install[0], n.Install[1:]...)
	}
	if err != nil {
		// Nothing was there before.
		return errors.Join(err, os.RemoveAll(n.Dir))
	}
	fmt.Fprintln(os.Stderr, prompt.Green("Done.")+" Next: cd "+p.rel(n.Dir)+" && "+n.Install[0]+" run dev")
	if n.API != "" {
		fmt.Fprintln(os.Stderr, "ts gen writes the queries, errors and forms of "+a.Str("frName")+" into its gen/")
	}
	return nil
}

// splitFronts takes the front ends out of a command's folders: the ones
// named, or the one around the current folder when none is. named is whether
// there is any.
func splitFronts(args []string) (fronts []front.Front, rest []string) {
	if len(args) == 0 {
		f, ok := front.At(".")
		if ok {
			fronts = append(fronts, f)
		}
		return fronts, nil
	}
	for _, arg := range args {
		f, ok := front.At(arg)
		if ok {
			fronts = append(fronts, f)
			continue
		}
		rest = append(rest, arg)
	}
	return fronts, rest
}

// genFronts generates what the front ends use, from their backends' specs.
func genFronts(fronts []front.Front) error {
	roots := make([]string, 0, len(fronts))
	for _, f := range fronts {
		root, ok := f.Backend()
		if !ok {
			return fmt.Errorf("%s: no backend here is called %s, so there is nothing to generate", filepath.Base(f.Dir), f.ShortName())
		}
		roots = append(roots, root)
	}
	return genCmd(roots, true)
}

func (p *place) inFront() bool { return p.front != nil }

func findFront(cwd string) *front.Front {
	_, err := layout.FindRoot(cwd)
	if err == nil {
		return nil
	}
	f, ok := front.At(cwd)
	if !ok {
		return nil
	}
	return &f
}
