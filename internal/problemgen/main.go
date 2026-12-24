// Package problemgen turns a Backend's declared problems (RFC 9457) into the
// bundled spec and the Backend's problems package (ADR-0019). It runs from
// the Backend's directory, after sqlc and before oapi-codegen (ts gen runs
// it):
//
//	Run("api-spec.yml", "api-spec.gen.yml", "internal/problems/problems.gen.go")
//
// The spec is split by feature: each feature's
// internal/features/<name>/spec.yml declares its paths, the components only
// that feature uses and the problems only it answers. api-spec.yml lists
// only the paths served outside the features (/health, /docs/openapi.yml)
// and the shared parts. Refs are ordinary relative OpenAPI refs (a feature
// reaches the spec's shared components as
// ../../../api-spec.yml#/components/...). The bundle adds every feature's
// paths, in folder order, merges every file's components under their own
// names and leaves only local refs; a path declared by two files fails.
//
// The problems come from the shared ../problems.yml (api/problems.yml, when
// it exists), the Backend's own problems.yml and every feature's spec.yml.
// The Backend's own problems.yml is the problems part's switch
// (tools/internal/layout): without it the bundle is only the spec and its
// features, no package is written and no x-problems may be listed. A
// problem is a schema with an x-problem block (slug, status, title,
// description) and only its extension members. The bundle merges the files'
// schemas into the spec, expands each problem into a <Name>Problem schema
// and response served as application/problem+json, and builds each
// operation's error responses from its x-problems list: the slugs its
// handler answers, written by hand, plus the problems answered before the
// handler, which the spec implies (x-before-handler, ADR-0024). The
// bundle keeps the whole list for the writer. The bundle is the Backend's
// one spec: codegen, orval and /docs/openapi.yml read it. Its info.version comes from the release tags (specVersion).
// The package gets one constructor per problem, with the extensions as
// typed parameters, the docs the harness serves at /problems/{slug}, and
// Mapper.
//
// It also writes the route list the Backend's Worker checks before it wakes
// the container (cloudflare/src/routes.ts, committed; lib/edgeroutes).
//
// A problem may name its Go error and the error's text: x-problem's error
// and detail, the text clients read. Without members the error is a
// sentinel (ErrAddSelf); with members it is a typed error
// (IntentStatusError), a struct with a field per member, and its detail a
// template naming members in braces ({intent_status}). x-shared-errors
// names errors answered by a shared problem the same way. Every one is
// generated into the Backend's errs package (errs/errs.gen.go, next to the
// spec) and Mapper answers it with its problem, so the Backend's own mapper
// keeps only the errors the spec can't express. A detail that only repeats
// the title fails: the detail says what went wrong and what to do.
//
// Check runs once the Backend is generated and
// compares each operation's hand-written x-problems with the errors its
// handler can return (check.go, flow.go, db.go, rules.go).
package problemgen

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/TrieOH/ts/internal/layout"

	"github.com/TrieOH/ts/kit/edgeroutes"
)

// Run bundles the spec at specPath into specOut and writes the problems
// package to goOut, the errs file next to the spec and, with the cloudflare
// part on, the Worker's route list.
func Run(specPath, specOut, goOut string) error {
	b, err := load(specPath)
	if err != nil {
		return err
	}
	module, err := modulePath(filepath.Dir(specPath))
	if err != nil {
		return err
	}
	b.module = module
	if v := specVersion(filepath.Dir(specPath)); v != "" {
		set(ensure(b.root, "info"), "version", node(v))
	}
	spec, err := b.bundle()
	if err != nil {
		return err
	}
	err = os.WriteFile(specOut, spec, 0o644) //nolint:gosec // generated spec, readable like the rest of the tree
	if err != nil {
		return err
	}
	if !b.problemsOn {
		// No problems package: remove any stale one, so the Backend can't
		// build against it by accident.
		for _, stale := range []string{goOut, filepath.Join(filepath.Dir(specPath), errsFile)} {
			err = writeErrs(stale, nil)
			if err != nil {
				return err
			}
		}
		return writeRoutes(filepath.Dir(specPath), spec)
	}
	src, err := b.goSource(spec)
	if err != nil {
		return err
	}
	err = os.MkdirAll(filepath.Dir(goOut), 0o750)
	if err != nil {
		return err
	}
	err = os.WriteFile(goOut, src, 0o644) //nolint:gosec // generated Go source, readable like the rest of the tree
	if err != nil {
		return err
	}
	errsSrc, err := b.errsSource()
	if err != nil {
		return err
	}
	err = writeErrs(filepath.Join(filepath.Dir(specPath), errsFile), errsSrc)
	if err != nil {
		return err
	}
	return writeRoutes(filepath.Dir(specPath), spec)
}

