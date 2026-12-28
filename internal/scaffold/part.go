package scaffold

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/tools/go/ast/astutil"

	"github.com/TrieOH/ts/internal/layout"
)

// PartResult is what AddPart did: the files it wrote and edited, and what
// it left to do by hand (lines to paste where the shape wasn't the one it
// knows, or files it doesn't edit, like the Worker's config).
type PartResult struct {
	Wrote, Edited []string
	ByHand        []string
}

// The Go files ts add <part> edits, relative to the Backend's root.
const (
	configDir = "internal/config"
	buildDir  = layout.AppDir
)

// DetectParts reads which parts the Backend at root has on, by convention
// (there is no manifest): problems.yml, db/, the spec's security schemes,
// the modules main.go lists, internal/jobs, cloudflare/.
func DetectParts(root string) (Parts, error) {
	var p Parts
	var err error
	p.Problems, err = layout.HasProblems(root)
	if err != nil {
		return p, err
	}
	p.DB, err = layout.HasDB(root)
	if err != nil {
		return p, err
	}
	p.Cloudflare, err = layout.HasCloudflare(root)
	if err != nil {
		return p, err
	}
	main, err := mainFile(root)
	if err != nil {
		return p, err
	}
	src, err := os.ReadFile(main) //nolint:gosec // the Backend's own main.go
	if err != nil {
		return p, err
	}
	p.Auth = bytes.Contains(src, []byte("identityx.Module("))
	p.Email = bytes.Contains(src, []byte("email.Module("))
	p.Jobs = bytes.Contains(src, []byte("jobs.Module(")) || exists(filepath.Join(root, "internal", "jobs"))
	return p, nil
}

