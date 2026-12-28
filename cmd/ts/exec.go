package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/TrieOH/ts/internal/layout"
	"github.com/TrieOH/ts/internal/runlog"
	"github.com/TrieOH/ts/internal/scaffold"
)

func interruptible() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

func abs(p string) string {
	a, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return a
}

// run runs a command in dir with ts's own output.
func run(ctx context.Context, dir, name string, args ...string) error {
	return runEnv(ctx, dir, nil, name, args...)
}

// runWith starts the backend at root with more variables in its environment.
func runWith(ctx context.Context, root string, env []string) error {
	return runEnv(ctx, root, env, "go", "run", "./cmd/"+layout.Name(root))
}

func runEnv(ctx context.Context, dir string, env []string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // go itself, with ts's own arguments
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	err := cmd.Run()
	runlog.Command(dir, name, args, err)
	if err != nil {
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}

// gitInit makes the new app a git repo, unless it sits inside one already
// or git isn't installed.
func gitInit(ctx context.Context, dir string) error {
	_, err := exec.LookPath("git")
	if err != nil {
		return nil //nolint:nilerr // no git, no repo; nothing else depends on it
	}
	inside := exec.CommandContext(ctx, "git", "-C", filepath.Dir(dir), "rev-parse", "--is-inside-work-tree") //nolint:gosec // git, on the folder ts was asked to write
	if inside.Run() == nil {
		return nil
	}
	return run(ctx, dir, "git", "init", "--quiet")
}

// joinWorkspace adds the Backend at dir to go.work and its go.mod to the
// other Backends' Dockerfiles, and returns its path in the workspace.
func joinWorkspace(ctx context.Context, w *scaffold.Workspace, dir string) (string, error) {
	self, err := filepath.Rel(w.Root, dir)
	if err != nil {
		return "", err
	}
	err = run(ctx, w.Root, "go", "work", "use", "./"+filepath.ToSlash(self))
	if err != nil {
		return "", err
	}
	changed, err := scaffold.AddToDockerfiles(w, self)
	for _, f := range changed {
		fmt.Println("added its go.mod to", f)
	}
	if errors.Is(err, scaffold.ErrWireByHand) {
		fmt.Fprintln(os.Stderr, err)
		return self, nil
	}
	return self, err
}

// wire passes new features to server.New in Build, or prints the lines.
func wire(root string) error {
	wired, err := scaffold.Wire(root)
	if errors.Is(err, scaffold.ErrWireByHand) {
		fmt.Fprintln(os.Stderr, err)
		return nil
	}
	if err != nil {
		return err
	}
	for _, f := range wired {
		fmt.Println("wired", f, "into server.New")
	}
	return nil
}

func rel(root, path string) string {
	r, err := filepath.Rel(root, path)
	if err != nil {
		return path
	}
	return r
}

// snapshot holds copies of what a change may touch, to put back.
type snapshot struct {
	tmp   string
	items []snapItem
}

type snapItem struct {
	path    string
	backup  string
	existed bool
}

// skipped are folders a snapshot neither copies nor touches on restore.
var skipped = []string{".git", "node_modules", ".wrangler", ".bin"}

func takeSnapshot(paths []string) (*snapshot, error) {
	tmp, err := os.MkdirTemp("", "ts-snapshot-")
	if err != nil {
		return nil, err
	}
	s := &snapshot{tmp: tmp}
	paths = slices.Compact(slices.Sorted(slices.Values(paths)))
	for i, p := range paths {
		if slices.ContainsFunc(paths[:i], func(q string) bool { return strings.HasPrefix(p, q+string(filepath.Separator)) }) {
			continue // inside one already kept
		}
		it := snapItem{path: p}
		_, err := os.Lstat(p)
		if err == nil {
			it.existed = true
			it.backup = filepath.Join(tmp, strconv.Itoa(i))
			err = copyTree(p, it.backup)
			if err != nil {
				s.discard()
				return nil, err
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			s.discard()
			return nil, err
		}
		s.items = append(s.items, it)
	}
	return s, nil
}

func (s *snapshot) discard() { _ = os.RemoveAll(s.tmp) }

// restore puts every kept path back: what didn't exist is removed, files
// added since are removed and the rest copied back.
func (s *snapshot) restore() error {
	var errs []error
	for _, it := range s.items {
		if !it.existed {
			errs = append(errs, os.RemoveAll(it.path))
			continue
		}
		errs = append(errs, prune(it.path, it.backup), copyTree(it.backup, it.path))
	}
	return errors.Join(errs...)
}

// prune removes what's under path and not under backup.
func prune(path, backup string) error {
	return filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() && p != path && slices.Contains(skipped, d.Name()) {
			return filepath.SkipDir
		}
		r, _ := filepath.Rel(path, p)
		_, err = os.Lstat(filepath.Join(backup, r))
		if errors.Is(err, fs.ErrNotExist) {
			err = os.RemoveAll(p) //nolint:gosec // the person's own tree, put back
			if err != nil {
				return err
			}
			if d.IsDir() {
				return filepath.SkipDir
			}
		}
		return nil
	})
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && p != src && slices.Contains(skipped, d.Name()) {
			return filepath.SkipDir
		}
		r, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, r)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(target, info.Mode().Perm()|0o700)
		case info.Mode()&fs.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			_ = os.Remove(target)
			return os.Symlink(link, target) //nolint:gosec // the person's own tree, copied
		default:
			return copyFile(p, target, info.Mode().Perm())
		}
	})
}

func copyFile(src, dst string, mode fs.FileMode) error {
	in, err := os.Open(src) //nolint:gosec // a file ts is snapshotting
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode) //nolint:gosec // its copy
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}
