// Package gen is `ts gen`: everything a Backend generates, in order. sqlc
// writes the queries' Go when the db part is on, problemgen bundles the spec and writes the problems package,
// oapi-codegen writes the bindings, clientgen the client of its tests, gluegen the handlers that only
// translate, strictmount the Mount glue and the server type, and problemgen
// check compares each operation's x-problems with its handler.
package gen

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"

	"github.com/TrieOH/ts/internal/clientgen"
	"github.com/TrieOH/ts/internal/frontgen"
	"github.com/TrieOH/ts/internal/gluegen"
	"github.com/TrieOH/ts/internal/jobgen"
	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/problemgen"
	"github.com/TrieOH/ts/internal/runlog"
	"github.com/TrieOH/ts/internal/strictmount"
)

// The runtime the oapi-codegen bindings import, which gen adds to a
// Backend's go.mod that lacks it (go mod tidy would drop it there, since the
// bindings are not committed). A go.mod that has it keeps its own version,
// so it is bumped like any dependency. oapi-codegen itself is the version in
// ts's go.mod.
const (
	oapiRuntimeModule  = "github.com/oapi-codegen/runtime"
	oapiRuntimeVersion = "1.10.0"
	chiModule          = "github.com/go-chi/chi/v5"
)

// UnboundEnums lists a Backend's string enums with no Go type bound, as
// feature.Schema; the CLI sets it (it lives with the scaffolders).
var UnboundEnums func(root string) ([]string, error)

// Notice reports something worth fixing that doesn't fail gen. The CLI
// replaces it to print a warning.
var Notice = func(string) {}

// Step runs each phase of generating, named as the tool that does it. The
// CLI replaces it to show the phases behind spinners.
var Step = func(_ string, fn func() error) error { return fn() }

// Spec bundles the Backend's spec and writes its problems package, the part
// of Backend that the TypeScript clients need.
func Spec(root string) error {
	at := func(rel string) string { return filepath.Join(root, rel) }
	err := problemgen.Run(at(layout.SpecFile), at(layout.BundleFile), at(layout.ProblemsGoFile))
	if err != nil {
		return fmt.Errorf("problemgen: %w", err)
	}
	return nil
}

// Fronts writes what the front ends of the Backend at root use of it, from
// the spec that Spec bundled, and says which errors have no text there yet.
func Fronts(root string) error {
	fronts, err := frontgen.Run(root)
	if err != nil {
		return fmt.Errorf("frontgen: %w", err)
	}
	for _, f := range fronts {
		if len(f.MissingTexts) > 0 {
			Notice(fmt.Sprintf("%s: src/errors.ts has no text for %s", filepath.Base(f.Dir), strings.Join(f.MissingTexts, ", ")))
		}
	}
	return nil
}

// Backend generates the Backend at root.
func Backend(ctx context.Context, root string) error {
	err := Prepare(ctx, root)
	if err != nil {
		return err
	}
	err = Step("problemgen check", func() error { return problemgen.Check(filepath.Join(root, layout.SpecFile)) })
	if err != nil {
		return fmt.Errorf("problemgen check: %w", err)
	}
	return notices(root)
}

// notices reports what gen leaves alone but should be fixed.
func notices(root string) error {
	stubs, marked, err := gluegen.FindStubs(root)
	if err != nil {
		return err
	}
	if len(stubs) > 0 {
		names := make([]string, 0, len(stubs))
		for _, s := range stubs {
			names = append(names, s.Name())
		}
		noun := "operations still answer"
		if len(stubs) == 1 {
			noun = "operation still answers"
		}
		Notice(fmt.Sprintf("%d %s 501: %s (see ts help operations)", len(stubs), noun, strings.Join(names, ", ")))
	}
	if len(marked) > 0 {
		noun := "written operations still carry"
		if len(marked) == 1 {
			noun = "written operation still carries"
		}
		Notice(fmt.Sprintf("%d %s stub markers — run ts clean", len(marked), noun))
	}
	newMigrationsHint(root)
	if UnboundEnums != nil {
		enums, err := UnboundEnums(root)
		if err != nil {
			return err
		}
		for _, e := range enums {
			Notice(e + " is a string enum with no Go type, so its values are checked by hand: ts gen --fix binds it")
		}
	}
	direct, err := requiresDirectly(root, googleUUID)
	if err != nil {
		return err
	}
	if direct {
		Notice("go.mod requires " + googleUUID + " directly: use the standard library uuid package")
	}
	return nil
}

const googleUUID = "github.com/google/uuid"