// mainFile is the Backend's server cmd/<name>/main.go. When a backend has
// companion binaries under cmd/ (e.g. a CLI alongside the server), it picks
// the one that calls backend.Run, falling back to cmd/<backend>/main.go.
func mainFile(root string) (string, error) {
	matches, err := filepath.Glob(filepath.Join(root, "cmd", "*", "main.go"))
	if err != nil {
		return "", err
	}
	if len(matches) == 0 {
		return "", fmt.Errorf("%s: want one cmd/<name>/main.go, found 0", root)
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	var servers []string
	for _, m := range matches {
		src, err := os.ReadFile(m) //nolint:gosec // the Backend's own cmd/*/main.go
		if err == nil && bytes.Contains(src, []byte("backend.Run(")) {
			servers = append(servers, m)
		}
	}
	if len(servers) == 1 {
		return servers[0], nil
	}
	byName := filepath.Join(root, "cmd", filepath.Base(root), "main.go")
	if slices.Contains(matches, byName) {
		return byName, nil
	}
	return "", fmt.Errorf("%s: want one server cmd/<name>/main.go calling backend.Run, found %d binaries under cmd/", root, len(matches))
}

// AddPart turns a part on in the Backend at root: the part's own files, the
// lines it needs in main.go, internal/config, internal/app and the spec,
// and its block in .example.env. Where a file doesn't have the shape it
// knows, it leaves the file alone and lists the lines in ByHand. The
// caller generates and tidies afterwards (ts add <part> does).
func AddPart(root, part string) (*PartResult, error) {
	on, err := DetectParts(root)
	if err != nil {
		return nil, err
	}
	var want Parts
	err = want.Set(part)
	if err != nil {
		return nil, err
	}
	if partOn(on, part) {
		return nil, fmt.Errorf("the %s part is already on", part)
	}
	err = on.Set(part)
	if err != nil {
		return nil, err
	}
	d, err := existingData(root, on)
	if err != nil {
		return nil, err
	}
	a := &adder{root: root, d: d, res: &PartResult{}}
	switch part {
	case "problems":
		err = a.problems()
	case "db":
		err = a.db()
	case "auth":
		err = a.auth()
	case "jobs":
		err = a.jobs()
	case "email":
		err = a.email()
	case "cloudflare":
		err = a.cloudflare()
	}
	return a.res, err
}

func partOn(p Parts, name string) bool {
	switch name {
	case "problems":
		return p.Problems
	case "db":
		return p.DB
	case "auth":
		return p.Auth
	case "jobs":
		return p.Jobs
	case "email":
		return p.Email
	default:
		return p.Cloudflare
	}
}

// existingData fills the backend templates from a Backend that exists.
func existingData(root string, parts Parts) (backendData, error) {
	name := filepath.Base(root)
	module, err := layout.Module(root)
	if err != nil {
		return backendData{}, err
	}
	d := backendData{
		Parts:     parts,
		Name:      name,
		Title:     strings.ToUpper(name[:1]) + name[1:],
		Upper:     strings.ToUpper(name),
		EnvPrefix: strings.ToUpper(name) + "_",
		Module:    module,
		BudgetKV:  budgetKV(filepath.Dir(root)),
	}
	d.BuildContext = "../.."
	if ws := workRoot(root); ws != "" {
		d.BuildContext, err = filepath.Rel(filepath.Join(root, layout.CloudflareDir), ws)
		if err != nil {
			return d, err
		}
	}
	return d, nil
}

// workRoot is the folder of the go.work above dir, or "" with none.
func workRoot(dir string) string {
	for d := dir; ; d = filepath.Dir(d) {
		if exists(filepath.Join(d, "go.work")) {
			return d
		}
		if filepath.Dir(d) == d {
			return ""
		}
	}
}

// adder turns one part on in one Backend.
type adder struct {
	root string
	d    backendData
	res  *PartResult
}

func (a *adder) problems() error {
	err := a.writePart("problems")
	if err != nil {
		return err
	}
	shared, hasShared, err := layout.FindSharedProblems(a.root)
	if err != nil {
		return err
	}
	if hasShared {
		err = checkSharedProblems(shared, a.d.Auth)
		if err != nil {
			return err
		}
	} else {
		src, err := renderFile("templates/backend/shared-problems.yml.tmpl", a.d)
		if err != nil {
			return err
		}
		err = a.write(layout.SharedProblemsFile, src)
		if err != nil {
			return err
		}
	}
	if a.d.Auth {
		err = a.editSpec(addBeforeHandler)
		if err != nil {
			return err
		}
	}
	err = a.editMain(func(e *goEdit) error {
		e.imports = append(e.imports, a.d.Module+"/"+layout.ProblemsDir)
		err := e.appField("Errors", "problems.Mapper(nil)")
		if err != nil {
			return err
		}
		err = e.appField("Problems", "problems.Docs")
		if err != nil {
			return err
		}
		err = e.appField("Operations", "problems.Operations")
		if err != nil {
			return err
		}
		return e.replaceCallArg("postgres", "Module", 1, "nil", "problems.Constraints()")
	})
	if err != nil {
		return err
	}
	sharedInWork := inWork(a.selfInWork(), layout.SharedProblemsFile)
	if hasShared {
		if wsRoot := workRoot(a.root); wsRoot != "" {
			rel, relErr := filepath.Rel(wsRoot, shared)
			if relErr == nil && !strings.HasPrefix(rel, "..") {
				sharedInWork = filepath.ToSlash(filepath.Clean(rel))
			}
		}
	}
	a.dockerfileAfterSelf(sharedInWork)
	return nil
}

func (a *adder) db() error {
	err := a.writePart("db")
	if err != nil {
		return err
	}
	constraints := "nil"
	if a.d.Problems {
		constraints = "problems.Constraints()"
	}
	err = a.editMain(func(e *goEdit) error {
		e.imports = append(e.imports, KitModule+"/backend/postgres", a.d.Module+"/db")
		return e.module("postgres", "postgres.Module(cfg.Postgres, "+constraints+", postgres.Migrations(\""+a.d.Name+"\", db.Migrations))")
	})
	if err != nil {
		return err
	}
	err = a.editConfig("Postgres", "Postgres libconfig.Postgres `envPrefix:\""+a.d.EnvPrefix+"\"`", "")
	if err != nil {
		return err
	}
	err = a.appendEnv("db")
	if err != nil {
		return err
	}
	a.dockerfileSQLC()
	if app, ok := FindApp(a.root); ok {
		changed, err := AddDBToCompose(app, a.root, a.d.Name)
		if err != nil {
			return err
		}
		if changed != "" {
			a.edited(filepath.Join("..", "..", ComposeFile))
		}
	}
	a.workerNote("the Postgres secrets ("+a.d.EnvPrefix+"POSTGRES_HOST, _PORT, _DB, _USER, _PASSWORD)", "")
	return nil
}

func (a *adder) auth() error {
	err := a.editSpec(func(f *yamlFile) error {
		err := addSecuritySchemes(f)
		if err != nil {
			return err
		}
		if a.d.Problems {
			err = addBeforeHandler(f)
			if err != nil {
				return err
			}
		}
		return addSecurity(f)
	})
	if err != nil {
		return err
	}
	if a.d.Problems {
		err = a.sharedAuthProblems()
		if err != nil {
			return err
		}
	}
	err = a.editMain(func(e *goEdit) error {
		e.imports = append(e.imports, KitModule+"/backend/identityx")
		return e.module("identityx", "identityx.Module(cfg.IdentityX)")
	})
	if err != nil {
		return err
	}
	err = a.editConfig("IdentityX", "IdentityX identityx.Config", KitModule+"/backend/identityx")
	if err != nil {
		return err
	}
	err = a.editBuild(func(e *goEdit) error { return e.authChains() })
	if err != nil {
		return err
	}
	err = a.editEnvHeaders()
	if err != nil {
		return err
	}
	err = a.appendEnv("auth")
	if err != nil {
		return err
	}
	a.workerNote("IDENTITY_X_API_KEY", `IDENTITY_X_URL ("https://api.identityx.trieoh.com"), IDENTITY_X_PROJECT_ID, and Authorization,X-API-KEY in CORS_ALLOWED_HEADERS`)
	return nil
}

// sharedAuthProblems adds the auth problems to the repo's shared problems
// file when it has none of them, before InsufficientRole as ts new backend
// writes them.
func (a *adder) sharedAuthProblems() error {
	p, ok, err := layout.FindSharedProblems(a.root)
	if err != nil {
		return err
	}
	if !ok {
		p = filepath.Join(a.root, layout.SharedProblemsFile)
	}
	err = checkSharedProblems(p, true)
	if err == nil {
		return nil
	}
	raw, readErr := os.ReadFile(p) //nolint:gosec // the repo's shared problems
	if readErr != nil {
		return readErr
	}
	declared, readErr := readProblems(p)
	if readErr != nil {
		return readErr
	}
	for _, slug := range authSlugs {
		if _, ok := declared[slug]; ok {
			return err // some but not all: not a shape to guess at
		}
	}
	d := a.d
	d.Auth = true
	full, err := renderFile("templates/backend/shared-problems.yml.tmpl", d)
	if err != nil {
		return err
	}
	const from, to = "\n    Unauthenticated:", "\n    InsufficientRole:"
	block := string(full[bytes.Index(full, []byte(from)):bytes.Index(full, []byte(to))])
	text := string(raw)
	at := strings.Index(text, to)
	if at < 0 {
		return fmt.Errorf("%s lacks the auth problems and has no InsufficientRole to put them before; copy them from ts new backend --problems --auth", p)
	}
	err = os.WriteFile(p, []byte(text[:at]+block+text[at:]), 0o644) //nolint:gosec // source, readable like the rest of the tree
	if err != nil {
		return err
	}
	rel := layout.SharedProblemsFile
	r, relErr := filepath.Rel(a.root, p)
	if relErr == nil {
		rel = r
	}
	a.edited(rel)
	return nil
}

func (a *adder) jobs() error {
	err := a.editMain(func(e *goEdit) error {
		e.imports = append(e.imports, KitModule+"/backend/jobs")
		return e.module("jobs", "jobs.Module(cfg.Jobs)")
	})
	if err != nil {
		return err
	}
	err = a.editConfig("Jobs", "Jobs libconfig.Jobs", "")
	if err != nil {
		return err
	}
	err = a.editBuild((*goEdit).startJobs)
	if err != nil {
		return err
	}
	err = a.appendEnv("jobs")
	if err != nil {
		return err
	}
	if a.d.Cloudflare {
		a.res.ByHand = append(a.res.ByHand, "cloudflare/: the Worker needs the jobs queues and triggers in wrangler.jsonc and the queue and scheduled handlers in src/index.ts, as ts new backend --jobs --cloudflare writes them")
	}
	return nil
}

func (a *adder) email() error {
	err := a.editMain(func(e *goEdit) error {
		e.imports = append(e.imports, KitModule+"/backend/email")
		return e.module("email", "email.Module(cfg.SMTP)")
	})
	if err != nil {
		return err
	}
	err = a.editConfig("SMTP", "SMTP libconfig.SMTP", "")
	if err != nil {
		return err
	}
	err = a.appendEnv("email")
	if err != nil {
		return err
	}
	a.workerNote("SMTP_USERNAME, SMTP_PASSWORD", `SMTP_HOST, SMTP_PORT, SMTP_FROM, SMTP_TLS and SMTP_MONTHLY_LIMIT`)
	return nil
}

func (a *adder) cloudflare() error {
	return a.writePart("cloudflare")
}

// writePart writes a part's files, refusing to overwrite any.
func (a *adder) writePart(part string) error {
	files := map[string][]byte{}
	err := renderPart(part, a.d, files)
	if err != nil {
		return err
	}
	rels := make([]string, 0, len(files))
	for rel := range files {
		if exists(filepath.Join(a.root, rel)) {
			return fmt.Errorf("%s already exists", rel)
		}
		rels = append(rels, rel)
	}
	slices.Sort(rels)
	for _, rel := range rels {
		err = a.write(rel, files[rel])
		if err != nil {
			return err
		}
	}
	return nil
}

func (a *adder) write(rel string, src []byte) error {
	p := filepath.Join(a.root, rel)
	err := os.MkdirAll(filepath.Dir(p), 0o750)
	if err != nil {
		return err
	}
	err = os.WriteFile(p, src, 0o644) //nolint:gosec // source, readable like the rest of the tree
	if err != nil {
		return err
	}
	a.res.Wrote = append(a.res.Wrote, rel)
	return nil
}

func (a *adder) edited(rel string) {
	if !slices.Contains(a.res.Edited, rel) {
		a.res.Edited = append(a.res.Edited, rel)
	}
}

// editMain runs edits on main.go and writes it.
func (a *adder) editMain(edits func(*goEdit) error) error {
	p, err := mainFile(a.root)
	if err != nil {
		return err
	}
	return a.editGo(p, edits)
}

// editBuild runs edits on the app package's file that holds Build.
func (a *adder) editBuild(edits func(*goEdit) error) error {
	p, err := findDecl(filepath.Join(a.root, buildDir), func(d ast.Decl) bool {
		fn, ok := d.(*ast.FuncDecl)
		return ok && fn.Recv == nil && fn.Name.Name == "Build"
	})
	if err != nil {
		return err
	}
	return a.editGo(p, edits)
}

// editConfig adds a field to Config, at its place among the fields the
// parts add, and its import.
func (a *adder) editConfig(name, field, importPath string) error {
	p, err := findDecl(filepath.Join(a.root, configDir), func(d ast.Decl) bool {
		gd, ok := d.(*ast.GenDecl)
		return ok && gd.Tok == token.TYPE && slices.ContainsFunc(gd.Specs, func(s ast.Spec) bool {
			ts, ok := s.(*ast.TypeSpec)
			return ok && ts.Name.Name == "Config"
		})
	})
	if err != nil {
		return err
	}
	return a.editGo(p, func(e *goEdit) error {
		if importPath != "" {
			e.imports = append(e.imports, importPath)
		}
		return e.configField(name, field)
	})
}

// editGo loads a Go file, runs edits, adds their imports, and writes it
// gofmt'd. A ByHand error from an edit leaves the file as it was and lists
// what to paste.
func (a *adder) editGo(p string, edits func(*goEdit) error) error {
	e, err := loadGo(p)
	if err != nil {
		return err
	}
	rel, _ := filepath.Rel(a.root, p)
	err = edits(e)
	if hand, ok := errors.AsType[*byHandError](err); ok {
		a.res.ByHand = append(a.res.ByHand, rel+": "+hand.what)
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	if !e.changed {
		return nil
	}
	err = e.save()
	if err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	a.edited(rel)
	return nil
}

// editSpec edits api-spec.yml as text.
func (a *adder) editSpec(edit func(*yamlFile) error) error {
	p := filepath.Join(a.root, layout.SpecFile)
	f, err := readYAML(p)
	if err != nil {
		return err
	}
	err = edit(f)
	if err != nil {
		return err
	}
	err = os.WriteFile(p, f.bytes(), 0o644) //nolint:gosec // source, readable like the rest of the tree
	if err != nil {
		return err
	}
	a.edited(layout.SpecFile)
	return nil
}

// appendEnv adds the part's block to .example.env, when there is one.
func (a *adder) appendEnv(part string) error {
	p := filepath.Join(a.root, ".example.env")
	raw, err := os.ReadFile(p) //nolint:gosec // the Backend's own .example.env
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	block, err := renderFile("templates/backend/env/"+part+".env.tmpl", a.d)
	if err != nil {
		return err
	}
	out := append(bytes.TrimRight(raw, "\n"), '\n', '\n')
	err = os.WriteFile(p, []byte(alignEnv(string(append(out, block...)))), 0o644) //nolint:gosec // source, readable like the rest of the tree
	if err != nil {
		return err
	}
	a.edited(".example.env")
	return nil
}

// editEnvHeaders lets the auth headers through CORS in .example.env.
func (a *adder) editEnvHeaders() error {
	p := filepath.Join(a.root, ".example.env")
	raw, err := os.ReadFile(p) //nolint:gosec // the Backend's own .example.env
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	lines := strings.Split(string(raw), "\n")
	for i, l := range lines {
		value, ok := strings.CutPrefix(l, "CORS_ALLOWED_HEADERS=")
		if !ok || strings.Contains(value, "Authorization") {
			continue
		}
		end := strings.IndexAny(value, " \t#")
		if end < 0 {
			end = len(value)
		}
		lines[i] = "CORS_ALLOWED_HEADERS=" + value[:end] + ",Authorization,X-API-KEY" + value[end:]
	}
	out := alignEnv(strings.Join(lines, "\n"))
	if out == string(raw) {
		return nil
	}
	err = os.WriteFile(p, []byte(out), 0o644) //nolint:gosec // source, readable like the rest of the tree
	if err != nil {
		return err
	}
	a.edited(".example.env")
	return nil
}

// selfInWork is the Backend's folder relative to its workspace root, with
// forward slashes, or "" outside a workspace.
func (a *adder) selfInWork() string {
	ws := workRoot(a.root)
	if ws == "" {
		return ""
	}
	r, err := filepath.Rel(ws, a.root)
	if err != nil {
		return ""
	}
	return filepath.ToSlash(r)
}

func inWork(self, rel string) string {
	if self == "" {
		return ""
	}
	return filepath.ToSlash(filepath.Clean(filepath.Join(self, rel)))
}

// dockerfileAfterSelf copies file into the image right after the Backend's
// own source line.
func (a *adder) dockerfileAfterSelf(file string) {
	self := a.selfInWork()
	line := "COPY " + file + " ./" + file
	if file == "" {
		a.res.ByHand = append(a.res.ByHand, "Dockerfile: copy the shared problems file into the image's source layer")
		return
	}
	a.editDockerfile(line, func(lines []string) int {
		return slices.Index(lines, "COPY "+self+"/ ./"+self+"/") + 1
	})
}

// dockerfileSQLC installs sqlc in the builder, which ts gen runs with db.
func (a *adder) dockerfileSQLC() {
	sqlc := []string{
		"COPY tools.versions ./",
		"RUN --mount=type=cache,id=go-mod,target=/go/pkg/mod,sharing=locked \\",
		"    . ./tools.versions && \\",
		`    curl -sSfL "https://downloads.sqlc.dev/sqlc_${SQLC_VERSION}_linux_${TARGETARCH}.tar.gz" | tar -xz -C /go/bin sqlc`,
	}
	a.editDockerfile(strings.Join(sqlc, "\n"), func(lines []string) int {
		if slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, "sqlc") }) {
			return -2 // already there
		}
		return slices.Index(lines, "WORKDIR /app") + 1
	})
}

