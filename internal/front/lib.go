package front

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/TrieOH/ts/internal/layout"
)

// Registry is where packages are looked up. Tests replace it.
var Registry = "https://registry.npmjs.org"

// Lib is a library that may do.
type Lib struct {
	Name, About string
	Weekly      int
	// Ours is whether the app uses it already.
	Ours bool
	// Wont says why it doesn't work in this front end, or "".
	Wont    string
	version string
	// typed is whether it brings its own types.
	typed bool
}

type manifest struct {
	Version     string            `json:"version"`
	Description string            `json:"description"`
	Types       string            `json:"types"`
	Typings     string            `json:"typings"`
	Exports     json.RawMessage   `json:"exports"`
	Peers       map[string]string `json:"peerDependencies"`
}

var client = &http.Client{Timeout: 20 * time.Second}

var errNoPackage = errors.New("no such package")

func ask(ctx context.Context, path string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, Registry+path, nil)
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("asking npm: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	switch {
	case res.StatusCode == http.StatusNotFound:
		return errNoPackage
	case res.StatusCode != http.StatusOK:
		return fmt.Errorf("npm answered %s", res.Status)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 20<<20)).Decode(into)
}

func latest(ctx context.Context, name string) (manifest, error) {
	var m manifest
	return m, ask(ctx, "/"+strings.ReplaceAll(name, "/", "%2F")+"/latest", &m)
}