// newMigrationsHint says which migrations showed up since the last ts gen,
// which the database may not have yet. It remembers the ones it has seen
// in the user state folder, never in the repo; the first gen only records.
func newMigrationsHint(root string) {
	files, err := filepath.Glob(filepath.Join(root, layout.MigrationsDir, "*.sql"))
	if err != nil || len(files) == 0 {
		return
	}
	project := root
	if app, ok := layout.FindApp(root); ok {
		project = app
	}
	dir, err := runlog.ProjectDir(project)
	if err != nil {
		return
	}
	name := layout.Name(root)
	seenFile := filepath.Join(dir, "migrations", name+".txt")
	raw, readErr := os.ReadFile(seenFile) //nolint:gosec // ts's own state
	seen := strings.Fields(string(raw))
	var current, fresh []string
	for _, f := range files {
		base := filepath.Base(f)
		current = append(current, base)
		if readErr == nil && !slices.Contains(seen, base) {
			fresh = append(fresh, base)
		}
	}
	if len(fresh) > 0 {
		Notice("new migration " + strings.Join(fresh, ", ") + " — run: just migrate " + name)
	}
	if os.MkdirAll(filepath.Dir(seenFile), 0o700) == nil {
		_ = os.WriteFile(seenFile, []byte(strings.Join(current, "\n")+"\n"), 0o600)
	}
}

// requiresDirectly reports whether the Backend's go.mod requires module m
// itself (not // indirect, through a dependency).
func requiresDirectly(root, m string) (bool, error) {
	path := filepath.Join(root, "go.mod")
	data, err := os.ReadFile(path) //nolint:gosec // the Backend's own go.mod
	if err != nil {
		return false, err
	}
	mod, err := modfile.ParseLax(path, data, nil)
	if err != nil {
		return false, err
	}
	for _, r := range mod.Require {
		if r.Mod.Path == m && !r.Indirect {
			return true, nil
		}
	}
	return false, nil
}

// Prepare is Backend without its last step, problemgen check, which needs
// the Backend to build: ts add route generates with it before the
// operation it added has an Operations method.
func Prepare(ctx context.Context, root string) error {
	old, err := layout.RemoveOld(root)
	if err != nil {
		return err
	}
	if len(old) > 0 {
		Notice(fmt.Sprintf("removed %d files that an older ts generated outside %s/", len(old), layout.GenDir))
	}
	at := func(rel string) string { return filepath.Join(root, rel) }
	bundle := at(layout.BundleFile)

	db, err := layout.HasDB(root)
	if err != nil {
		return err
	}
	if db {
		err = Step("sqlc", func() error { return queries(ctx, root) })
		if err != nil {
			return err
		}
	}
	err = Step("problemgen", func() error { return Spec(root) })
	if err != nil {
		return err
	}
	err = Step("frontgen", func() error { return Fronts(root) })
	if err != nil {
		return err
	}
	err = Step("oapi-codegen", func() error { return bindings(bundle, at(layout.OpenAPIDir)) })
	if err != nil {
		return err
	}
	// Before gluegen loads the bindings, which may import it for the first
	// time.
	err = requireRuntime(ctx, root)
	if err != nil {
		return fmt.Errorf("require %s: %w", oapiRuntimeModule, err)
	}
	err = Step("clientgen", func() error { return clientgen.Run(root, harnessOperations) })
	if err != nil {
		return fmt.Errorf("clientgen: %w", err)
	}
	return Handlers(root)
}

// Handlers runs gluegen and strictmount on the Backend at root (without
// re-running sqlc, problemgen or oapi-codegen).
func Handlers(root string) error {
	at := func(rel string) string { return filepath.Join(root, rel) }
	err := Step("jobgen", func() error { return jobgen.Run(root) })
	if err != nil {
		return fmt.Errorf("jobgen: %w", err)
	}
	err = Step("gluegen", func() error { return gluegen.Run(root, false) })
	if err != nil {
		return fmt.Errorf("gluegen: %w", err)
	}
	err = Step("strictmount", func() error {
		return strictmount.Run(root, at(filepath.Join(layout.OpenAPIDir, "mount.gen.go")), at(layout.ServerGoFile))
	})
	if err != nil {
		return fmt.Errorf("strictmount: %w", err)
	}
	return nil
}

