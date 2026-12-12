package scaffold

import (
	"bytes"
	"errors"
	"fmt"
	"go/format"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"text/template"

	"golang.org/x/mod/modfile"

	"github.com/TrieOH/ts/internal/layout"
)

// KitModule is the runtime kit every Backend requires.
const KitModule = "github.com/TrieOH/ts/kit"

// Parts are a Backend's optional parts (ADR-0025). The core is always on.
type Parts struct {
	Problems, DB, Auth, Jobs, Email, Cloudflare bool
}

// PartNames lists the parts in the order ts asks for them and prints them.
var PartNames = []string{"problems", "db", "auth", "jobs", "email", "cloudflare"}

// Set turns the named part on.
func (p *Parts) Set(name string) error {
	switch name {
	case "problems":
		p.Problems = true
	case "db":
		p.DB = true
	case "auth":
		p.Auth = true
	case "jobs":
		p.Jobs = true
	case "email":
		p.Email = true
	case "cloudflare":
		p.Cloudflare = true
	default:
		return fmt.Errorf("unknown part %q (%s)", name, strings.Join(PartNames, ", "))
	}
	return nil
}

var backendName = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

// backendData fills the backend templates.
type backendData struct {
	Parts

	Name      string // folder, binary and Worker prefix: shopd
	Title     string // in prose and APP_NAME: Shopd
	Upper     string // the Worker's container binding: SHOPD
	EnvPrefix string // the Postgres variables' prefix: SHOPD_
	Module    string

	// cloudflare: from cloudflare/ to the workspace root, the image's
	// build context; the shared container budget's KV namespace.
	BuildContext string
	BudgetKV     string

	Docker dockerData
}

// dockerData is the Dockerfile's view of the workspace, paths relative to
// its root: the image builds from there with go.work.
type dockerData struct {
	Work        string   // go.work, and go.work.sum when there is one
	Mods        []string // the dependency layer: every module's go.mod and go.sum
	Sources     []string // the source layer: every module but the other Backends
	Self        string   // this Backend
	Healthcheck string   // the probe's package, when the workspace has one
}

// Workspace is the go.work a new Backend joins.
type Workspace struct {
	Root string // the folder holding go.work
	file *modfile.WorkFile
	kit  string // the kit's folder, a module of the workspace
}

// FindWorkspace walks up from dir to the first go.work and finds the kit
// among its modules. Until ts is published a Backend takes the kit from a
// checkout, so a new one needs a workspace that uses it.
func FindWorkspace(dir string) (*Workspace, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	for d := abs; ; d = filepath.Dir(d) {
		raw, err := os.ReadFile(filepath.Join(d, "go.work")) //nolint:gosec // the workspace's own go.work
		if err == nil {
			return parseWorkspace(d, raw)
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if filepath.Dir(d) == d {
			return nil, fmt.Errorf("%s: no go.work here or above; a new Backend joins a Go workspace that uses %s (ts new app makes one)", abs, KitModule)
		}
	}
}

func parseWorkspace(root string, raw []byte) (*Workspace, error) {
	wf, err := modfile.ParseWork(filepath.Join(root, "go.work"), raw, nil)
	if err != nil {
		return nil, err
	}
	w := &Workspace{Root: root, file: wf}
	for _, u := range wf.Use {
		dir := u.Path
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(root, dir)
		}
		mod, err := layout.Module(dir)
		if err == nil && mod == KitModule {
			w.kit = dir
		}
	}
	if w.kit == "" {
		return nil, fmt.Errorf("%s uses no %s module", filepath.Join(root, "go.work"), KitModule)
	}
	return w, nil
}

// modules lists the workspace's module folders, relative to its root with
// forward slashes, in go.work's order.
func (w *Workspace) modules() []string {
	out := make([]string, 0, len(w.file.Use))
	for _, u := range w.file.Use {
		p := u.Path
		if filepath.IsAbs(p) {
			r, err := filepath.Rel(w.Root, p)
			if err == nil {
				p = r
			}
		}
		out = append(out, path.Clean(filepath.ToSlash(p)))
	}
	return out
}

