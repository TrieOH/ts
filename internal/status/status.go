// Package status is ts status: what's left or wrong in a backend, read-only
// and fast (no type checking, no build). Every finding says how to fix it,
// where there's a command for that.
package status

import (
	"bufio"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/mod/modfile"
	"gopkg.in/yaml.v3"

	"github.com/TrieOH/ts/internal/gluegen"
	"github.com/TrieOH/ts/internal/layout"
)

// Finding is one thing to look at.
type Finding struct {
	Check string `json:"check"`         // which check found it
	What  string `json:"what"`          // what's left or wrong
	Fix   string `json:"fix,omitempty"` // the command that fixes it, when there is one
}

// Backend is one backend's report.
type Backend struct {
	Name     string    `json:"name"`
	Dir      string    `json:"dir"`
	Findings []Finding `json:"findings"`
	Skipped  []string  `json:"skipped,omitempty"` // checks that couldn't run, and why
}

// Report is the app's report: its tools, then each backend and front end.
type Report struct {
	Tools    []Finding `json:"tools"`
	Backends []Backend `json:"backends"`
	Fronts   []Backend `json:"fronts,omitempty"`
}

// Options are what Check needs from the CLI.
type Options struct {
	App       string // the app's root, or "" outside one
	TSVersion string // the running ts
	Database  bool   // try to reach each backend's database for pending migrations
}

// Check reports on the backends at roots.
func Check(ctx context.Context, roots []string, o Options) Report {
	var r Report
	r.Tools = tools(o.App, roots)
	for _, root := range roots {
		r.Backends = append(r.Backends, backend(ctx, root, o))
	}
	return r
}

func backend(ctx context.Context, root string, o Options) Backend {
	b := Backend{Name: layout.Name(root), Dir: root, Findings: []Finding{}}
	add := func(check, what, fix string) { b.Findings = append(b.Findings, Finding{check, what, fix}) }

	stubs, marked, err := gluegen.FindStubs(root)
	if err != nil {
		b.Skipped = append(b.Skipped, "stubs: "+err.Error())
	}
	for _, s := range stubs {
		add("stubs", s.Name()+" answers 501", "write it in "+rel(root, s.File))
	}
	if len(marked) > 0 {
		noun := "written operations carry"
		if len(marked) == 1 {
			noun = "written operation carries"
		}
		add("stub markers", fmt.Sprintf("%d %s stub markers", len(marked), noun), "ts clean")
	}
	for _, op := range staleNotImplemented(root, stubs) {
		add("problems", op+" lists not-implemented in x-problems, but the operation is written", "ts gen --fix")
	}

	if exists(filepath.Join(root, layout.DBDir)) {
		dbFindings(ctx, root, o, &b)
	}
	for _, m := range emptyModels(root) {
		add("models", m+" has no fields", "add them in models/ (ts help models)")
	}
	for _, f := range envFindings(root) {
		fix := "copy them from .example.env (ts help env)"
		if strings.HasSuffix(f, " is missing") {
			fix = "cp .example.env .env, and fill it in (ts help env)"
		}
		add("env", f, fix)
	}
	v := pinnedTS(root)
	if v != "" && o.TSVersion != "" && v != o.TSVersion && validRelease(o.TSVersion) {
		add("ts version", "running "+o.TSVersion+", the backend pins "+v, "go tool ts (the pinned one), or go get -tool github.com/TrieOH/ts/cmd/ts@"+o.TSVersion)
	}
	return b
}

// dbFindings are the checks of the db part: queries, constraints,
// migrations, and whether the database has them all.
func dbFindings(ctx context.Context, root string, o Options, b *Backend) {
	add := func(check, what, fix string) { b.Findings = append(b.Findings, Finding{check, what, fix}) }
	for _, q := range ungeneratedQueries(root) {
		add("queries", q+" isn't generated yet", "ts gen")
	}
	unused, err := unusedQueries(root)
	if err != nil {
		b.Skipped = append(b.Skipped, "queries: "+err.Error())
	}
	for _, q := range unused {
		add("queries", q+" is never called", "call it from an operation, or delete it (ts help queries)")
	}
	if exists(filepath.Join(root, layout.ProblemsFile)) {
		for _, c := range unmappedConstraints(root) {
			add("constraints", c+" has no problem: a violation answers 500", "ts add problem <slug> --constraint "+c)
		}
	}
	for _, m := range emptyMigrations(root) {
		add("migrations", rel(root, m)+" has no SQL yet", "write its -- +goose Up and Down (ts help migrations)")
	}
	for _, q := range emptyQueries(root) {
		add("queries", rel(root, q)+" declares no query yet", "add one at column 1 (ts help queries)")
	}
	if !o.Database {
		return
	}
	pending, why := pendingMigrations(ctx, root)
	switch {
	case why != "":
		b.Skipped = append(b.Skipped, "pending migrations: "+why)
	case len(pending) > 0:
		add("migrations", fmt.Sprintf("%d pending: %s", len(pending), strings.Join(pending, ", ")), "just migrate "+b.Name)
	}
}

