package scaffold

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"text/template"

	"golang.org/x/mod/modfile"
)

// DefaultKitVersion is the published version of KitModule used when no local
// kit checkout is configured.
const DefaultKitVersion = "v0.1.0"

var goVersionPattern = regexp.MustCompile(`^\d+\.\d+(\.\d+)?$`)

// KitVersion returns the version of KitModule this ts binary was built against,
// falling back to DefaultKitVersion.
func KitVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range info.Deps {
			if dep.Path == KitModule && dep.Version != "" && dep.Version != "(devel)" && dep.Version != "v0.0.0" {
				return dep.Version
			}
		}
	}
	return DefaultKitVersion
}

func defaultGoVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		if v, ok := strings.CutPrefix(info.GoVersion, "go"); ok && goVersionPattern.MatchString(v) {
			return v
		}
	}
	return "1.27"
}

// appData fills the app templates. Their delimiters are [[ ]], since the
// justfile's own are {{ }}.
type appData struct {
	Name    string // the repo's folder
	Title   string
	Backend string // the first Backend, api/<Backend>
	Go      string // go.work's go version
	Kit     string // the kit's folder, relative to the repo (empty when using published kit)
	TSSrc   string // the ts module's folder (the kit's parent), relative to the repo (empty when using published kit)
}

// FindApp walks up from dir to the app around it: the first folder with
// both the go.work and the justfile ts new app writes. An app is the outer
// structure of every repo ts makes, even one with a single backend.
func FindApp(dir string) (string, bool) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	for d := abs; ; d = filepath.Dir(d) {
		if exists(filepath.Join(d, "go.work")) && exists(filepath.Join(d, "justfile")) {
			return d, true
		}
		if filepath.Dir(d) == d {
			return "", false
		}
	}
}

// FindKit finds a local kit checkout among the go.work modules around dir.
func FindKit(dir string) (string, error) {
	w, err := FindWorkspace(dir)
	if err != nil {
		return "", fmt.Errorf("%w; or name the kit with --kit", err)
	}
	if w.kit == "" {
		return "", fmt.Errorf("%s uses no local %s module; pass --kit to use a local checkout", filepath.Join(w.Root, "go.work"), KitModule)
	}
	return w.kit, nil
}

// NewApp writes a repo at dir: a go.work, a justfile, a README and a
// .gitignore. backend names the first Backend, which the caller then makes in
// api/<backend> (ts new app does). When kit is empty, the repo uses the
// published kit module; when kit is a local checkout path, go.work uses it and
// the justfile builds ts from its parent. It returns the files it wrote,
// relative to dir.
func NewApp(dir, kit, backend string) ([]string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	err = CheckBackendName(backend)
	if err != nil {
		return nil, fmt.Errorf("%w (name it with --backend)", err)
	}
	_, err = os.Stat(dir)
	if err == nil {
		return nil, fmt.Errorf("%s already exists", dir)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	goVersion := defaultGoVersion()
	name := filepath.Base(dir)
	d := appData{
		Name:    name,
		Title:   strings.ToUpper(name[:1]) + name[1:],
		Backend: backend,
		Go:      goVersion,
	}
	if kit != "" {
		kit, err = filepath.Abs(kit)
		if err != nil {
			return nil, err
		}
		d.Go, err = kitGo(kit)
		if err != nil {
			return nil, err
		}
		d.Kit, err = relPath(dir, kit)
		if err != nil {
			return nil, err
		}
		d.TSSrc, err = relPath(dir, filepath.Dir(kit))
		if err != nil {
			return nil, err
		}
	}

	files, err := appFiles(d)
	if err != nil {
		return nil, err
	}
	files[ComposeFile] = []byte(composeHeader)
	return writeFiles(dir, files)
}

// kitGo checks that kit is the kit module inside a ts checkout (the
// justfile builds ts from its parent) and returns its go version.
func kitGo(kit string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(kit, "go.mod")) //nolint:gosec // the kit's go.mod
	if err != nil {
		return "", fmt.Errorf("the kit at %s: %w", kit, err)
	}
	mod, err := modfile.Parse("go.mod", raw, nil)
	if err != nil {
		return "", err
	}
	if mod.Module == nil || mod.Module.Mod.Path != KitModule {
		return "", fmt.Errorf("%s isn't %s", kit, KitModule)
	}
	if !exists(filepath.Join(filepath.Dir(kit), "cmd", "ts", "main.go")) {
		return "", fmt.Errorf("the kit at %s isn't inside a ts checkout (no cmd/ts next to it)", kit)
	}
	if mod.Go == nil {
		return "1.27", nil
	}
	return mod.Go.Version, nil
}

// appFiles renders the app templates, keyed by their path in the repo (a
// dot- prefix is a leading dot).
func appFiles(d appData) (map[string][]byte, error) {
	base := "templates/app"
	files := map[string][]byte{}
	err := fs.WalkDir(templates, base, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		rel := strings.TrimSuffix(strings.TrimPrefix(p, base+"/"), ".tmpl")
		dirName, file := path.Split(rel)
		if rest, ok := strings.CutPrefix(file, "dot-"); ok {
			rel = dirName + "." + rest
		}
		src, err := renderDelims(p, d, "[[", "]]")
		if err != nil {
			return err
		}
		files[filepath.FromSlash(rel)] = src
		return nil
	})
	return files, err
}

// writeFiles writes files below dir and returns their paths, sorted.
func writeFiles(dir string, files map[string][]byte) ([]string, error) {
	written := make([]string, 0, len(files))
	for rel, src := range files {
		p := filepath.Join(dir, rel)
		err := os.MkdirAll(filepath.Dir(p), 0o750)
		if err != nil {
			return written, err
		}
		err = os.WriteFile(p, src, 0o644) //nolint:gosec // source, readable like the rest of the tree
		if err != nil {
			return written, err
		}
		written = append(written, rel)
	}
	slices.Sort(written)
	return written, nil
}

// relPath is target as written from the folder from, with forward
// slashes: relative, unless the two share nothing but the filesystem's
// root, where a relative path would only climb to it.
func relPath(from, target string) (string, error) {
	r, err := filepath.Rel(from, target)
	if err != nil {
		return "", err
	}
	up := from
	for seg := range strings.SplitSeq(filepath.ToSlash(r), "/") {
		if seg != ".." {
			break
		}
		up = filepath.Dir(up)
	}
	if filepath.Dir(up) == up {
		return filepath.ToSlash(target), nil
	}
	return filepath.ToSlash(r), nil
}

// renderDelims fills one embedded template with the given delimiters.
func renderDelims(name string, d any, left, right string) ([]byte, error) {
	t, err := template.New(path.Base(name)).Delims(left, right).ParseFS(templates, name)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	err = t.Execute(&b, d)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return b.Bytes(), nil
}
