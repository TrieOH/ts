// Package layout is the one place the generators keep a Backend's
// conventions (ADR-0025): where each file lives, how the Backend's root and
// Go module are found, and which optional parts are on. There is no
// manifest: a part is on when the file or folder that makes it exists.
//
// Paths are relative to the Backend's root, the folder holding SpecFile.
package layout

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// The files and folders of a Backend, relative to its root.
// KitModule is the runtime kit every Backend requires.
const KitModule = "github.com/TrieOH/ts/kit"

const (
	// SpecFile is the Backend's root spec; its folder is the Backend's root.
	SpecFile = "api-spec.yml"
	// BundleFile is the spec bundled with its features and problems.
	BundleFile = "api-spec.gen.yml"
	// ProblemsFile holds the Backend's own problems. It turns the problems
	// part on.
	ProblemsFile = "problems.yml"
	// SharedProblemsFile is the problems every Backend of a repo shares,
	// next to the Backends' folders (api/problems.yml in TheTree). Read
	// only when the problems part is on, and only when it exists.
	SharedProblemsFile = "../problems.yml"
	// FeaturesDir holds one folder per feature.
	FeaturesDir = "internal/features"
	// FeatureSpec is the spec of a feature, inside its folder.
	FeatureSpec = "spec.yml"
	// OpenAPIDir is oapi-codegen's package.
	OpenAPIDir = "internal/openapi"
	// AppDir is the package with Build and the generated server type.
	AppDir = "internal/app"
	// ProblemsGoFile is the generated problems package.
	ProblemsGoFile = "internal/problems/problems.gen.go"
	// ModelsDir is the package of the Backend's own types, whose schemas the
	// bundle gets from them (internal/gomodel).
	ModelsDir = "models"
	// ErrsDir is the package of the Backend's named errors.
	ErrsDir = "errs"
	// ErrsGoFile is the generated part of ErrsDir.
	ErrsGoFile = ErrsDir + "/errs.gen.go"
	// DBDir holds migrations and queries. It turns the db part on.
	DBDir = "db"
	// MigrationsDir holds the goose migrations, NNN_<name>.sql.
	MigrationsDir = DBDir + "/migrations"
	// QueriesDir holds sqlc's queries, one file per feature.
	QueriesDir = DBDir + "/queries"
	// SQLCFile is sqlc's config. The db part needs it.
	SQLCFile = "sqlc.yaml"
	// SQLCDir is sqlc's generated package.
	SQLCDir = "internal/sqlc"
	// CacheTagsDir is the package that names what the edge-cached reads
	// hold, for x-cache-tags and x-cache-purge.
	CacheTagsDir = "internal/cachetags"
	// CloudflareDir holds the Backend's Worker. It turns the cloudflare
	// part on.
	CloudflareDir = "cloudflare"
)

// FindRoot walks up from dir to the first folder holding SpecFile and
// returns it, so the generators work from anywhere inside a Backend.
func FindRoot(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for d := abs; ; d = filepath.Dir(d) {
		ok, err := exists(filepath.Join(d, SpecFile))
		if err != nil {
			return "", err
		}
		if ok {
			return d, nil
		}
		if filepath.Dir(d) == d {
			return "", fmt.Errorf("%s: not inside a backend (no %s here or above)", abs, SpecFile)
		}
	}
}

// Module is the Go module of the Backend at root, from its go.mod.
func Module(root string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(root, "go.mod")) //nolint:gosec // the Backend's own go.mod
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(string(raw)) {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.Trim(strings.TrimSpace(rest), `"`), nil
		}
	}
	return "", errors.New(filepath.Join(root, "go.mod") + " declares no module")
}

// HasProblems reports whether the problems part is on: the Backend has its
// own ProblemsFile.
func HasProblems(root string) (bool, error) { return exists(filepath.Join(root, ProblemsFile)) }

// HasDB reports whether the db part is on: the Backend has DBDir.
func HasDB(root string) (bool, error) { return exists(filepath.Join(root, DBDir)) }

// HasCloudflare reports whether the cloudflare part is on: the Backend has
// CloudflareDir.
func HasCloudflare(root string) (bool, error) { return exists(filepath.Join(root, CloudflareDir)) }

func exists(path string) (bool, error) {
	_, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// FindBackends lists the Backends at or below dir, as absolute paths: every
// folder holding SpecFile, without descending into a Backend once found,
// nor into hidden folders or node_modules.
func FindBackends(dir string) ([]string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	var roots []string
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		name := d.Name()
		if path != dir && (strings.HasPrefix(name, ".") || name == "node_modules") {
			return filepath.SkipDir
		}
		ok, err := exists(filepath.Join(path, SpecFile))
		if err != nil {
			return err
		}
		if ok {
			roots = append(roots, path)
			return filepath.SkipDir
		}
		return nil
	})
	return roots, err
}

// Name returns the Backend's name at root: its cmd/<name> binary when there is
// a single command (or one matching the folder's basename), falling back to
// filepath.Base(root).
func Name(root string) string {
	base := filepath.Base(filepath.Clean(root))
	entries, err := os.ReadDir(filepath.Join(root, "cmd"))
	if err != nil {
		return base
	}
	var cmds []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if e.Name() == base {
			return base
		}
		cmds = append(cmds, e.Name())
	}
	if len(cmds) == 1 {
		return cmds[0]
	}
	return base
}

// FindSharedProblems locates the repo's shared problems file for the Backend
// at root: ../problems.yml first, then api/problems.yml or problems.yml at the
// enclosing go.work root (if any). Returns ("", false, nil) when none exists.
func FindSharedProblems(root string) (string, bool, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", false, err
	}
	own := filepath.Join(abs, ProblemsFile)
	candidates := []string{filepath.Clean(filepath.Join(abs, SharedProblemsFile))}
	if wsRoot := findWorkRoot(abs); wsRoot != "" {
		for _, c := range []string{
			filepath.Join(wsRoot, "api", ProblemsFile),
			filepath.Join(wsRoot, ProblemsFile),
		} {
			c = filepath.Clean(c)
			if c != own && !slices.Contains(candidates, c) {
				candidates = append(candidates, c)
			}
		}
	}
	for _, c := range candidates {
		ok, err := exists(c)
		if err != nil {
			return "", false, err
		}
		if ok {
			return c, true, nil
		}
	}
	return "", false, nil
}

func findWorkRoot(dir string) string {
	for d := dir; ; d = filepath.Dir(d) {
		ok, err := exists(filepath.Join(d, "go.work"))
		if err == nil && ok {
			return d
		}
		if filepath.Dir(d) == d {
			return ""
		}
	}
}

// FindApp walks up from dir to the app around it: the first folder with
// both a go.work and a justfile, which ts new app writes.
func FindApp(dir string) (string, bool) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	for d := abs; ; d = filepath.Dir(d) {
		_, workErr := os.Stat(filepath.Join(d, "go.work"))
		_, justErr := os.Stat(filepath.Join(d, "justfile"))
		if workErr == nil && justErr == nil {
			return d, true
		}
		if filepath.Dir(d) == d {
			return "", false
		}
	}
}