// --- queries ---

var queryMethod = regexp.MustCompile(`(?m)^func \(q \*Queries\) ([A-Z]\w*)\(`)

// unusedQueries are sqlc's Queries methods that no code of the backend
// outside gen/db calls (a selector of that name anywhere counts).
func unusedQueries(root string) ([]string, error) {
	gen, err := filepath.Glob(filepath.Join(root, layout.SQLCDir, "*.go"))
	if err != nil || len(gen) == 0 {
		return nil, err
	}
	var methods []string
	for _, f := range gen {
		src, err := os.ReadFile(f) //nolint:gosec // generated by sqlc
		if err != nil {
			return nil, err
		}
		for _, m := range queryMethod.FindAllSubmatch(src, -1) {
			name := string(m[1])
			if name == "WithTx" {
				continue
			}
			methods = append(methods, name)
		}
	}
	used := map[string]bool{}
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch filepath.Base(p) {
			case "node_modules", ".git", "cloudflare":
				return filepath.SkipDir
			}
			switch filepath.ToSlash(rel(root, p)) {
			case layout.SQLCDir, layout.OpenAPIDir:
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil //nolint:nilerr // a file that doesn't parse is gen's to report
		}
		ast.Inspect(file, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if ok {
				used[sel.Sel.Name] = true
			}
			return true
		})
		return nil
	})
	var out []string
	for _, m := range methods {
		if !used[m] {
			out = append(out, m)
		}
	}
	slices.Sort(out)
	return out, err
}

var declaredQuery = regexp.MustCompile(`(?m)^-- name:\s+([A-Z]\w*)\b`)