// NewBackend writes a Backend at dir: the core and the parts asked for, and
// with problems the repo's shared problems file when it has none. It
// returns the files it wrote, relative to dir. The caller then adds dir to
// the workspace, generates and tidies it (ts new backend does).
func NewBackend(w *Workspace, dir, module string, parts Parts) ([]string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	name := filepath.Base(dir)
	if !backendName.MatchString(name) {
		return nil, fmt.Errorf("backend name %q: one lowercase word, letters and digits, like shopd", name)
	}
	if module == "" {
		module = name
	}
	_, err = os.Stat(dir)
	if err == nil {
		return nil, fmt.Errorf("%s already exists", dir)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	self, err := filepath.Rel(w.Root, dir)
	if err != nil || strings.HasPrefix(self, "..") {
		return nil, fmt.Errorf("%s is outside the workspace at %s", dir, w.Root)
	}
	shared := filepath.Join(dir, layout.SharedProblemsFile)
	writeShared := false
	if parts.Problems {
		writeShared, err = checkSharedProblems(shared, parts.Auth)
		if err != nil {
			return nil, err
		}
	}
	d := backendData{
		Parts:     parts,
		Name:      name,
		Title:     strings.ToUpper(name[:1]) + name[1:],
		Upper:     strings.ToUpper(name),
		EnvPrefix: strings.ToUpper(name) + "_",
		Module:    module,
		BudgetKV:  budgetKV(filepath.Dir(dir)),
	}
	d.BuildContext, err = filepath.Rel(filepath.Join(dir, layout.CloudflareDir), w.Root)
	if err != nil {
		return nil, err
	}
	d.Docker, err = dockerfileData(w, filepath.ToSlash(self), parts.Problems)
	if err != nil {
		return nil, err
	}
	files, err := renderParts(d)
	if err != nil {
		return nil, err
	}
	files["go.mod"], err = goMod(w, dir, module)
	if err != nil {
		return nil, err
	}
	if writeShared {
		files[layout.SharedProblemsFile], err = renderFile("templates/backend/shared-problems.yml.tmpl", d)
		if err != nil {
			return nil, err
		}
	}
	written := make([]string, 0, len(files))
	for rel, src := range files {
		p := filepath.Join(dir, rel)
		err = os.MkdirAll(filepath.Dir(p), 0o750)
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

// renderParts renders the core and the parts that are on. email has no
// files of its own, only lines in the core's.
func renderParts(d backendData) (map[string][]byte, error) {
	files := map[string][]byte{}
	for _, part := range []struct {
		name string
		on   bool
	}{
		{"core", true},
		{"problems", d.Problems},
		{"db", d.DB},
		{"jobs", d.Jobs},
		{"cloudflare", d.Cloudflare},
	} {
		if !part.on {
			continue
		}
		err := renderPart(part.name, d, files)
		if err != nil {
			return nil, err
		}
	}
	// .example.env: the core's lines, then a block per part (ts add <part>
	// appends the same block).
	env := files[".example.env"]
	for _, part := range []struct {
		name string
		on   bool
	}{{"jobs", d.Jobs}, {"db", d.DB}, {"auth", d.Auth}, {"email", d.Email}} {
		if !part.on {
			continue
		}
		block, err := renderFile("templates/backend/env/"+part.name+".env.tmpl", d)
		if err != nil {
			return nil, err
		}
		env = append(append(env, '\n'), block...)
	}
	files[".example.env"] = env
	return files, nil
}

// renderPart renders every template of a part into files, keyed by the
// path it takes in the Backend: cmd/main.go goes to cmd/<name>/, and a
// dot- prefix is a leading dot (embed skips dotfiles).
func renderPart(part string, d backendData, files map[string][]byte) error {
	base := "templates/backend/" + part
	return fs.WalkDir(templates, base, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		rel := strings.TrimSuffix(strings.TrimPrefix(p, base+"/"), ".tmpl")
		if rel == "cmd/main.go" {
			rel = "cmd/" + d.Name + "/main.go"
		}
		dirName, file := path.Split(rel)
		if rest, ok := strings.CutPrefix(file, "dot-"); ok {
			rel = dirName + "." + rest
		}
		src, err := renderFile(p, d)
		if err != nil {
			return err
		}
		files[filepath.FromSlash(rel)] = src
		return nil
	})
}

// renderFile fills one embedded template; Go comes out gofmt'd.
func renderFile(name string, d any) ([]byte, error) {
	t, err := template.ParseFS(templates, name)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	err = t.Execute(&b, d)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if strings.HasSuffix(name, ".go.tmpl") {
		out, err := format.Source(b.Bytes())
		if err != nil {
			return nil, fmt.Errorf("%s: %w\n%s", name, err, b.String())
		}
		return out, nil
	}
	return b.Bytes(), nil
}

// goMod is the new Backend's go.mod: the kit from the workspace's checkout,
// replaced by its folder along with the kit's own folder replaces (a
// dependency's replaces don't apply to its importers, and go mod tidy
// ignores go.work).
func goMod(w *Workspace, dir, module string) ([]byte, error) {
	goVersion := "1.27"
	if w.file.Go != nil {
		goVersion = w.file.Go.Version
	}
	relTo := func(abs string) (string, error) {
		r, err := filepath.Rel(dir, abs)
		return filepath.ToSlash(r), err
	}
	kitRel, err := relTo(w.kit)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "module %s\n\ngo %s\n\nrequire %s v0.0.0\n", module, goVersion, KitModule)
	raw, err := os.ReadFile(filepath.Join(w.kit, "go.mod"))
	if err != nil {
		return nil, err
	}
	kitMod, err := modfile.Parse("go.mod", raw, nil)
	if err != nil {
		return nil, err
	}
	for _, r := range kitMod.Replace {
		to := r.New.Path
		if modfile.IsDirectoryPath(to) {
			if !filepath.IsAbs(to) {
				to = filepath.Join(w.kit, to)
			}
			to, err = relTo(to)
			if err != nil {
				return nil, err
			}
		} else if r.New.Version != "" {
			to += " " + r.New.Version
		}
		fmt.Fprintf(&b, "\nreplace %s => %s\n", r.Old.Path, to)
	}
	fmt.Fprintf(&b, "\nreplace %s => %s\n", KitModule, kitRel)
	return []byte(b.String()), nil
}

// dockerfileData lists what the Dockerfile copies: every workspace module's
// go.mod (go.work names them all), the sources of every module that isn't
// another Backend, and this Backend.
func dockerfileData(w *Workspace, self string, problems bool) (dockerData, error) {
	d := dockerData{Work: "go.work", Self: self}
	if exists(filepath.Join(w.Root, "go.work.sum")) {
		d.Work += " go.work.sum"
	}
	var libs, backends []string
	for _, m := range w.modules() {
		if strings.HasPrefix(m, "../") {
			continue // outside the build context
		}
		if isBackend(filepath.Join(w.Root, m)) {
			backends = append(backends, m)
		} else {
			libs = append(libs, m)
		}
	}
	backends = append(backends, self)
	slices.Sort(backends)
	for _, m := range slices.Concat(libs, backends) {
		line := m + "/go.mod"
		if m == self || exists(filepath.Join(w.Root, m, "go.sum")) {
			line += " " + m + "/go.sum"
		}
		d.Mods = append(d.Mods, line+" ./"+m+"/")
	}
	for _, m := range libs {
		if slices.ContainsFunc(libs, func(o string) bool { return strings.HasPrefix(m, o+"/") }) {
			continue // copied with the folder around it
		}
		d.Sources = append(d.Sources, m+"/ ./"+m+"/")
		if d.Healthcheck == "" {
			if exists(filepath.Join(w.Root, m, "healthcheck", "main.go")) {
				mod, err := layout.Module(filepath.Join(w.Root, m))
				if err != nil {
					return d, err
				}
				d.Healthcheck = mod + "/healthcheck"
			}
		}
	}
	d.Sources = append(d.Sources, self+"/ ./"+self+"/")
	if problems {
		p := path.Clean(path.Join(self, filepath.ToSlash(layout.SharedProblemsFile)))
		d.Sources = append(d.Sources, p+" ./"+p)
	}
	return d, nil
}

func isBackend(dir string) bool { return exists(filepath.Join(dir, layout.SpecFile)) }

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// AddToDockerfiles adds the Backend's go.mod to the dependency layer of
// every other Backend's Dockerfile in the workspace, after its last go.mod
// line: their go mod download reads go.work, which now names it. It
// returns the Dockerfiles it changed, and with ErrWireByHand the ones whose
// shape it didn't recognize.
func AddToDockerfiles(w *Workspace, self string) ([]string, error) {
	self = path.Clean(filepath.ToSlash(self))
	line := "COPY " + self + "/go.mod " + self + "/go.sum ./" + self + "/"
	goModLine := regexp.MustCompile(`^COPY \S+/go\.mod `)
	var changed, byHand []string
	for _, m := range w.modules() {
		if m == self || !isBackend(filepath.Join(w.Root, m)) {
			continue
		}
		p := filepath.Join(w.Root, m, "Dockerfile")
		raw, err := os.ReadFile(p) //nolint:gosec // a Backend's own Dockerfile
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return changed, err
		}
		lines := strings.Split(string(raw), "\n")
		if slices.Contains(lines, line) {
			continue
		}
		last := -1
		for i, l := range lines {
			if goModLine.MatchString(l) {
				last = i
			}
		}
		if last < 0 {
			byHand = append(byHand, m+"/Dockerfile")
			continue
		}
		lines = slices.Insert(lines, last+1, line)
		err = os.WriteFile(p, []byte(strings.Join(lines, "\n")), 0o644) //nolint:gosec // source, readable like the rest of the tree
		if err != nil {
			return changed, err
		}
		changed = append(changed, m+"/Dockerfile")
	}
	if len(byHand) > 0 {
		return changed, fmt.Errorf("%w: add this line to the dependency layer of %s:\n%s", ErrWireByHand, strings.Join(byHand, ", "), line)
	}
	return changed, nil
}

