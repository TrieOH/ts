// Package scaffold is `ts add`: it writes new pieces into an existing
// Backend (a migration, a problem, ...) where the conventions in layout put
// them, editing YAML as text so what is already there survives.
package scaffold

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/kit/backend/jobs"
)

var (
	migrationFile = regexp.MustCompile(`^(\d+)_.*\.sql$`)
	migrationName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
)

// Migration writes the Backend's next goose migration, NNN_<name>.sql with
// empty Up and Down sections, and returns its path.
func Migration(root, name string) (string, error) {
	if !migrationName.MatchString(name) {
		return "", fmt.Errorf("migration name %q: use lowercase words joined by underscores, like add_widgets", name)
	}
	on, err := layout.HasDB(root)
	if err != nil {
		return "", err
	}
	if !on {
		return "", errors.New("the db part is off: this backend has no " + layout.DBDir + "/")
	}
	dir := filepath.Join(root, layout.MigrationsDir)
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	next, width := 1, 3
	for _, e := range entries {
		m := migrationFile.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		n, err := strconv.Atoi(m[1])
		if err != nil {
			return "", fmt.Errorf("%s: %w", e.Name(), err)
		}
		next = max(next, n+1)
		width = max(width, len(m[1]))
		if strings.TrimSuffix(strings.TrimPrefix(e.Name(), m[1]+"_"), ".sql") == name {
			return "", fmt.Errorf("a migration named %s already exists: %s", name, e.Name())
		}
	}
	err = os.MkdirAll(dir, 0o750)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, fmt.Sprintf("%0*d_%s.sql", width, next, name))
	err = os.WriteFile(path, []byte("-- +goose Up\n\n-- +goose Down\n"), 0o644) //nolint:gosec // source, readable like the rest of the tree
	if err != nil {
		return "", err
	}
	return path, nil
}

// FailedJobs writes the migration of the job manager's failed_jobs table, and
// returns its path.
func FailedJobs(root string) (string, error) {
	if HasTable(root, "failed_jobs") {
		return "", fmt.Errorf("%w: a migration makes failed_jobs", ErrExists)
	}
	path, err := Migration(root, "failed_jobs")
	if err != nil {
		return "", err
	}
	return path, os.WriteFile(path, []byte(jobs.FailedMigration), 0o644) //nolint:gosec // source, readable like the rest of the tree
}
