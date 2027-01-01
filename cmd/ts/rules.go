package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/TrieOH/ts/internal/prompt"
)

// where is the kind of place ts runs in, which decides what it may do.
type where int

const (
	outside   where = iota // not in an app: an empty or foreign folder
	atApp                  // in an app, outside its backends
	inBackend              // inside a backend
	inFront                // inside a front end
)

func (p *place) where() where {
	switch {
	case p.root != "":
		return inBackend
	case p.inFront():
		return inFront
	case p.app != "":
		return atApp
	}
	return outside
}

// menus is what each place offers, in the menu's order; anything else is
// refused by allowed.
var menus = map[where][]prompt.Option{
	outside: {
		{Value: flowNewApp, Label: "Create a new app", Hint: "a repo with its first backend"},
		{Value: flowHelp, Label: "Show help"},
	},
	atApp: {
		{Value: flowNewBE, Label: "Create a new backend"},
		{Value: flowRoute, Label: "Add a route", Hint: "in a backend"},
		{Value: flowFeature, Label: "Add a feature", Hint: "in a backend"},
		{Value: flowProblem, Label: "Add a problem", Hint: "in a backend"},
		{Value: flowMigration, Label: "Add a migration", Hint: "in a backend"},
		{Value: flowQuery, Label: "Add a query", Hint: "in a backend"},
		{Value: flowParts, Label: "Turn on parts", Hint: "in a backend"},
		{Value: flowNewFront, Label: "Create a new front end"},
		{Value: flowPage, Label: "Add a page", Hint: "in a front end"},
		{Value: flowLib, Label: "Add a library", Hint: "in a front end"},
		{Value: flowGen, Label: "Generate code", Hint: "every backend"},
		{Value: flowHelp, Label: "Show help"},
	},
	inBackend: {
		{Value: flowRoute, Label: "Add a route"},
		{Value: flowFeature, Label: "Add a feature"},
		{Value: flowProblem, Label: "Add a problem"},
		{Value: flowMigration, Label: "Add a migration"},
		{Value: flowQuery, Label: "Add a query"},
		{Value: flowParts, Label: "Turn on parts"},
		{Value: flowGen, Label: "Generate code", Hint: "sqlc, problemgen, oapi-codegen, clientgen, gluegen, strictmount"},
		{Value: flowHelp, Label: "Show help"},
	},
	inFront: {
		{Value: flowPage, Label: "Add a page"},
		{Value: flowLib, Label: "Add a library"},
		{Value: flowGen, Label: "Generate code", Hint: "queries, errors and forms"},
		{Value: flowHelp, Label: "Show help"},
	},
}

var errNotInApp = errors.New("not in a ts app — run ts new app first")

// allowed says why flow f can't run here, or nil. It is the one place the
// rules live: the menu, explicit commands and -y all go through it.
func (p *place) allowed(f flowName) error {
	switch f {
	case flowMenu, flowNew, flowAdd, flowHelp:
		return nil
	}
	w := p.where()
	if slices.ContainsFunc(menus[w], func(o prompt.Option) bool { return o.Value == f }) {
		return nil
	}
	switch {
	case f == flowNewApp:
		return fmt.Errorf("already inside app %s (%s); an app never goes inside another", filepath.Base(p.app), p.app)
	case f == flowNewBE && w == inBackend && p.app != "":
		return fmt.Errorf("a backend never goes inside another: run ts new backend from the app root, %s", p.app)
	case f == flowNewBE && w == inBackend:
		return errors.New("a backend never goes inside another, and this one isn't in an app: run ts new app first")
	case w == inFront:
		return fmt.Errorf("this is a front end: run it from the app root, %s", p.app)
	case w == inBackend && slices.Contains(frontFlows, f) && p.app != "":
		return fmt.Errorf("this is a backend: run it from the app root, %s, or inside a front end", p.app)
	}
	return errNotInApp
}

// menuOptions is the bare `ts` menu for this place. In an app with no
// backend yet, adding to one isn't offered.
func (p *place) menuOptions() []prompt.Option {
	opts := slices.Clone(menus[p.where()])
	if p.where() == atApp && len(p.below) == 0 {
		opts = slices.DeleteFunc(opts, func(o prompt.Option) bool { return o.Hint == "in a backend" })
	}
	if p.where() == atApp && len(p.fronts()) == 0 {
		opts = slices.DeleteFunc(opts, func(o prompt.Option) bool { return o.Hint == "in a front end" })
	}
	return opts
}

// legacyNote is the warning for a backend that isn't inside an app, made
// before apps were the only layout: add and gen still work there.
func (p *place) legacyNote() string {
	if p.where() == inBackend && p.app == "" {
		return "this backend isn't inside a ts app (a go.work and a justfile above it): add and gen work, but ts new app is the supported layout"
	}
	return ""
}