// editDockerfile inserts text before the line at returns (0 or less: the
// shape isn't known, -2: nothing to do).
func (a *adder) editDockerfile(text string, at func([]string) int) {
	p := filepath.Join(a.root, "Dockerfile")
	raw, err := os.ReadFile(p) //nolint:gosec // the Backend's own Dockerfile
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		a.res.ByHand = append(a.res.ByHand, "Dockerfile: "+err.Error())
		return
	}
	lines := strings.Split(string(raw), "\n")
	i := at(lines)
	if i == -2 || slices.Contains(lines, text) {
		return
	}
	if i <= 0 {
		a.res.ByHand = append(a.res.ByHand, "Dockerfile: add\n"+text)
		return
	}
	lines = slices.Insert(lines, i, strings.Split(text, "\n")...)
	err = os.WriteFile(p, []byte(strings.Join(lines, "\n")), 0o644) //nolint:gosec // source, readable like the rest of the tree
	if err != nil {
		a.res.ByHand = append(a.res.ByHand, "Dockerfile: "+err.Error())
		return
	}
	a.edited("Dockerfile")
}

// workerNote lists what the Worker's wrangler.jsonc needs, which ts
// doesn't edit.
func (a *adder) workerNote(secrets, vars string) {
	if !a.d.Cloudflare {
		return
	}
	note := "cloudflare/wrangler.jsonc: add " + secrets + " to secrets.required"
	if vars != "" {
		note += "; in vars: " + vars
	}
	a.res.ByHand = append(a.res.ByHand, note)
}