// Find looks for libraries that do what: the ones the app uses first, then
// npm's. A library for another framework, or for another version of this
// one, says so.
func (f Front) Find(ctx context.Context, what string) ([]Lib, error) {
	ours, err := f.known()
	if err != nil {
		return nil, err
	}
	words := strings.Fields(strings.ToLower(what))
	var out []Lib
	for name := range ours {
		plain := strings.NewReplacer("-", "", "_", "").Replace(strings.ToLower(name))
		if len(words) > 0 && !strings.HasPrefix(name, "@types/") && strings.Contains(plain, strings.Join(words, "")) {
			out = append(out, Lib{Name: name})
		}
	}
	var found struct {
		Objects []struct {
			Downloads struct {
				Weekly int `json:"weekly"`
			} `json:"downloads"`
			Package struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"package"`
		} `json:"objects"`
	}
	err = ask(ctx, "/-/v1/search?size=20&text="+url.QueryEscape(what), &found)
	if err != nil {
		return nil, err
	}
	for _, o := range found.Objects {
		if strings.HasPrefix(o.Package.Name, "@types/") {
			continue
		}
		lib := Lib{Name: o.Package.Name, About: o.Package.Description, Weekly: o.Downloads.Weekly}
		if i := slices.IndexFunc(out, func(l Lib) bool { return l.Name == lib.Name }); i >= 0 {
			out[i] = lib
			continue
		}
		out = append(out, lib)
	}
	out = out[:min(len(out), 15)]
	var wg sync.WaitGroup
	for i := range out {
		wg.Go(func() {
			// One that can't be read is still offered, with less said about it.
			lib, err := f.check(ctx, out[i], ours)
			if err == nil {
				out[i] = lib
			}
		})
	}
	wg.Wait()
	rank := func(l Lib) int {
		switch {
		case l.Wont != "":
			return 2
		case l.Ours:
			return 0
		}
		return 1
	}
	slices.SortStableFunc(out, func(a, b Lib) int { return rank(a) - rank(b) })
	return out, nil
}

// Lookup is the library called name, or false when npm has none.
func (f Front) Lookup(ctx context.Context, name string) (Lib, bool, error) {
	if !packageName.MatchString(name) {
		return Lib{}, false, nil
	}
	ours, err := f.known()
	if err != nil {
		return Lib{}, false, err
	}
	lib, err := f.check(ctx, Lib{Name: name}, ours)
	if errors.Is(err, errNoPackage) {
		return Lib{}, false, nil
	}
	return lib, err == nil, err
}

var packageName = regexp.MustCompile(`^(@[a-z0-9~-][a-z0-9._~-]*/)?[a-z0-9~-][a-z0-9._~-]*$`)

func (f Front) check(ctx context.Context, lib Lib, ours map[string]string) (Lib, error) {
	_, lib.Ours = ours[lib.Name]
	m, err := latest(ctx, lib.Name)
	if err != nil {
		return lib, err
	}
	if lib.About == "" {
		lib.About = m.Description
	}
	lib.version = m.Version
	lib.typed = m.Types != "" || m.Typings != "" || strings.Contains(string(m.Exports), `"types"`) || strings.Contains(string(m.Exports), ".d.ts")
	if !lib.Ours {
		lib.Wont = f.wont(m.Peers)
	}
	return lib, nil
}

// wont says why a library with these peers doesn't work in the front end.
func (f Front) wont(peers map[string]string) string {
	for _, fw := range []struct{ pkg, name string }{{"react", "React"}, {"vue", "Vue"}, {"svelte", "Svelte"}, {"@angular/core", "Angular"}, {"solid-js", "Solid"}} {
		wants, ok := peers[fw.pkg]
		if !ok {
			continue
		}
		if !f.Has(fw.pkg) {
			// One made for several frameworks lists them all.
			if slices.ContainsFunc([]string{"solid-js", "react"}, func(p string) bool { _, peer := peers[p]; return peer && f.Has(p) }) {
				continue
			}
			return "made for " + fw.name
		}
		major, ok := f.major(fw.pkg)
		if ok && !takes(wants, major) {
			return fmt.Sprintf("not for %s %d: it wants %s", fw.name, major, wants)
		}
	}
	return ""
}

var number = regexp.MustCompile(`\d+`)

// major is the major version of the package the front end uses.
func (f Front) major(pkg string) (int, bool) {
	version := f.Dependencies[pkg]
	if version == "" {
		version = f.DevDependencies[pkg]
	}
	if name, ok := strings.CutPrefix(version, "catalog:"); ok {
		w, err := f.workspace()
		if err != nil {
			return 0, false
		}
		version = w.catalogs[name][pkg]
	}
	n, err := strconv.Atoi(number.FindString(version))
	return n, err == nil
}

// between is a range like 1 - 2.
var between = regexp.MustCompile(`(\S+) - (\S+)`)

// takes reports whether a range of versions has some of a major one. What it
// can't read, it takes.
func takes(versions string, major int) bool {
	for alternative := range strings.SplitSeq(versions, "||") {
		ok := true
		for bound := range strings.FieldsSeq(strings.NewReplacer(">= ", ">=", "< ", "<", "> ", ">", "<= ", "<=").Replace(between.ReplaceAllString(alternative, ">=$1 <=$2"))) {
			n, err := strconv.Atoi(number.FindString(bound))
			if err != nil {
				continue
			}
			switch {
			case strings.HasPrefix(bound, ">"):
				ok = ok && major >= n
			case strings.HasPrefix(bound, "<="):
				ok = ok && major <= n
			case strings.HasPrefix(bound, "<"):
				// <2.0.0 has no 2, and <2.5.0 has.
				zero := !regexp.MustCompile(`[1-9]`).MatchString(strings.TrimPrefix(strings.TrimPrefix(bound, "<"), strconv.Itoa(n)))
				ok = ok && (major < n || major == n && !zero)
			default:
				ok = ok && major == n
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// workspace is the JavaScript workspace around the front end.
type workspace struct {
	root    string
	manager string
	// catalogs are its lists of versions, by name; "" is the main one.
	catalogs map[string]map[string]string
}

var lockfiles = []struct{ file, manager string }{
	{"bun.lock", "bun"}, {"bun.lockb", "bun"}, {"pnpm-lock.yaml", "pnpm"}, {"yarn.lock", "yarn"}, {"package-lock.json", "npm"},
}

func (f Front) workspace() (workspace, error) { return findWorkspace(f.Dir) }

func findWorkspace(dir string) (workspace, error) {
	app, ok := layout.FindApp(dir)
	if !ok {
		app = dir
	}
	w := workspace{root: dir, catalogs: map[string]map[string]string{}}
	for d := dir; ; d = filepath.Dir(d) {
		p, err := readPackage(d)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return w, err
		}
		if w.manager == "" && p.PackageManager != "" {
			w.root = d
			w.manager, _, _ = strings.Cut(p.PackageManager, "@")
		}
		for _, l := range lockfiles {
			_, err := os.Stat(filepath.Join(d, l.file))
			if err == nil && w.manager == "" {
				w.root, w.manager = d, l.manager
			}
		}
		if w.manager != "" || d == app || filepath.Dir(d) == d {
			break
		}
	}
	if w.manager == "" {
		w.manager = "pnpm" // what a backend's Worker uses
	}
	return w, w.readCatalogs()
}

type catalogs struct {
	Catalog  map[string]string            `json:"catalog"  yaml:"catalog"`
	Catalogs map[string]map[string]string `json:"catalogs" yaml:"catalogs"`
}

func (w workspace) readCatalogs() error {
	add := func(c catalogs) {
		maps.Copy(w.catalogs, c.Catalogs)
		if c.Catalog != nil {
			w.catalogs[""] = c.Catalog
		}
	}
	raw, err := os.ReadFile(filepath.Join(w.root, "package.json"))
	if err == nil {
		var top catalogs
		var nested struct {
			Workspaces json.RawMessage `json:"workspaces"`
		}
		err = errors.Join(json.Unmarshal(raw, &top), json.Unmarshal(raw, &nested))
		if err != nil {
			return err
		}
		add(top)
		var inside catalogs // workspaces can also be a list, with none
		if json.Unmarshal(nested.Workspaces, &inside) == nil {
			add(inside)
		}
	}
	raw, err = os.ReadFile(filepath.Join(w.root, "pnpm-workspace.yaml"))
	if err == nil {
		var c catalogs
		err = yaml.Unmarshal(raw, &c)
		if err != nil {
			return err
		}
		add(c)
	}
	return nil
}

// in is the reference to name in a catalog, like catalog:solid, if one has it.
func (w workspace) in(name string) (string, bool) {
	for _, c := range sortedKeys(w.catalogs) {
		if _, ok := w.catalogs[c][name]; ok {
			return "catalog:" + c, true
		}
	}
	return "", false
}

// known are the libraries the app uses: its catalogs and its front ends'.
func (f Front) known() (map[string]string, error) {
	w, err := f.workspace()
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, list := range w.catalogs {
		maps.Copy(out, list)
	}
	fronts := []Front{f}
	if app, ok := layout.FindApp(f.Dir); ok {
		fronts, err = List(app)
		if err != nil {
			return nil, err
		}
	}
	for _, other := range fronts {
		for name, version := range other.Dependencies {
			if !strings.HasPrefix(version, "workspace:") {
				out[name] = version
			}
		}
	}
	return out, nil
}

// Command is a command to run in the front end's folder.
type Command []string

// Install lists lib in the app's catalog, when it has one, and gives the
// commands that install it with the app's package manager, with its types when
// they come apart.
func (f Front) Install(ctx context.Context, lib Lib) ([]Command, error) {
	w, err := f.workspace()
	if err != nil {
		return nil, err
	}
	cmd, err := w.add(lib.Name, lib.version, false)
	if err != nil {
		return nil, err
	}
	out := []Command{cmd}
	if !lib.typed {
		types := "@types/" + strings.ReplaceAll(strings.TrimPrefix(lib.Name, "@"), "/", "__")
		m, err := latest(ctx, types)
		if errors.Is(err, errNoPackage) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		cmd, err = w.add(types, m.Version, true)
		if err != nil {
			return nil, err
		}
		out = append(out, cmd)
	}
	return out, nil
}

func (w workspace) add(name, version string, dev bool) (Command, error) {
	verb := "add"
	if w.manager == "npm" {
		verb = "install"
	}
	cmd := Command{w.manager, verb}
	if dev {
		cmd = append(cmd, "-D")
		if w.manager == "bun" {
			cmd[2] = "--dev"
		}
	}
	_, main := w.catalogs[""]
	ref, listed := w.in(name)
	switch {
	case listed && (w.manager == "bun" || w.manager == "pnpm"):
		name += "@" + ref
	case main && w.manager == "bun":
		// bun add --catalog would also sort the whole catalog.
		err := w.list(name, "^"+version)
		if err != nil {
			return nil, err
		}
		name += "@catalog:"
	case main && w.manager == "pnpm":
		cmd = append(cmd, "--save-catalog")
	}
	return append(cmd, name), nil
}

var mainCatalog = regexp.MustCompile(`"catalog"\s*:\s*\{([^{}]*?)(\s*)\}`)

// list adds a line at the end of the main catalog in package.json, and leaves
// the rest of the file as it is.
func (w workspace) list(name, version string) error {
	path := filepath.Join(w.root, "package.json")
	raw, err := os.ReadFile(path) //nolint:gosec // the app's own package.json
	if err != nil {
		return err
	}
	m := mainCatalog.FindSubmatchIndex(raw)
	if m == nil {
		return fmt.Errorf("%s: no catalog to add %s to", path, name)
	}
	body, end := string(raw[m[2]:m[3]]), string(raw[m[4]:m[5]])
	line := fmt.Sprintf("%q: %q", name, version)
	if _, after, ok := strings.CutLast(body, "\n"); ok {
		// Under the last one, as far in as it is.
		rest := after
		line = ",\n" + rest[:len(rest)-len(strings.TrimLeft(rest, " \t"))] + line
	} else if strings.TrimSpace(body) != "" {
		line = ", " + line
	}
	out := string(raw[:m[3]]) + line + end + string(raw[m[5]:])
	w.catalogs[""][name] = version
	return os.WriteFile(path, []byte(out), 0o644) //nolint:gosec // keeps a package.json readable
}
