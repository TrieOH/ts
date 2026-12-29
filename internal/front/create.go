package front

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/TrieOH/ts/internal/layout"
)

// all: also takes __root.tsx.tmpl, which embed skips by its name.
//
//go:embed all:template
var template embed.FS

// versions are the libraries a new front end starts with, used when the app
// has no version of its own. Solid 2's router is a release candidate.
var versions = map[string]string{
	"@solidjs/web":            "^2.0.6",
	"@tanstack/solid-router":  "2.0.0-rc.12",
	"solid-js":                "^2.0.6",
	"@solidjs/vite-plugin":    "^3.0.1",
	"@tanstack/router-plugin": "^1.168.18",
	"@types/node":             "^24.10.1",
	"typescript":              "^7.0.2",
	"vite":                    "^8.3.5",
}

var runtimeDeps = []string{"@solidjs/web", "@tanstack/solid-router", "solid-js"}

var frontName = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// New is a front end to create.
type New struct {
	Dir     string
	Install Command
	// API is the client it uses, if the app has one for its name.
	API   string
	files map[string]string
}

// CheckName says why a front end of app can't be called name, or nil.
func CheckName(app, name string) error {
	if !frontName.MatchString(name) {
		return errors.New("start with a lowercase letter, then lowercase letters, digits or -")
	}
	_, err := os.Lstat(filepath.Join(app, Dir, name))
	if err == nil {
		return fmt.Errorf("%s/%s already exists", Dir, name)
	}
	return nil
}

// Create plans a front end of app that runs, with one blank page and no look.
func Create(app, name string) (New, error) {
	err := CheckName(app, name)
	if err != nil {
		return New{}, err
	}
	n := New{Dir: filepath.Join(app, Dir, name), files: map[string]string{}}
	w, err := findWorkspace(filepath.Join(app, Dir))
	if err != nil {
		return n, err
	}
	n.Install = Command{w.manager, "install"}
	n.API = clientOf(app, name)
	dep := func(lib string) string {
		ref, ok := w.in(lib)
		if ok && (w.manager == "bun" || w.manager == "pnpm") {
			return ref
		}
		return versions[lib]
	}
	var deps, dev []string
	if n.API != "" {
		deps = append(deps, fmt.Sprintf("    %q: \"workspace:*\"", n.API))
	}
	for _, lib := range sortedKeys(versions) {
		line := fmt.Sprintf("    %q: %q", lib, dep(lib))
		if slices.Contains(runtimeDeps, lib) {
			deps = append(deps, line)
		} else {
			dev = append(dev, line)
		}
	}
	slices.Sort(deps)
	fill := strings.NewReplacer(
		"[[name]]", name,
		"[[title]]", Title("/"+name),
		"[[dependencies]]", strings.Join(deps, ",\n"),
		"[[devDependencies]]", strings.Join(dev, ",\n"),
	)
	err = fs.WalkDir(template, "template", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := template.ReadFile(path)
		if err != nil {
			return err
		}
		to := strings.TrimSuffix(strings.TrimPrefix(path, "template/"), ".tmpl")
		n.files[strings.Replace(to, "dot-", ".", 1)] = fill.Replace(string(raw))
		return nil
	})
	return n, err
}

// clientOf is the package of the TypeScript client of the backend called name.
func clientOf(app, name string) string {
	roots, err := layout.FindBackends(app)
	if err != nil || !slices.ContainsFunc(roots, func(r string) bool { return filepath.Base(r) == name }) {
		return ""
	}
	for _, pattern := range []string{"*/package.json", "*/*/package.json", "*/*/*/package.json"} {
		files, _ := filepath.Glob(filepath.Join(app, pattern))
		for _, file := range files {
			p, err := readPackage(filepath.Dir(file))
			if err == nil && p.ShortName() == name+"-api" {
				return p.Name
			}
		}
	}
	return ""
}

// Files are what Write writes, relative to Dir.
func (n New) Files() []string { return sortedKeys(n.files) }

// Write writes the front end.
func (n New) Write() error {
	for _, file := range n.Files() {
		path := filepath.Join(n.Dir, filepath.FromSlash(file))
		err := os.MkdirAll(filepath.Dir(path), 0o750)
		if err != nil {
			return err
		}
		err = os.WriteFile(path, []byte(n.files[file]), 0o644) //nolint:gosec // source, readable like the rest of the tree
		if err != nil {
			return err
		}
	}
	return nil
}