// queries runs sqlc when the db part is on. When no query file declares a
// query yet (sqlc refuses to run with zero queries), it writes a minimal
// gen/db/db.go matching what sqlc and its plugin write, so the features
// and their wiring compile until the first query is added.
func queries(ctx context.Context, root string) error {
	on, err := layout.HasDB(root)
	if err != nil || !on {
		return err
	}
	_, err = os.Stat(filepath.Join(root, layout.SQLCFile))
	if err != nil {
		return fmt.Errorf("sqlc: the db part needs %s: %w", layout.SQLCFile, err)
	}
	found, err := hasQueries(root)
	if err != nil {
		return err
	}
	_, err = exec.LookPath("sqlc")
	if err != nil {
		if !found {
			return writeEmptySQLC(root)
		}
		return errors.New("sqlc: not found on PATH; install it (https://docs.sqlc.dev/en/latest/overview/install.html)")
	}
	if !found {
		err = checkSchema(ctx, root)
		if err != nil {
			return err
		}
		return writeEmptySQLC(root)
	}
	path, done, err := tsOnPath()
	if err != nil {
		return fmt.Errorf("sqlc: %w", err)
	}
	defer done()
	cmd := exec.CommandContext(ctx, "sqlc", "generate", "-f", layout.SQLCFile) //nolint:gosec // fixed tool and arguments
	cmd.Env = append(os.Environ(), "PATH="+path)
	err = run(cmd, root)
	if err != nil {
		return fmt.Errorf("sqlc: %w", err)
	}
	return nil
}

// tsOnPath is a PATH where ts is the one running, for sqlc to find its
// plugin: the ts installed, if any, may be another version. done removes the
// folder it needs.
func tsOnPath() (path string, done func(), err error) {
	self, err := os.Executable()
	if err != nil {
		return "", nil, err
	}
	dir, err := os.MkdirTemp("", "ts-plugin-")
	if err != nil {
		return "", nil, err
	}
	done = func() { _ = os.RemoveAll(dir) }
	err = os.Symlink(self, filepath.Join(dir, "ts"))
	if err != nil {
		done()
		return "", nil, err
	}
	return dir + string(filepath.ListSeparator) + os.Getenv("PATH"), done, nil
}