// The spec's auth blocks, as ts new backend writes them.
var (
	securitySchemes = []string{
		"  securitySchemes:",
		"    bearerAuth:",
		"      type: http",
		"      scheme: bearer",
		"      bearerFormat: JWT",
		"      description: JWT issued by IdentityX, signed with Ed25519",
		"    apiKeyAuth:",
		"      type: apiKey",
		"      in: header",
		"      name: X-API-KEY",
		"      description: Static IdentityX API key",
	}
	beforeHandler = []string{
		"# The problems answered before a handler runs: what each",
		"# security scheme answers. problemgen adds them to every operation's",
		"# x-problems, with a 500 and, for an operation that takes parameters or a",
		"# body, a validation problem.",
		"x-before-handler:",
		"  schemes:",
		"    bearerAuth: [unauthenticated, invalid-token, token-expired]",
		"    apiKeyAuth: [unauthenticated, api-keys-not-accepted]",
		"",
	}
	security = []string{"security:", "  - bearerAuth: []", ""}
)

func addSecuritySchemes(f *yamlFile) error {
	components, key := child(f.root, "components")
	if components == nil {
		f.lines = append(f.lines, "", "components:")
		f.lines = append(f.lines, securitySchemes...)
		return nil
	}
	if s, _ := child(components, "securitySchemes"); s != nil {
		return nil
	}
	return f.appendToMapping(key, components, true, securitySchemes)
}