// Bundle is the bundled spec of the Backend whose api-spec.yml is at
// specPath, without writing anything.
func Bundle(specPath string) ([]byte, error) {
	b, err := load(specPath)
	if err != nil {
		return nil, err
	}
	b.module, err = modulePath(filepath.Dir(specPath))
	if err != nil {
		return nil, err
	}
	return b.bundle()
}

// specVersion is the release the bundle's info.version names: the tags are
// its one source, so api-spec.yml only holds a placeholder. SPEC_VERSION
// wins (the Dockerfiles get it from the release tag, the front pipeline
// from the remote's tags); without it, the Backend's latest <svc>/v* tag in
// the local repo; with neither (no git), "" keeps the placeholder.
func specVersion(dir string) string {
	if v := os.Getenv("SPEC_VERSION"); v != "" {
		return strings.TrimPrefix(v, "v")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	svc := layout.Name(abs)
	//nolint:gosec // codegen step; svc is the Backend's own directory name
	out, err := exec.CommandContext(context.Background(), "git", "-C", abs, "tag", "-l", svc+"/v*", "--sort=-v:refname").Output()
	if err != nil {
		return ""
	}
	latest, _, _ := strings.Cut(string(out), "\n")
	return strings.TrimPrefix(latest, svc+"/v")
}

// writeErrs writes the generated errs file, or removes it when the Backend
// declares no errors.
func writeErrs(path string, src []byte) error {
	if src == nil {
		err := os.Remove(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	err := os.MkdirAll(filepath.Dir(path), 0o750)
	if err != nil {
		return err
	}
	return os.WriteFile(path, src, 0o644) //nolint:gosec // generated Go source, readable like the rest of the tree
}

// writeRoutes renders the route list the Backend's Worker checks before it
// wakes the container (lib/edgeroutes) from the bundled spec, when the
// Backend in dir has a Worker.
func writeRoutes(dir string, bundled []byte) error {
	on, err := layout.HasCloudflare(dir)
	if err != nil || !on {
		return err
	}
	return edgeroutes.Write(bundled, dir)
}

// modulePath is the Go module the spec's Backend is, from its go.mod: the
// generated mapper imports its errs package.
func modulePath(dir string) (string, error) {
	module, err := layout.Module(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return module, err
}

// NamedErrors are the errors the Backend at root can return by name: those
// its problems declare, and the ones it declares by hand in errs/.
func NamedErrors(root string) (map[string]bool, error) {
	b, err := load(filepath.Join(root, layout.SpecFile))
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, p := range b.problems {
		if p.Error != "" && len(p.Members) == 0 {
			out[p.Error] = true
		}
	}
	for _, e := range b.sharedErrors {
		out[e.Error] = true
	}
	files, err := filepath.Glob(filepath.Join(root, layout.ErrsDir, "*.go"))
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if filepath.Base(f) == filepath.Base(layout.ErrsGoFile) {
			continue // what the problems declared last time
		}
		file, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		for _, d := range file.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.VAR {
				continue
			}
			for _, s := range gd.Specs {
				for _, n := range s.(*ast.ValueSpec).Names {
					out[n.Name] = true
				}
			}
		}
	}
	return out, nil
}

// HasConstraint reports whether the migrations of the Backend at root leave
// a constraint or index of each name.
func HasConstraint(root string) (func(name string) bool, error) {
	schema, err := readSchema(filepath.Join(root, layout.MigrationsDir))
	if err != nil {
		return nil, err
	}
	return func(name string) bool { _, ok := schema[name]; return ok }, nil
}
