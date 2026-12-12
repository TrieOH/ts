// Package gen is `ts gen`: everything a Backend generates from its spec, in
// order. problemgen bundles the spec and writes the problems package,
// oapi-codegen writes the bindings, gluegen the handlers that only
// translate, strictmount the Mount glue and the server type, and problemgen
// check compares each operation's x-problems with its handler.
package gen

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/TrieOH/ts/internal/gluegen"
	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/problemgen"
	"github.com/TrieOH/ts/internal/strictmount"
)

// The runtime the oapi-codegen bindings import, which gen pins in the
// Backend's go.mod (go mod tidy would drop it, since the bindings are not
// committed). oapi-codegen itself is the version in ts's go.mod.
const oapiRuntimeVersion = "1.10.0"

// Backend generates the Backend at root.
func Backend(ctx context.Context, root string) error {
	at := func(rel string) string { return filepath.Join(root, rel) }
	spec := at(layout.SpecFile)
	bundle := at(layout.BundleFile)

	err := problemgen.Run(spec, bundle, at(layout.ProblemsGoFile))
	if err != nil {
		return fmt.Errorf("problemgen: %w", err)
	}
	err = bindings(bundle, at(layout.OpenAPIDir))
	if err != nil {
		return err
	}
	err = gluegen.Run(root, false)
	if err != nil {
		return fmt.Errorf("gluegen: %w", err)
	}
	err = strictmount.Run(root, at(filepath.Join(layout.OpenAPIDir, "mount.gen.go")), at(filepath.Join(layout.AppDir, "server.gen.go")))
	if err != nil {
		return fmt.Errorf("strictmount: %w", err)
	}
	err = command(ctx, root, "go", "get", "github.com/oapi-codegen/runtime@v"+oapiRuntimeVersion)
	if err != nil {
		return fmt.Errorf("pin oapi-codegen/runtime: %w", err)
	}
	err = problemgen.Check(spec)
	if err != nil {
		return fmt.Errorf("problemgen check: %w", err)
	}
	return nil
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
