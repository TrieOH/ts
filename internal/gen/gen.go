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
	"strings"

	"github.com/TrieOH/ts/internal/gluegen"
	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/problemgen"
	"github.com/TrieOH/ts/internal/strictmount"
)

// The oapi-codegen release ts generates with, and the runtime its bindings
// import, which gen pins in the Backend's go.mod (go mod tidy would drop it,
// since the bindings are not committed).
const (
	oapiCodegenVersion = "2.9.0"
	oapiRuntimeVersion = "1.10.0"
)

// Backend generates the Backend at root.
func Backend(ctx context.Context, root string) error {
	at := func(rel string) string { return filepath.Join(root, rel) }
	spec := at(layout.SpecFile)
	bundle := at(layout.BundleFile)

	err := problemgen.Run(spec, bundle, at(layout.ProblemsGoFile))
	if err != nil {
		return fmt.Errorf("problemgen: %w", err)
	}
	cfg := at("oapi-codegen.yaml")
	for _, step := range [][2]string{
		{"types", filepath.Join(layout.OpenAPIDir, "types.gen.go")},
		{"chi-server,strict-server", filepath.Join(layout.OpenAPIDir, "server.gen.go")},
	} {
		err = oapiCodegen(ctx, root, "--config", cfg, "-generate", step[0], "-o", step[1], bundle)
		if err != nil {
			return fmt.Errorf("oapi-codegen -generate %s: %w", step[0], err)
		}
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

// oapiCodegen runs oapi-codegen at oapiCodegenVersion: the installed binary
// when it is that version (CI, the Dockerfiles), else through go run.
func oapiCodegen(ctx context.Context, dir string, args ...string) error {
	path, err := exec.LookPath("oapi-codegen")
	if err == nil {
		out, err := exec.CommandContext(ctx, path, "--version").Output() //nolint:gosec // the binary found on PATH
		if err == nil && strings.TrimSpace(string(out)) == "v"+oapiCodegenVersion {
			return command(ctx, dir, path, args...)
		}
	}
	return command(ctx, dir, "go", append([]string{"run", "github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v" + oapiCodegenVersion}, args...)...)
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