// budgetKV is the container budget's KV namespace, shared by every Worker:
// taken from a sibling Backend's wrangler.jsonc, or a placeholder.
func budgetKV(parent string) string {
	matches, _ := filepath.Glob(filepath.Join(parent, "*", layout.CloudflareDir, "wrangler.jsonc"))
	id := regexp.MustCompile(`"binding":\s*"BUDGET",\s*"id":\s*"([^"]+)"`)
	for _, m := range matches {
		raw, err := os.ReadFile(m) //nolint:gosec // a sibling Backend's Worker config
		if err != nil {
			continue
		}
		if sub := id.FindSubmatch(raw); sub != nil {
			return string(sub[1])
		}
	}
	return "REPLACE-WITH-THE-BUDGET-KV-NAMESPACE-ID"
}

// The shared problems the generated problems package answers with: always,
// and with the auth part.
var (
	sharedSlugs = []string{"not-found", "validation", "batch-failed", "insufficient-role", "rate-limited", "not-implemented", "internal-server-error"}
	authSlugs   = []string{"unauthenticated", "invalid-token", "token-expired", "invalid-api-key", "api-keys-not-accepted", "email-not-verified", "identity-unavailable"}
)

// checkSharedProblems reports whether the repo's shared problems file is
// missing (so the new Backend writes it); when it exists, it must declare
// every shared problem the parts need.
func checkSharedProblems(p string, auth bool) (bool, error) {
	raw, err := os.ReadFile(p) //nolint:gosec // the repo's shared problems
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	want := sharedSlugs
	if auth {
		want = slices.Concat(sharedSlugs, authSlugs)
	}
	var missing []string
	for _, slug := range want {
		if !regexp.MustCompile(`(?m)^\s+slug:\s*` + regexp.QuoteMeta(slug) + `\s*$`).Match(raw) {
			missing = append(missing, slug)
		}
	}
	if len(missing) > 0 {
		return false, fmt.Errorf("%s lacks the shared problems %s, which the generated problems package answers with", p, strings.Join(missing, ", "))
	}
	return false, nil
}
