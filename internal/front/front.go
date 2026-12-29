// Package front is what ts does in a front end besides generating: starting
// one, adding a page or a library, and checking what is missing or unused. It
// writes structure and never a look, and only edits what it is asked to.
package front

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TrieOH/ts/internal/layout"
)

// Dir holds the front ends of an app, one folder each.
const Dir = "front"

// Front is a front end of an app.
type Front struct {
	Package

	Dir string
}

// Package is what ts reads of a package.json.
type Package struct {
	Name            string            `json:"name"`
	PackageManager  string            `json:"packageManager"`
	Dependencies    map[string]string `json:"dependencies"`
	DevDependencies map[string]string `json:"devDependencies"`
	Peers           map[string]string `json:"peerDependencies"`
}

// Has reports whether it depends on the package called name.
func (p Package) Has(name string) bool {
	_, dep := p.Dependencies[name]
	_, dev := p.DevDependencies[name]
	return dep || dev
}

// ShortName is the package's name without its scope.
func (p Package) ShortName() string { return p.Name[strings.LastIndex(p.Name, "/")+1:] }

func readPackage(dir string) (Package, error) {
	var p Package
	path := filepath.Join(dir, "package.json")
	raw, err := os.ReadFile(path) //nolint:gosec // a package.json of the app
	if err != nil {
		return p, err
	}
	err = json.Unmarshal(raw, &p)
	if err != nil {
		return p, fmt.Errorf("%s: %w", path, err)
	}
	return p, nil
}

// List is the front ends of app, by folder.
func List(app string) ([]Front, error) {
	entries, err := os.ReadDir(filepath.Join(app, Dir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Front
	for _, e := range entries {
		dir := filepath.Join(app, Dir, e.Name())
		p, err := readPackage(dir)
		if errors.Is(err, fs.ErrNotExist) || !e.IsDir() {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, Front{Dir: dir, Package: p})
	}
	return out, nil
}

// At is the front end around dir, if it is in one.
func At(dir string) (Front, bool) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return Front{}, false
	}
	app, ok := layout.FindApp(dir)
	if !ok {
		return Front{}, false
	}
	rel, err := filepath.Rel(filepath.Join(app, Dir), dir)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return Front{}, false
	}
	name, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
	root := filepath.Join(app, Dir, name)
	p, err := readPackage(root)
	return Front{Dir: root, Package: p}, err == nil
}

// Backend is the backend whose API the front end uses, the one with its name.
func (f Front) Backend() (string, bool) {
	app, ok := layout.FindApp(f.Dir)
	if !ok {
		return "", false
	}
	roots, err := layout.FindBackends(app)
	if err != nil {
		return "", false
	}
	i := slices.IndexFunc(roots, func(r string) bool { return filepath.Base(r) == f.ShortName() })
	if i < 0 {
		return "", false
	}
	return roots[i], true
}

// source is a file people wrote in the front end.
type source struct{ path, text string }

// sources reads the code of the front end: what is under src, tests and the
// configs next to them, and nothing installed, built or generated.
func (f Front) sources() ([]source, error) {
	var out []source
	err := filepath.WalkDir(f.Dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != f.Dir && (strings.HasPrefix(d.Name(), ".") || slices.Contains([]string{"node_modules", "dist", "public", layout.GenDir}, d.Name())) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() == "package.json" || !slices.Contains([]string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".css", ".json", ".jsonc", ".mdx", ".html"}, filepath.Ext(path)) {
			return nil
		}
		raw, err := os.ReadFile(path) //nolint:gosec // the front end's own source
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(f.Dir, path)
		out = append(out, source{path: filepath.ToSlash(rel), text: string(raw)})
		return err
	})
	return out, err
}

func quote(s string) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSpace(b.String())
}