// addBeforeHandler and addSecurity put their blocks above paths and the
// comment over it, like the template; once there, they leave them.
func addBeforeHandler(f *yamlFile) error {
	if v, _ := child(f.root, "x-before-handler"); v != nil {
		return nil
	}
	return f.beforePaths(beforeHandler)
}

func addSecurity(f *yamlFile) error {
	if v, _ := child(f.root, "security"); v != nil {
		return nil
	}
	return f.beforePaths(security)
}

// beforePaths inserts lines above the top-level paths key and the comment
// lines right above it; security goes last, next to paths.
func (f *yamlFile) beforePaths(lines []string) error {
	_, key := child(f.root, "paths")
	at := len(f.lines)
	if key != nil {
		at = key.Line - 1
		for at > 0 && strings.HasPrefix(f.lines[at-1], "#") {
			at--
		}
		if _, sec := child(f.root, "security"); sec != nil && sec.Line-1 < at {
			at = sec.Line - 1
		}
	}
	f.insertAfter(at, lines...)
	again, err := parseYAML(f.path, f.bytes())
	if err != nil {
		return err
	}
	f.root = again.root
	return nil
}

// findDecl finds the one file in dir (tests aside) with a declaration that
// matches.
func findDecl(dir string, match func(ast.Decl) bool) (string, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return "", err
	}
	for _, p := range files {
		if strings.HasSuffix(p, "_test.go") || strings.HasSuffix(p, ".gen.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.SkipObjectResolution)
		if err != nil {
			return "", err
		}
		if slices.ContainsFunc(f.Decls, match) {
			return p, nil
		}
	}
	return "", fmt.Errorf("%s: no file declares what ts add edits there", dir)
}

