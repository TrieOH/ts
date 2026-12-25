package contract

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/problemgen"
)

// ErrNewBackend is a Backend the other revision doesn't have.
var ErrNewBackend = errors.New("the backend isn't in that revision")

// Against lists what the Backend at root changes for its clients since the
// git revision rev. It bundles both specs itself, so nothing has to be
// generated first.
func Against(ctx context.Context, root, rev string) ([]string, error) {
	after, err := problemgen.Bundle(filepath.Join(root, layout.SpecFile))
	if err != nil {
		return nil, err
	}
	dir, err := checkout(ctx, root, rev)
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	before, err := problemgen.Bundle(filepath.Join(dir, "api", filepath.Base(root), layout.SpecFile))
	if err != nil {
		return nil, fmt.Errorf("at %s: %w", rev, err)
	}
	return Compare(before, after)
}

// checkout puts what rev's spec is made of in a folder of its own: the
// Backend in api/<name>, and the shared problems next to it.
func checkout(ctx context.Context, root, rev string) (string, error) {
	git := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...) //nolint:gosec // git, on the Backend's own repo
		// A hook's GIT_DIR and the like would make git read root as the top of
		// the repo.
		cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool {
			name, _, _ := strings.Cut(v, "=")
			return slices.Contains([]string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_PREFIX"}, name)
		})
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
		}
		return out, nil
	}
	if strings.HasPrefix(rev, "-") {
		return "", fmt.Errorf("%q is not a revision", rev)
	}
	_, err := git("rev-parse", "--verify", "--quiet", rev+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("no revision %s here: fetch it, or name another with --against", rev)
	}
	_, err = git("cat-file", "-e", rev+":./"+layout.SpecFile)
	if err != nil {
		return "", ErrNewBackend
	}
	dir, err := os.MkdirTemp("", "ts-contract-")
	if err != nil {
		return "", err
	}
	archive, err := git("archive", rev) // from root, so only the Backend
	if err == nil {
		err = unpack(archive, filepath.Join(dir, "api", filepath.Base(root)))
	}
	if err == nil {
		shared, missing := git("show", rev+":"+layout.SharedProblemsFile)
		if missing == nil { // it's optional
			err = os.WriteFile(filepath.Join(dir, "api", layout.ProblemsFile), shared, 0o600)
		}
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

// unpack writes the archive's specs and Go code into dir.
func unpack(archive []byte, dir string) error {
	r := tar.NewReader(bytes.NewReader(archive))
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := path.Clean(h.Name)
		wanted := path.Ext(name) == ".yml" || path.Ext(name) == ".go" || name == "go.mod"
		if h.Typeflag != tar.TypeReg || !wanted || !filepath.IsLocal(name) {
			continue
		}
		data, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		to := filepath.Join(dir, filepath.FromSlash(name))
		err = os.MkdirAll(filepath.Dir(to), 0o750)
		if err != nil {
			return err
		}
		err = os.WriteFile(to, data, 0o600)
		if err != nil {
			return err
		}
	}
}