// ungeneratedQueries are queries declared in db/queries/*.sql that sqlc
// hasn't generated into gen/db/*.sql.go yet.
func ungeneratedQueries(root string) []string {
	sqlFiles, _ := filepath.Glob(filepath.Join(root, layout.QueriesDir, "*.sql"))
	if len(sqlFiles) == 0 {
		return nil
	}
	generated := map[string]bool{}
	genFiles, _ := filepath.Glob(filepath.Join(root, layout.SQLCDir, "*.go"))
	for _, f := range genFiles {
		src, err := os.ReadFile(f) //nolint:gosec // generated by sqlc
		if err != nil {
			continue
		}
		for _, m := range queryMethod.FindAllSubmatch(src, -1) {
			generated[string(m[1])] = true
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, f := range sqlFiles {
		src, err := os.ReadFile(f) //nolint:gosec // the backend's own queries
		if err != nil {
			continue
		}
		for _, m := range declaredQuery.FindAllSubmatch(src, -1) {
			name := string(m[1])
			if !generated[name] && !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	slices.Sort(out)
	return out
}

// staleNotImplemented are operations whose spec lists not-implemented in
// x-problems even though their Operations method is no longer a 501 stub.
func staleNotImplemented(root string, stubs []gluegen.StubInfo) []string {
	stubSet := map[string]bool{}
	for _, s := range stubs {
		stubSet[strings.ToLower(s.Method)] = true
	}
	specs, _ := filepath.Glob(filepath.Join(root, layout.FeaturesDir, "*", layout.FeatureSpec))
	specs = append(specs, filepath.Join(root, layout.SpecFile))
	var out []string
	for _, p := range specs {
		for _, op := range opsWithNotImplemented(p) {
			if !stubSet[strings.ToLower(op)] {
				out = append(out, op)
			}
		}
	}
	slices.Sort(out)
	return out
}

func opsWithNotImplemented(path string) []string {
	raw, err := os.ReadFile(path) //nolint:gosec // the backend's own specs
	if err != nil {
		return nil
	}
	var doc yaml.Node
	if yaml.Unmarshal(raw, &doc) != nil {
		return nil
	}
	var out []string
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		if n.Kind == yaml.MappingNode {
			var opID string
			hasNotImpl := false
			for i := 0; i+1 < len(n.Content); i += 2 {
				k, v := n.Content[i].Value, n.Content[i+1]
				if k == "operationId" {
					opID = v.Value
				}
				if k == "x-problems" && v.Kind == yaml.SequenceNode {
					for _, item := range v.Content {
						if item.Value == "not-implemented" {
							hasNotImpl = true
						}
					}
				}
			}
			if opID != "" && hasNotImpl {
				out = append(out, opID)
			}
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	walk(&doc)
	return out
}

func emptyQueries(root string) []string {
	files, _ := filepath.Glob(filepath.Join(root, layout.QueriesDir, "*.sql"))
	var out []string
	for _, f := range files {
		src, err := os.ReadFile(f) //nolint:gosec // the backend's own queries
		if err == nil && !regexp.MustCompile(`(?m)^-- name:`).Match(src) {
			out = append(out, f)
		}
	}
	return out
}

// --- migrations ---

var (
	constraintName     = regexp.MustCompile(`(?i)\bCONSTRAINT\s+"?([a-z_][a-z0-9_]*)"?`)
	dropConstraintName = regexp.MustCompile(`(?i)\bDROP\s+CONSTRAINT\s+(?:IF\s+EXISTS\s+)?"?([a-z_][a-z0-9_]*)"?`)
	createTableStmt    = regexp.MustCompile(`(?i)\bCREATE\s+(?:TEMP\s+|TEMPORARY\s+|UNLOGGED\s+)?TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?(?:[a-z_][a-z0-9_]*\.)?"?([a-z_][a-z0-9_]*)"?`)
	alterTableStmt     = regexp.MustCompile(`(?i)\bALTER\s+TABLE\s+(?:IF\s+EXISTS\s+)?(?:ONLY\s+)?(?:[a-z_][a-z0-9_]*\.)?"?([a-z_][a-z0-9_]*)"?`)
	dropTableStmt      = regexp.MustCompile(`(?i)\bDROP\s+TABLE\s+(?:IF\s+EXISTS\s+)?([a-z0-9_.",\s]+)`)
	tableIdentRe       = regexp.MustCompile(`(?:[a-z_][a-z0-9_]*\.)?"?([a-z_][a-z0-9_]*)"?`)
)

// stripSQLComments removes -- line comments and /* ... */ block comments
// while preserving single-quoted string literals.
func stripSQLComments(sql string) string {
	var b strings.Builder
	b.Grow(len(sql))
	inQuote := false
	for i := 0; i < len(sql); {
		if inQuote {
			if sql[i] == '\'' {
				b.WriteByte(sql[i])
				i++
				if i < len(sql) && sql[i] == '\'' {
					b.WriteByte(sql[i])
					i++
				} else {
					inQuote = false
				}
				continue
			}
			b.WriteByte(sql[i])
			i++
			continue
		}
		if sql[i] == '\'' {
			inQuote = true
			b.WriteByte(sql[i])
			i++
			continue
		}
		if i+1 < len(sql) && sql[i] == '-' && sql[i+1] == '-' {
			i += 2
			for i < len(sql) && sql[i] != '\n' {
				i++
			}
			continue
		}
		if i+1 < len(sql) && sql[i] == '/' && sql[i+1] == '*' {
			i += 2
			for i+1 < len(sql) && (sql[i] != '*' || sql[i+1] != '/') {
				if sql[i] == '\n' {
					b.WriteByte('\n')
				}
				i++
			}
			if i+1 < len(sql) {
				i += 2
			} else {
				i = len(sql)
			}
			continue
		}
		b.WriteByte(sql[i])
		i++
	}
	return b.String()
}

// unmappedConstraints are the constraints the migrations name that no
// problem lists in its constraints.
func unmappedConstraints(root string) []string {
	named := map[string]string{} // constraint -> owning table (empty if unknown)
	files, _ := filepath.Glob(filepath.Join(root, layout.MigrationsDir, "*.sql"))
	slices.Sort(files)
	for _, f := range files {
		src, err := os.ReadFile(f) //nolint:gosec // the backend's own migrations
		if err != nil {
			continue
		}
		up, _, _ := strings.Cut(string(src), "-- +goose Down")
		applyMigrationConstraints(named, stripSQLComments(up))
	}
	mapped := map[string]bool{}
	specs, _ := filepath.Glob(filepath.Join(root, layout.FeaturesDir, "*", layout.FeatureSpec))
	for _, p := range append(specs, filepath.Join(root, layout.SpecFile), filepath.Join(root, layout.ProblemsFile), filepath.Join(root, layout.SharedProblemsFile)) {
		for _, c := range constraintsIn(p) {
			mapped[strings.ToLower(c)] = true
		}
	}
	var out []string
	for c := range named {
		if !mapped[c] {
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return out
}

func applyMigrationConstraints(named map[string]string, sql string) {
	for stmt := range strings.SplitSeq(sql, ";") {
		if m := dropTableStmt.FindStringSubmatch(stmt); m != nil {
			dropTableConstraints(named, m[1])
			continue
		}
		table := statementTable(stmt)
		if drops := dropConstraintName.FindAllStringSubmatch(stmt, -1); len(drops) > 0 {
			for _, m := range drops {
				delete(named, strings.ToLower(m[1]))
			}
			stmt = dropConstraintName.ReplaceAllString(stmt, "")
		}
		for _, m := range constraintName.FindAllStringSubmatch(stmt, -1) {
			named[strings.ToLower(m[1])] = table
		}
	}
}

func dropTableConstraints(named map[string]string, list string) {
	for part := range strings.SplitSeq(list, ",") {
		toks := strings.Fields(part)
		if len(toks) == 0 {
			continue
		}
		if tm := tableIdentRe.FindStringSubmatch(toks[0]); tm != nil {
			dropTable := strings.ToLower(tm[1])
			for c, tbl := range named {
				if tbl == dropTable {
					delete(named, c)
				}
			}
		}
	}
}

func statementTable(stmt string) string {
	if m := createTableStmt.FindStringSubmatch(stmt); m != nil {
		return strings.ToLower(m[1])
	}
	if m := alterTableStmt.FindStringSubmatch(stmt); m != nil {
		return strings.ToLower(m[1])
	}
	return ""
}

// constraintsIn is every value under a constraints: key of the YAML file.
func constraintsIn(path string) []string {
	raw, err := os.ReadFile(path) //nolint:gosec // the backend's own specs
	if err != nil {
		return nil
	}
	var doc yaml.Node
	if yaml.Unmarshal(raw, &doc) != nil {
		return nil
	}
	var out []string
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		if n.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(n.Content); i += 2 {
				if n.Content[i].Value == "constraints" && n.Content[i+1].Kind == yaml.SequenceNode {
					for _, c := range n.Content[i+1].Content {
						out = append(out, c.Value)
					}
				}
			}
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	walk(&doc)
	return out
}

// emptyMigrations are migrations with nothing but comments.
func emptyMigrations(root string) []string {
	files, _ := filepath.Glob(filepath.Join(root, layout.MigrationsDir, "*.sql"))
	var out []string
	for _, f := range files {
		src, err := os.ReadFile(f) //nolint:gosec // the backend's own migrations
		if err != nil {
			continue
		}
		hasSQL := false
		for l := range strings.SplitSeq(string(src), "\n") {
			if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "--") {
				hasSQL = true
				break
			}
		}
		if !hasSQL {
			out = append(out, f)
		}
	}
	return out
}

// pendingMigrations asks the backend's database which migrations it has,
// reaching it like just migrate does. why says why it couldn't.
func pendingMigrations(ctx context.Context, root string) (pending []string, why string) {
	env, err := readEnv(filepath.Join(root, ".env"))
	if err != nil {
		return nil, "no .env"
	}
	prefix := ""
	for k := range env {
		p, ok := strings.CutSuffix(k, "_POSTGRES_USER")
		if ok {
			prefix = p + "_"
		}
	}
	if prefix == "" {
		return nil, "no <PREFIX>_POSTGRES_USER in .env"
	}
	host, port := env[prefix+"DB_HOST"], env[prefix+"DB_PORT"]
	if host == "" {
		host = "127.0.0.1"
	}
	if port == "" {
		port = composePort(root)
	}
	if port == "" {
		return nil, "no port for the database (compose.yml maps none, and " + prefix + "DB_PORT isn't set)"
	}
	dsn := fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=%s connect_timeout=2", host, port, env[prefix+"POSTGRES_USER"], env[prefix+"POSTGRES_PASSWORD"], env[prefix+"POSTGRES_DB"], orDefault(env[prefix+"POSTGRES_SSLMODE"], "disable"))
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, "database not reachable (just db " + layout.Name(root) + " starts it)"
	}
	defer func() { _ = conn.Close(context.Background()) }()
	var applied int64
	err = conn.QueryRow(ctx, "SELECT coalesce(max(version_id), 0) FROM goose_db_version WHERE is_applied").Scan(&applied)
	if err != nil {
		applied = 0 // never migrated
	}
	files, _ := filepath.Glob(filepath.Join(root, layout.MigrationsDir, "*.sql"))
	for _, f := range files {
		base := filepath.Base(f)
		var v int64
		_, err := fmt.Sscanf(base, "%d_", &v)
		if err == nil && v > applied {
			pending = append(pending, strings.TrimSuffix(base, ".sql"))
		}
	}
	return pending, ""
}

// composePort is the host port the app's compose.yml maps for the
// backend's database (<name>-db).
func composePort(root string) string {
	app, ok := layout.FindApp(root)
	if !ok {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(app, "compose.yml")) //nolint:gosec // the app's compose.yml
	if err != nil {
		return ""
	}
	in := false
	for l := range strings.SplitSeq(string(raw), "\n") {
		switch {
		case l == "  "+layout.Name(root)+"-db:":
			in = true
		case in && strings.HasPrefix(l, "  ") && !strings.HasPrefix(l, "   "):
			return ""
		case in:
			m := regexp.MustCompile(`:(\d+):5432"`).FindStringSubmatch(l)
			if m != nil {
				return m[1]
			}
		}
	}
	return ""
}

// --- models ---

// emptyModels are the struct types in models/ with no fields.
func emptyModels(root string) []string {
	files, _ := filepath.Glob(filepath.Join(root, "models", "*.go"))
	var out []string
	for _, f := range files {
		file, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
		if err != nil {
			continue
		}
		for _, d := range file.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, s := range gd.Specs {
				ts, ok := s.(*ast.TypeSpec)
				if !ok {
					continue
				}
				st, ok := ts.Type.(*ast.StructType)
				if ok && (st.Fields == nil || len(st.Fields.List) == 0) {
					out = append(out, "models."+ts.Name.Name)
				}
			}
		}
	}
	return out
}

// --- env ---

func envFindings(root string) []string {
	example, err := readEnv(filepath.Join(root, ".example.env"))
	if err != nil {
		return nil
	}
	env, err := readEnv(filepath.Join(root, ".env"))
	if err != nil {
		return []string{".env is missing"}
	}
	var missing []string
	for k := range example {
		_, ok := env[k]
		if !ok {
			missing = append(missing, k)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	slices.Sort(missing)
	return []string{".env is missing " + strings.Join(missing, ", ")}
}

// readEnv reads KEY=VALUE lines, dropping comments.
func readEnv(path string) (map[string]string, error) {
	f, err := os.Open(path) //nolint:gosec // the backend's own .env
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	out := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		i := strings.Index(v, " #")
		if i >= 0 {
			v = v[:i]
		}
		out[strings.TrimSpace(strings.TrimPrefix(k, "export "))] = strings.Trim(strings.TrimSpace(v), `"'`)
	}
	return out, sc.Err()
}

// --- tools and versions ---

var sqlcVersion = regexp.MustCompile(`v?(\d+\.\d+\.\d+)`)

func tools(app string, roots []string) []Finding {
	out := []Finding{}
	pins := map[string]string{}
	if app != "" {
		pins, _ = readEnv(filepath.Join(app, "tools.versions"))
	}
	db := slices.ContainsFunc(roots, func(r string) bool { return exists(filepath.Join(r, layout.DBDir)) })
	need := []struct {
		bin, why string
		on       bool
	}{
		{"just", "the app's recipes (just run, just migrate…)", app != ""},
		{"docker", "the dev stack in compose.yml", app != ""},
		{"sqlc", "ts gen with the db part", db},
	}
	for _, n := range need {
		if !n.on {
			continue
		}
		_, err := exec.LookPath(n.bin)
		if err != nil {
			out = append(out, Finding{"tools", n.bin + " isn't on PATH: " + n.why, ""})
		}
	}
	pin := pins["SQLC_VERSION"]
	if db && pin != "" {
		raw, err := exec.Command("sqlc", "version").Output() //nolint:noctx // a fixed, quick tool
		if err == nil {
			m := sqlcVersion.FindStringSubmatch(string(raw))
			if m != nil && m[1] != pin {
				out = append(out, Finding{"tools", "sqlc " + m[1] + " ≠ pinned " + pin, "install sqlc " + pin + " (tools.versions)"})
			}
		}
	}
	return out
}

// pinnedTS is the ts version the backend's go.mod requires as its tool.
func pinnedTS(root string) string {
	path := filepath.Join(root, "go.mod")
	raw, err := os.ReadFile(path) //nolint:gosec // the backend's own go.mod
	if err != nil {
		return ""
	}
	mod, err := modfile.ParseLax(path, raw, nil)
	if err != nil {
		return ""
	}
	for _, r := range mod.Replace {
		if r.Old.Path == "github.com/TrieOH/ts" {
			return "" // a local checkout: no version to compare
		}
	}
	for _, r := range mod.Require {
		if r.Mod.Path == "github.com/TrieOH/ts" {
			return r.Mod.Version
		}
	}
	return ""
}

var release = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

func validRelease(v string) bool { return release.MatchString(v) }

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func rel(base, p string) string {
	r, err := filepath.Rel(base, p)
	if err == nil {
		return r
	}
	return p
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}