// goEdit is a Go file edited as lines at the positions go/ast finds, so
// what is already there survives; it is parsed again after each edit and
// gofmt'd on save.
type goEdit struct {
	path    string
	lines   []string
	fset    *token.FileSet
	file    *ast.File
	imports []string
	changed bool
}

// byHandError is an edit that found an unexpected shape; what says what
// to paste where.
type byHandError struct{ what string }

func (e *byHandError) Error() string { return e.what }

func byHand(format string, args ...any) error { return &byHandError{fmt.Sprintf(format, args...)} }

func loadGo(p string) (*goEdit, error) {
	src, err := os.ReadFile(p) //nolint:gosec // a file of the Backend being scaffolded
	if err != nil {
		return nil, err
	}
	e := &goEdit{path: p, lines: strings.Split(string(src), "\n")}
	return e, e.parse()
}

func (e *goEdit) parse() error {
	e.fset = token.NewFileSet()
	f, err := parser.ParseFile(e.fset, e.path, strings.Join(e.lines, "\n"), parser.ParseComments)
	if err != nil {
		return err
	}
	e.file = f
	return nil
}

func (e *goEdit) line(p token.Pos) int { return e.fset.Position(p).Line }

// insert puts lines before the 1-based line at, then parses again.
func (e *goEdit) insert(at int, lines ...string) error {
	e.lines = slices.Insert(e.lines, at-1, lines...)
	e.changed = true
	return e.parse()
}

func (e *goEdit) save() error {
	for _, imp := range e.imports {
		astutil.AddImport(e.fset, e.file, imp)
	}
	if !astutil.UsesImport(e.file, KitModule+"/httpserver") {
		astutil.DeleteImport(e.fset, e.file, KitModule+"/httpserver")
	}
	var b bytes.Buffer
	err := format.Node(&b, e.fset, e.file)
	if err != nil {
		return err
	}
	return os.WriteFile(e.path, b.Bytes(), 0o644) //nolint:gosec // source, readable like the rest of the tree
}