// checkSchema has sqlc parse the migrations while there is no query to
// generate (sqlc refuses to run without one): a throwaway config with one
// query of its own, compiled without writing Go. A broken migration fails
// now, naming its file, instead of once the first query shows up.
func checkSchema(ctx context.Context, root string) error {
	migrations := filepath.Join(root, layout.MigrationsDir)
	files, err := filepath.Glob(filepath.Join(migrations, "*.sql"))
	if err != nil || len(files) == 0 {
		return err
	}
	tmp, err := os.MkdirTemp("", "ts-schema-check-")
	if err != nil {
		return fmt.Errorf("sqlc: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	err = os.WriteFile(filepath.Join(tmp, "check.sql"), []byte("-- name: TsSchemaCheck :exec\nSELECT 1;\n"), 0o600)
	if err != nil {
		return fmt.Errorf("sqlc: %w", err)
	}
	// sqlc joins schema to the config's folder even when it's absolute.
	schema, err := filepath.Rel(tmp, migrations)
	if err != nil {
		return fmt.Errorf("sqlc: %w", err)
	}
	cfg := fmt.Sprintf("version: \"2\"\nsql:\n  - engine: \"postgresql\"\n    schema: %q\n    queries: \"check.sql\"\n    gen:\n      go:\n        package: \"sqlc\"\n        sql_package: \"pgx/v5\"\n        out: \"out\"\n", filepath.ToSlash(schema))
	err = os.WriteFile(filepath.Join(tmp, "sqlc.yaml"), []byte(cfg), 0o600)
	if err != nil {
		return fmt.Errorf("sqlc: %w", err)
	}
	cmd := exec.CommandContext(ctx, "sqlc", "compile", "-f", filepath.Join(tmp, "sqlc.yaml")) //nolint:gosec // fixed tool, our own temp config
	cmd.Dir = tmp
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	msg := strings.TrimSpace(strings.TrimPrefix(string(out), "# package sqlc\n"))
	msg = strings.ReplaceAll(msg, filepath.ToSlash(schema)+"/", layout.MigrationsDir+"/")
	msg = strings.ReplaceAll(msg, migrations+string(filepath.Separator), layout.MigrationsDir+string(filepath.Separator))
	if msg == "" {
		msg = err.Error()
	}
	return fmt.Errorf("sqlc: the migrations don't parse:\n%s", msg)
}

const emptySQLCDB = `// Code generated by ts. DO NOT EDIT.
// Replaced by sqlc generate once db/queries/*.sql declares a query.

package db

import (
	"context"

	"github.com/TrieOH/ts/kit/database"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DB runs the Backend's queries: none yet.
type DB struct{ q *Queries }

func NewDB(pool *pgxpool.Pool) *DB { return &DB{q: New(database.TxDB(pool))} }

type DBTX interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
	SendBatch(context.Context, *pgx.Batch) pgx.BatchResults
}

func New(db DBTX) *Queries {
	return &Queries{db: db}
}

type Queries struct {
	db DBTX
}

func (q *Queries) WithTx(tx pgx.Tx) *Queries {
	return &Queries{db: tx}
}
`

func writeEmptySQLC(root string) error {
	dir := filepath.Join(root, layout.SQLCDir)
	err := os.MkdirAll(dir, 0o750)
	if err != nil {
		return fmt.Errorf("sqlc: %w", err)
	}
	// What the last query left behind would declare DB twice.
	old, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return fmt.Errorf("sqlc: %w", err)
	}
	for _, f := range old {
		err = os.Remove(f)
		if err != nil {
			return fmt.Errorf("sqlc: %w", err)
		}
	}
	err = os.WriteFile(filepath.Join(dir, "db.go"), []byte(emptySQLCDB), 0o644) //nolint:gosec // generated source, readable like sqlc's
	if err != nil {
		return fmt.Errorf("sqlc: %w", err)
	}
	return nil
}

// nameLine matches a sqlc annotation, indented or not: sqlc only sees one
// that starts at column 1.
var nameLine = regexp.MustCompile(`(?m)^([ \t]*)-- name:`)

// hasQueries reports whether any file in the queries folder declares a
// query. An indented annotation is an error naming its file and line:
// sqlc skips it and fails with "no queries contained in paths".
func hasQueries(root string) (bool, error) {
	files, err := filepath.Glob(filepath.Join(root, layout.QueriesDir, "*.sql"))
	if err != nil {
		return false, err
	}
	found := false
	var indented []string
	for _, f := range files {
		src, err := os.ReadFile(f) //nolint:gosec // the Backend's own queries
		if err != nil {
			return false, err
		}
		for _, m := range nameLine.FindAllSubmatchIndex(src, -1) {
			if m[3] > m[2] {
				line := bytes.Count(src[:m[0]], []byte("\n")) + 1
				indented = append(indented, fmt.Sprintf("%s:%d", relTo(root, f), line))
				continue
			}
			found = true
		}
	}
	if len(indented) > 0 {
		return false, fmt.Errorf("sqlc: `-- name:` must start at column 1 for sqlc to see it:\n  %s", strings.Join(indented, "\n  "))
	}
	return found, nil
}

// relTo is path relative to root, or path when it isn't below it.
func relTo(root, path string) string {
	r, err := filepath.Rel(root, path)
	if err != nil {
		return path
	}
	return r
}

// requireRuntime adds the modules oapi-codegen's bindings import (chi and,
// once operations exist, oapi-codegen/runtime) to the Backend's go.mod when
// missing, so gluegen can load gen/openapi before go mod tidy runs.
func requireRuntime(ctx context.Context, root string) error {
	openapiDir := filepath.Join(root, layout.OpenAPIDir)
	needChi, err := importsPackage(openapiDir, chiModule)
	if err != nil {
		return err
	}
	needRuntime, err := importsPackage(openapiDir, oapiRuntimeModule)
	if err != nil {
		return err
	}
	if !needChi && !needRuntime {
		return nil
	}
	path := filepath.Join(root, "go.mod")
	data, err := os.ReadFile(path) //nolint:gosec // the Backend's own go.mod
	if err != nil {
		return err
	}
	mod, err := modfile.ParseLax(path, data, nil)
	if err != nil {
		return err
	}
	has := func(m string) bool {
		for _, r := range mod.Require {
			if r.Mod.Path == m {
				return true
			}
		}
		return false
	}
	var add []string
	if needChi && !has(chiModule) {
		add = append(add, chiModule)
	}
	if needRuntime && !has(oapiRuntimeModule) {
		add = append(add, oapiRuntimeModule+"@v"+oapiRuntimeVersion)
	}
	if len(add) == 0 {
		return nil
	}
	return command(ctx, root, "go", append([]string{"get"}, add...)...)
}

// importsPackage reports whether any generated binding in dir imports pkg.
func importsPackage(dir, pkg string) (bool, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return false, err
	}
	for _, f := range files {
		src, err := os.ReadFile(f) //nolint:gosec // generated bindings
		if err != nil {
			return false, err
		}
		if bytes.Contains(src, []byte(`"`+pkg)) {
			return true, nil
		}
	}
	return false, nil
}

// command runs name in dir, its output going to ours.
func command(ctx context.Context, dir, name string, args ...string) error {
	return run(exec.CommandContext(ctx, name, args...), dir) //nolint:gosec // fixed tools with the Backend's own paths
}

func run(cmd *exec.Cmd, dir string) error {
	cmd.Dir = dir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	err := cmd.Run()
	name, args := cmd.Args[0], cmd.Args[1:]
	runlog.Command(dir, name, args, err)
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return fmt.Errorf("%s exited with %d", name, exit.ExitCode())
	}
	return err
}
