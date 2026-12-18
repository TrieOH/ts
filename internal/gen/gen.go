// Package gen is `ts gen`: everything a Backend generates, in order. sqlc
// writes the queries' Go when the db part is on, problemgen bundles the spec and writes the problems package,
// oapi-codegen writes the bindings, gluegen the handlers that only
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

	"golang.org/x/mod/modfile"

	"github.com/TrieOH/ts/internal/gluegen"
	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/problemgen"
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
	err = Step("gluegen", func() error { return gluegen.Run(root, false) })
	if err != nil {
		return fmt.Errorf("gluegen: %w", err)
	}
	err = Step("strictmount", func() error {
		return strictmount.Run(root, at(filepath.Join(layout.OpenAPIDir, "mount.gen.go")), at(filepath.Join(layout.AppDir, "server.gen.go")))
	})
	if err != nil {
		return fmt.Errorf("strictmount: %w", err)
	}
	return nil
}

// queries runs sqlc when the db part is on. When no query file declares a
// query yet (sqlc refuses to run with zero queries), it writes a minimal
// internal/sqlc/db.go matching sqlc's pgx/v5 output so repos and wiring
// compile until the first query is added.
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
	if !found {
		return writeEmptySQLC(root)
	}
	_, err = exec.LookPath("sqlc")
	if err != nil {
		return errors.New("sqlc: not found on PATH; install it (https://docs.sqlc.dev/en/latest/overview/install.html)")
	}
	err = command(ctx, root, "sqlc", "generate", "-f", layout.SQLCFile)
	if err != nil {
		return fmt.Errorf("sqlc: %w", err)
	}
	return nil
}

const emptySQLCDB = `// Code generated by ts. DO NOT EDIT.
// Replaced by sqlc generate once db/queries/*.sql declares a query.

package sqlc

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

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
	err = os.WriteFile(filepath.Join(dir, "db.go"), []byte(emptySQLCDB), 0o644) //nolint:gosec // generated source, readable like sqlc's
	if err != nil {
		return fmt.Errorf("sqlc: %w", err)
	}
	return nil
}

// hasQueries reports whether any file in the queries folder declares a
// query.
func hasQueries(root string) (bool, error) {
	files, err := filepath.Glob(filepath.Join(root, layout.QueriesDir, "*.sql"))
	if err != nil {
		return false, err
	}
	for _, f := range files {
		src, err := os.ReadFile(f) //nolint:gosec // the Backend's own queries
		if err != nil {
			return false, err
		}
		if bytes.Contains(src, []byte("-- name:")) {
			return true, nil
		}
	}
	return false, nil
}

// requireRuntime adds the modules oapi-codegen's bindings import (chi and,
// once operations exist, oapi-codegen/runtime) to the Backend's go.mod when
// missing, so gluegen can load internal/openapi before go mod tidy runs.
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
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // fixed tools with the Backend's own paths
	cmd.Dir = dir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	err := cmd.Run()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return fmt.Errorf("%s exited with %d", name, exit.ExitCode())
	}
	return err
}
