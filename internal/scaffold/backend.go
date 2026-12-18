package scaffold

import (
	"bytes"
	"errors"
	"fmt"
	"go/format"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"text/template"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"

	"github.com/TrieOH/ts/internal/layout"
)

// KitModule is the runtime kit every Backend requires.
const KitModule = layout.KitModule

// Parts are a Backend's optional parts (ADR-0025). The core is always on.
type Parts struct { //nolint:recvcheck // only Set changes it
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

// CheckBackendName says what's wrong with a backend name, or nil.
func CheckBackendName(name string) error {
	if !backendName.MatchString(name) {
		return fmt.Errorf("backend name %q: one lowercase word: start with a lowercase letter, then lowercase letters or digits, like shopd", name)
	}
	if token.IsKeyword(name) {
		return fmt.Errorf("backend name %q: Go keyword; pick another name", name)
	}
	return nil
}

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

// ErrNoWorkspace is returned by FindWorkspace when no go.work exists in dir or above.
var ErrNoWorkspace = errors.New("no go.work here or above")

// Workspace is the go.work a new Backend joins.
type Workspace struct {
	Root string // the folder holding go.work
	file *modfile.WorkFile
	kit  string // the local kit's folder, when go.work uses one
}

// FindWorkspace walks up from dir to the first go.work and records the local
// kit among its modules, if any.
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
			return nil, fmt.Errorf("%s: %w", abs, ErrNoWorkspace)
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

// BackendOptions configures NewBackend.
type BackendOptions struct {
	Name   string // backend name; defaults to filepath.Base(dir)
	Module string // Go module path; defaults to Name
	Kit    string // optional local kit folder; overrides workspace kit if set
	Parts  Parts
}

func checkBackendDir(dir string) error {
	stat, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !stat.IsDir() {
		return fmt.Errorf("%s already exists and is not a directory", dir)
	}
	if exists(filepath.Join(dir, layout.SpecFile)) {
		return fmt.Errorf("%s already exists in %s", layout.SpecFile, dir)
	}
	if exists(filepath.Join(dir, "go.mod")) {
		return fmt.Errorf("go.mod already exists in %s", dir)
	}
	return nil
}

func resolveLocalKit(kit string) (string, error) {
	if kit == "" {
		return "", nil
	}
	kit, err := filepath.Abs(kit)
	if err != nil {
		return "", err
	}
	mod, err := layout.Module(kit)
	if err != nil || mod != KitModule {
		return "", fmt.Errorf("%s isn't %s", kit, KitModule)
	}
	return kit, nil
}

// NewBackend writes a Backend at dir: the core and the parts asked for, and
// with problems the repo's shared problems file when it has none (or inline
// into problems.yml for a standalone backend). When w is nil, a standalone
// Backend module is created without joining a go.work workspace. It returns
// the files it wrote, relative to dir.
func NewBackend(w *Workspace, dir string, opts BackendOptions) ([]string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	name := opts.Name
	if name == "" {
		name = filepath.Base(dir)
	}
	err = CheckBackendName(name)
	if err != nil {
		return nil, err
	}
	module := opts.Module
	if module == "" {
		module = name
	}
	err = checkBackendDir(dir)
	if err != nil {
		return nil, err
	}
	kit, err := resolveLocalKit(opts.Kit)
	if err != nil {
		return nil, err
	}
	parts := opts.Parts
	var self string
	if w != nil {
		self, err = filepath.Rel(w.Root, dir)
		if err != nil || strings.HasPrefix(self, "..") {
			return nil, fmt.Errorf("%s is outside the workspace at %s", dir, w.Root)
		}
	}
	sharedPath, writeShared, inlineShared, err := planSharedProblems(w, dir, self, parts)
	if err != nil {
		return nil, err
	}
	d, err := makeBackendData(w, dir, self, name, module, parts, sharedPath)
	if err != nil {
		return nil, err
	}
	files, err := renderParts(d)
	if err != nil {
		return nil, err
	}
	err = addBackendExtras(files, w, dir, module, kit, d, writeShared, inlineShared)
	if err != nil {
		return nil, err
	}
	return writeFiles(dir, files)
}

func addBackendExtras(files map[string][]byte, w *Workspace, dir, module, kit string, d backendData, writeShared, inlineShared bool) error {
	var err error
	files["go.mod"], err = goMod(w, dir, module, kit)
	if err != nil {
		return err
	}
	if w == nil && !exists(filepath.Join(dir, ".gitignore")) {
		files[".gitignore"], err = renderFile("templates/backend/standalone-gitignore.tmpl", d)
		if err != nil {
			return err
		}
	}
	if writeShared || inlineShared {
		target := layout.SharedProblemsFile
		if inlineShared {
			target = layout.ProblemsFile
		}
		files[target], err = renderFile("templates/backend/shared-problems.yml.tmpl", d)
		if err != nil {
			return err
		}
	}
	return nil
}

func planSharedProblems(w *Workspace, dir, self string, parts Parts) (sharedPath string, writeShared, inlineShared bool, err error) {
	if !parts.Problems {
		return "", false, false, nil
	}
	found, ok, err := layout.FindSharedProblems(dir)
	if err != nil {
		return "", false, false, err
	}
	if ok {
		err = checkSharedProblems(found, parts.Auth)
		if err != nil {
			return "", false, false, err
		}
		return found, false, false, nil
	}
	// For standalone backends (no workspace) or a backend at workspace root,
	// avoid writing ../problems.yml outside the repo; inline the shared
	// problems into problems.yml instead.
	if w == nil || self == "." {
		return "", false, true, nil
	}
	return filepath.Clean(filepath.Join(dir, layout.SharedProblemsFile)), true, false, nil
}

func makeBackendData(w *Workspace, dir, self, name, module string, parts Parts, sharedPath string) (backendData, error) {
	d := backendData{
		Parts:     parts,
		Name:      name,
		Title:     strings.ToUpper(name[:1]) + name[1:],
		Upper:     strings.ToUpper(name),
		EnvPrefix: strings.ToUpper(name) + "_",
		Module:    module,
		BudgetKV:  budgetKV(filepath.Dir(dir)),
	}
	if w == nil {
		d.BuildContext = ".."
		d.Docker = dockerfileDataStandalone()
		return d, nil
	}
	var err error
	d.BuildContext, err = filepath.Rel(filepath.Join(dir, layout.CloudflareDir), w.Root)
	if err != nil {
		return d, err
	}
	var sharedInWork string
	if sharedPath != "" {
		rel, relErr := filepath.Rel(w.Root, sharedPath)
		if relErr == nil && !strings.HasPrefix(rel, "..") {
			sharedInWork = path.Clean(filepath.ToSlash(rel))
		}
	}
	d.Docker, err = dockerfileData(w, filepath.ToSlash(self), sharedInWork)
	return d, err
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
	files[".example.env"] = []byte(alignEnv(string(env)))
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

// goMod is the new Backend's go.mod: when a local kit checkout is in use
// (via kit or the workspace's go.work), it replaces the kit with its folder
// along with the kit's own folder replaces; otherwise it requires the
// published kit version.
func goMod(w *Workspace, dir, module, kit string) ([]byte, error) {
	goVersion := defaultGoVersion()
	if w != nil && w.file.Go != nil {
		goVersion = w.file.Go.Version
	}
	if kit == "" && w != nil {
		kit = w.kit
	}
	if kit == "" {
		out := fmt.Appendf(nil, "module %s\n\ngo %s\n\nrequire %s %s\n", module, goVersion, KitModule, KitVersion())
		if v := tsRelease(); v != "" {
			out = fmt.Appendf(out, "\nrequire %s %s\n\ntool %s\n", TSModule, v, TSTool)
		}
		return out, nil
	}
	relTo := func(abs string) (string, error) { return relPath(dir, abs) }
	kitRel, err := relTo(kit)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "module %s\n\ngo %s\n\nrequire %s v0.0.0\n", module, goVersion, KitModule)
	raw, err := os.ReadFile(filepath.Join(kit, "go.mod")) //nolint:gosec // the kit's go.mod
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
				to = filepath.Join(kit, to)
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
	// ts itself from the same checkout, so go tool ts runs the ts being
	// worked on.
	tsRel, err := relTo(filepath.Dir(kit))
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(&b, "\nrequire %s v0.0.0\n\nreplace %s => %s\n\ntool %s\n", TSModule, TSModule, tsRel, TSTool)
	return []byte(b.String()), nil
}

// TSModule is ts's own module, which a Backend pins as a tool (go tool ts)
// so everyone on the repo runs the same ts.
const (
	TSModule = "github.com/TrieOH/ts"
	TSTool   = TSModule + "/cmd/ts"
)

// TSVersion is the running ts's version; main sets it.
var TSVersion string

// tsRelease is TSVersion when it is a version a go.mod can require, or
// empty for a development build, which then pins the latest release with
// go get -tool (see PinTool).
func tsRelease() string {
	// A local build is stamped with a pseudo-version (+dirty when changed),
	// which no proxy serves.
	if semver.IsValid(TSVersion) && semver.Build(TSVersion) == "" && !module.IsPseudoVersion(TSVersion) {
		return TSVersion
	}
	return ""
}

// PinsTool reports whether the Backend's go.mod already has ts as a tool.
func PinsTool(dir string) (bool, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "go.mod")) //nolint:gosec // the Backend's own go.mod
	if err != nil {
		return false, err
	}
	mod, err := modfile.ParseLax("go.mod", raw, nil)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(mod.Tool, func(t *modfile.Tool) bool { return t.Path == TSTool }), nil
}

// dockerfileDataStandalone is the Dockerfile's view for a standalone Backend
// module (no go.work): the image builds from the Backend folder itself.
func dockerfileDataStandalone() dockerData {
	return dockerData{
		Mods:    []string{"go.mod go.sum ./"},
		Sources: []string{". ./"},
	}
}

// dockerfileData lists what the Dockerfile copies: every workspace module's
// go.mod (go.work names them all), the sources of every module that isn't
// another Backend, and this Backend.
func dockerfileData(w *Workspace, self, sharedProblems string) (dockerData, error) {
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
	if sharedProblems != "" {
		d.Sources = append(d.Sources, sharedProblems+" ./"+sharedProblems)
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

// checkSharedProblems checks that the repo's shared problems file declares
// every shared problem the parts need.
func checkSharedProblems(p string, auth bool) error {
	raw, err := os.ReadFile(p) //nolint:gosec // the repo's shared problems
	if err != nil {
		return err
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
		return fmt.Errorf("%s lacks the shared problems %s, which the generated problems package answers with", p, strings.Join(missing, ", "))
	}
	return nil
}
