// Package sqlcplugin is ts's sqlc plugin. Next to the Queries sqlc writes,
// it writes DB: the same queries, each run in the transaction its context
// carries, answering named errors and the Backend's models. An operation
// calls it with no repo in between.
//
// sqlc runs the plugin's cmd with the method to call as its only argument
// (Method), so ts answers to that as well as to ts sqlc-plugin.
//
// A plugin is given the queries and tables, but not the Go that sqlc's own
// generator makes of them. Working those types out again would be a second
// copy of its rules, so the plugin has sqlc write its Go to a scratch folder
// and reads the signatures there.
package sqlcplugin

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/sqlc-dev/plugin-sdk-go/codegen"
	"github.com/sqlc-dev/plugin-sdk-go/plugin"
	"go.yaml.in/yaml/v3"

	"github.com/TrieOH/ts/internal/gluegen"
	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/problemgen"
	"github.com/TrieOH/ts/internal/queries"
	"github.com/TrieOH/ts/internal/scaffold"
)

// Method is the argument sqlc calls a process plugin with.
const Method = "/plugin.CodegenService/Generate"

// File is what the plugin writes, in layout.SQLCDir.
const File = "db.gen.go"

// Run answers one request from sqlc, on stdin and stdout.
func Run() {
	codegen.Run(func(ctx context.Context, _ *plugin.GenerateRequest) (*plugin.GenerateResponse, error) {
		root, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		src, err := Generate(ctx, root)
		if err != nil {
			return nil, err
		}
		return &plugin.GenerateResponse{Files: []*plugin.File{{Name: File, Contents: src}}}, nil
	})
}

// Generate is the DB of the Backend at root.
func Generate(ctx context.Context, root string) ([]byte, error) {
	module, err := layout.Module(root)
	if err != nil {
		return nil, err
	}
	qs, err := queries.Read(root)
	if err != nil {
		return nil, err
	}
	err = errors.Join(checkConfig(root), check(root, qs))
	if err != nil {
		return nil, err
	}
	dir, err := sqlcGo(ctx, root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	rows, err := readSource(filepath.Join(dir, "sqlc"), "")
	if err != nil {
		return nil, err
	}
	models, err := readSource(filepath.Join(root, "models"), "models")
	if err != nil {
		return nil, err
	}
	edge, err := gluegen.EdgeNames(root)
	if err != nil {
		return nil, err
	}
	return render(module, scaffold.MigrationTables(root), qs, rows, models, edge)
}

// check refuses an annotation that names an error no problem declares, or a
// constraint no migration does.
func check(root string, qs []queries.Query) error {
	named, err := problemgen.NamedErrors(root)
	if err != nil {
		return err
	}
	hasConstraint, err := problemgen.HasConstraint(root)
	if err != nil {
		return err
	}
	var problems []error
	for _, q := range qs {
		if q.NotFound != "" && !named[q.NotFound] {
			problems = append(problems, fmt.Errorf("%s: @not_found %s: no problem declares it (ts add problem not-found --shared --error %s)", q.Where(), q.NotFound, q.NotFound))
		}
		for constraint, e := range q.Conflicts {
			if !named[e] {
				problems = append(problems, fmt.Errorf("%s: @conflict %s=%s: no problem declares %s", q.Where(), constraint, e, e))
			}
			if !hasConstraint(constraint) {
				problems = append(problems, fmt.Errorf("%s: @conflict %s: no migration declares that constraint", q.Where(), constraint))
			}
		}
	}
	return errors.Join(problems...)
}

// sqlcGo has sqlc write its own Go, without plugins, to a scratch folder it
// returns: its sqlc/ is the package.
func sqlcGo(ctx context.Context, root string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(root, layout.SQLCFile)) //nolint:gosec // the backend's own config
	if err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp("", "ts-sqlc-")
	if err != nil {
		return "", err
	}
	cfg, err := goOnly(raw, root, tmp)
	if err == nil {
		err = os.WriteFile(filepath.Join(tmp, layout.SQLCFile), cfg, 0o600) //nolint:gosec // our own temp folder
	}
	if err == nil {
		cmd := exec.CommandContext(ctx, "sqlc", "generate", "-f", layout.SQLCFile) //nolint:gosec // fixed tool and arguments
		cmd.Dir = tmp
		var out []byte
		out, err = cmd.CombinedOutput()
		if err != nil {
			err = fmt.Errorf("sqlc (is env: [PATH] set on the plugin in %s?): %w\n%s", layout.SQLCFile, err, strings.TrimSpace(string(out)))
		}
	}
	if err != nil {
		_ = os.RemoveAll(tmp)
		return "", err
	}
	return tmp, nil
}

// goOnly is the config in raw without its plugins, writing to sqlc/ in dir,
// where it will be read from.
func goOnly(raw []byte, root, dir string) ([]byte, error) {
	var cfg map[string]any
	err := yaml.Unmarshal(raw, &cfg)
	if err != nil {
		return nil, err
	}
	// sqlc joins these to the config's folder even when they're absolute.
	back, err := filepath.Rel(dir, root)
	if err != nil {
		return nil, err
	}
	delete(cfg, "plugins")
	sets, _ := cfg["sql"].([]any)
	if len(sets) != 1 {
		return nil, fmt.Errorf("%s has %d sql blocks, and ts works with one", layout.SQLCFile, len(sets))
	}
	set, _ := sets[0].(map[string]any)
	delete(set, "codegen")
	for _, key := range []string{"schema", "queries"} {
		path, ok := set[key].(string)
		if !ok {
			return nil, fmt.Errorf("%s: sql[0].%s is one path", layout.SQLCFile, key)
		}
		set[key] = filepath.ToSlash(filepath.Join(back, path))
	}
	gen, _ := set["gen"].(map[string]any)
	golang, _ := gen["go"].(map[string]any)
	if golang == nil {
		return nil, fmt.Errorf("%s: sql[0].gen.go is missing", layout.SQLCFile)
	}
	golang["out"] = "sqlc"
	return yaml.Marshal(cfg)
}