// appLit is main's backend.App{...} literal.
func (e *goEdit) appLit() (*ast.CompositeLit, error) {
	var lit *ast.CompositeLit
	ast.Inspect(e.file, func(n ast.Node) bool {
		if c, ok := n.(*ast.CompositeLit); ok && isSel(c.Type, "backend", "App") {
			lit = c
		}
		return lit == nil
	})
	if lit == nil || e.line(lit.Lbrace) == e.line(lit.Rbrace) {
		return nil, byHand("no backend.App{...} literal over several lines")
	}
	return lit, nil
}

func isSel(x ast.Expr, pkg, name string) bool {
	sel, ok := x.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == pkg && sel.Sel.Name == name
}

func field(lit *ast.CompositeLit, key string) *ast.KeyValueExpr {
	for _, el := range lit.Elts {
		if kv, ok := el.(*ast.KeyValueExpr); ok {
			if id, ok := kv.Key.(*ast.Ident); ok && id.Name == key {
				return kv
			}
		}
	}
	return nil
}

// appField adds key: value at the end of backend.App{...}.
func (e *goEdit) appField(key, value string) error {
	lit, err := e.appLit()
	if err != nil {
		return byHand("add %s: %s, to backend.App{...}", key, value)
	}
	if field(lit, key) != nil {
		return nil
	}
	return e.insert(e.line(lit.Rbrace), key+": "+value+",")
}

// moduleOrder is where each part's module goes in Modules.
var moduleOrder = []string{"postgres", "identityx", "email", "jobs"}

// module adds call to backend.App's Modules, at its part's place.
func (e *goEdit) module(pkg, call string) error {
	lit, err := e.appLit()
	if err != nil {
		return byHand("add %s to backend.App's Modules", call)
	}
	kv := field(lit, "Modules")
	if kv == nil {
		at := e.line(lit.Rbrace)
		if b := field(lit, "Build"); b != nil {
			at = e.line(b.Pos())
		}
		return e.insert(at, "Modules: []backend.Module{", call+",", "},")
	}
	mods, ok := kv.Value.(*ast.CompositeLit)
	if !ok || e.line(mods.Lbrace) == e.line(mods.Rbrace) {
		return byHand("add %s to backend.App's Modules", call)
	}
	rank := slices.Index(moduleOrder, pkg)
	at := e.line(mods.Rbrace)
	for _, el := range mods.Elts {
		c, ok := el.(*ast.CallExpr)
		if !ok {
			continue
		}
		sel, ok := c.Fun.(*ast.SelectorExpr)
		if !ok {
			continue
		}
		id, ok := sel.X.(*ast.Ident)
		if ok && slices.Index(moduleOrder, id.Name) > rank {
			at = e.line(el.Pos())
			break
		}
	}
	return e.insert(at, call+",")
}

// replaceCallArg replaces argument i of pkg.fn(...) when it reads from.
func (e *goEdit) replaceCallArg(pkg, fn string, i int, from, to string) error {
	var target ast.Expr
	ast.Inspect(e.file, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok && isSel(c.Fun, pkg, fn) && len(c.Args) > i {
			if id, ok := c.Args[i].(*ast.Ident); ok && id.Name == from {
				target = c.Args[i]
			}
		}
		return target == nil
	})
	if target == nil {
		return nil
	}
	return e.replace(target, to)
}

// replace swaps the text of a one-line expression.
func (e *goEdit) replace(x ast.Expr, to string) error {
	start, end := e.fset.Position(x.Pos()), e.fset.Position(x.End())
	if start.Line != end.Line {
		return byHand("put %s in place of the expression at line %d", to, start.Line)
	}
	l := e.lines[start.Line-1]
	e.lines[start.Line-1] = l[:start.Column-1] + to + l[end.Column-1:]
	e.changed = true
	return e.parse()
}

// configOrder is where each part's field goes in Config.
var configOrder = []string{"IdentityX", "Postgres", "SMTP", "Jobs"}

// configField adds a field to the Config struct, at its part's place.
func (e *goEdit) configField(name, decl string) error {
	var st *ast.StructType
	ast.Inspect(e.file, func(n ast.Node) bool {
		if ts, ok := n.(*ast.TypeSpec); ok && ts.Name.Name == "Config" {
			st, _ = ts.Type.(*ast.StructType)
		}
		return st == nil
	})
	if st == nil || e.line(st.Fields.Opening) == e.line(st.Fields.Closing) {
		return byHand("add %s to the Config struct", decl)
	}
	at, lines := e.configPlace(st, slices.Index(configOrder, name), decl)
	if name == "IdentityX" {
		lines = []string{"", decl, ""} // its own group, as ts new backend writes it
	}
	lines = slices.Compact(lines)
	for _, f := range st.Fields.List {
		if len(f.Names) == 0 && e.line(f.End()) == at-1 {
			lines = append([]string{""}, lines...) // named fields apart from embedded ones
		}
	}
	return e.insert(at, lines...)
}

// configPlace is the line a part field of rank goes before, and its lines.
func (e *goEdit) configPlace(st *ast.StructType, rank int, decl string) (int, []string) {
	// Right after the last part field that comes before it, else before
	// the first one after it (and its comment), else at the end: never
	// among the Backend's own fields.
	after, before := 0, 0
	afterIDX := false // IdentityX keeps its own group
	for _, f := range st.Fields.List {
		if len(f.Names) != 1 {
			continue
		}
		r := slices.Index(configOrder, f.Names[0].Name)
		switch {
		case r >= 0 && r < rank:
			after = e.line(f.End()) + 1
			afterIDX = r == 0
		case r > rank && before == 0:
			before = e.line(f.Pos())
			if f.Doc != nil {
				before = e.line(f.Doc.Pos())
			}
		}
	}
	at := e.line(st.Fields.Closing)
	lines := []string{decl}
	switch {
	case after > 0 && afterIDX && before > 0:
		at = before
	case after > 0 && afterIDX:
		at, lines = after, []string{"", decl}
	case after > 0:
		at = after
	case before > 0:
		at = before
	}
	return at, lines
}

// depsFunc is Build's function: the one with a *backend.Deps parameter
// (Build itself, or the BuildFunc literal it returns), and that
// parameter's name.
func (e *goEdit) depsFunc() (*ast.BlockStmt, string) {
	var body *ast.BlockStmt
	var name string
	ast.Inspect(e.file, func(n ast.Node) bool {
		var ft *ast.FuncType
		var b *ast.BlockStmt
		switch fn := n.(type) {
		case *ast.FuncDecl:
			ft, b = fn.Type, fn.Body
		case *ast.FuncLit:
			ft, b = fn.Type, fn.Body
		default:
			return body == nil
		}
		for _, p := range ft.Params.List {
			star, ok := p.Type.(*ast.StarExpr)
			if ok && isSel(star.X, "backend", "Deps") && len(p.Names) == 1 && p.Names[0].Name != "_" {
				body, name = b, p.Names[0].Name
			}
		}
		return body == nil
	})
	return body, name
}

// authChains builds the chains from the identityx module's primitives.
func (e *goEdit) authChains() error {
	body, d := e.depsFunc()
	if body == nil {
		return byHand("pass d.IDX.Auth to d.Chains")
	}
	var arg ast.Expr
	ast.Inspect(body, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok {
			if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Chains" && len(c.Args) == 1 {
				if lit, ok := c.Args[0].(*ast.CompositeLit); ok && isSel(lit.Type, "httpserver", "Primitives") && len(lit.Elts) == 0 {
					arg = c.Args[0]
				}
			}
		}
		return arg == nil
	})
	if arg == nil {
		return byHand("pass %s.IDX.Auth to %s.Chains", d, d)
	}
	return e.replace(arg, d+".IDX.Auth")
}

// startJobs hands the features to the job manager, right after the server that
// has them.
func (e *goEdit) startJobs() error {
	body, d := e.depsFunc()
	var made ast.Stmt
	srv, known := "", false
	if body != nil {
		for _, st := range body.List {
			as, ok := st.(*ast.AssignStmt)
			if !ok {
				continue
			}
			for _, l := range as.Lhs {
				known = known || made == nil && isIdentName(l, "err")
			}
			if len(as.Lhs) == 1 && len(as.Rhs) == 1 && newOf(as.Rhs[0]) == "server" {
				made, srv = st, as.Lhs[0].(*ast.Ident).Name
			}
		}
	}
	if made == nil {
		return byHand("call d.Jobs.Start(srv) in Build, with what server.New returns")
	}
	assign := ":="
	if known {
		assign = "="
	}
	return e.insert(e.line(made.End())+1, "err "+assign+" "+d+".Jobs.Start("+srv+")", "if err != nil {", "return err", "}")
}

func isIdentName(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}
