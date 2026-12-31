// Package rewind records the state of a git work tree as a commit nobody
// checked out, and puts a recorded state back (ターンの前に戻す, #1971).
//
// Recording touches neither the work tree nor the repository's index: the
// files are added to a copy of the index, whose tree becomes a commit under
// refs/stagent/. Tracked and untracked files are in it, ignored files, the
// contents of submodules and of other repositories inside the work tree are
// not.
//
// Putting a state back (Plan) changes files only: HEAD, the branches and
// the index stay. It never loses a byte: what it replaces is recorded
// first, whatever a snapshot would not hold is left alone or keeps the
// whole restore from starting, and a restore that cannot finish puts back
// what it had moved.
package rewind

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

var (
	// ErrNotGit: the directory is in no git work tree.
	ErrNotGit = errors.New("not in a git work tree")
	// ErrTooLarge: the files a snapshot would add pass its limit.
	ErrTooLarge = errors.New("too much changed and untracked data to record")
)

// refRoot holds every ref this package makes.
const refRoot = "refs/stagent/"

// Tree is a git work tree.
type Tree struct {
	Top    string // its root
	GitDir string // its own git directory (a linked worktree's: .git/worktrees/<name>)
	Repo   string // the repository's git directory, which the worktrees share
}

// Open finds the work tree dir is in.
func Open(ctx context.Context, dir string) (*Tree, error) {
	out, err := git(ctx, cmd{dir: dir}, "rev-parse", "--show-toplevel", "--absolute-git-dir", "--git-common-dir")
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, exec.ErrNotFound) {
			return nil, err
		}
		return nil, ErrNotGit
	}
	f := strings.Split(strings.TrimRight(string(out), "\r\n"), "\n")
	if len(f) != 3 || f[0] == "" {
		return nil, ErrNotGit
	}
	t := &Tree{Top: filepath.FromSlash(f[0]), GitDir: filepath.FromSlash(f[1]), Repo: filepath.FromSlash(f[2])}
	if !filepath.IsAbs(t.Repo) { // it is told relative to dir
		t.Repo = filepath.Join(dir, t.Repo)
	}
	return t, nil
}

// cmd is how one git command runs.
type cmd struct {
	dir string
	// index is the index file it uses instead of the repository's.
	index string
	// gitDir and the work tree dir, when the work tree is not the
	// repository's own.
	gitDir string
	stdin  io.Reader
}

// git runs a git command and returns its output. Hooks do not run, no
// daemon is started for it, and the repository's index is not refreshed.
func git(ctx context.Context, c cmd, args ...string) ([]byte, error) {
	base := []string{
		"-c", "core.hooksPath=" + os.DevNull,
		"-c", "core.fsmonitor=false",
		"-c", "core.splitIndex=false",
		"-c", "core.safecrlf=false",
		"-c", "advice.addEmbeddedRepo=false",
	}
	if runtime.GOOS == "windows" {
		base = append(base, "-c", "core.longpaths=true")
	}
	p := exec.CommandContext(ctx, "git", append(base, args...)...)
	p.Dir, p.Stdin = c.dir, c.stdin
	for _, kv := range os.Environ() {
		// A GIT_DIR or GIT_INDEX_FILE of whoever started the daemon is
		// about another repository.
		if len(kv) < 4 || !strings.EqualFold(kv[:4], "GIT_") {
			p.Env = append(p.Env, kv)
		}
	}
	p.Env = append(p.Env, "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=stagent", "GIT_AUTHOR_EMAIL=stagent@localhost",
		"GIT_COMMITTER_NAME=stagent", "GIT_COMMITTER_EMAIL=stagent@localhost")
	if c.index != "" {
		p.Env = append(p.Env, "GIT_INDEX_FILE="+c.index)
	}
	if c.gitDir != "" {
		p.Env = append(p.Env, "GIT_DIR="+c.gitDir, "GIT_WORK_TREE="+c.dir)
	}
	// Asked to stop, git removes its temporary files.
	if runtime.GOOS != "windows" {
		p.Cancel = func() error { return p.Process.Signal(syscall.SIGTERM) }
	}
	p.WaitDelay = 2 * time.Second
	var stderr bytes.Buffer
	p.Stderr = &stderr
	out, err := p.Output()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil // it exited; a child it left holds its output
	}
	if err != nil {
		if ctx.Err() != nil {
			return out, fmt.Errorf("git %s: %w", args[0], context.Cause(ctx))
		}
		line, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n")
		return out, fmt.Errorf("git %s: %w: %s", args[0], err, line)
	}
	return out, nil
}

func (t *Tree) git(ctx context.Context, index string, stdin io.Reader, args ...string) ([]byte, error) {
	return git(ctx, cmd{dir: t.Top, index: index, stdin: stdin}, args...)
}

// Record keeps the state of the work tree under ref and returns its commit.
// limit (0: none) bounds the size of the files that differ from the index
// or are untracked: what the snapshot can add to the repository.
func (t *Tree) Record(ctx context.Context, ref string, limit int64) (string, error) {
	scratch, err := os.MkdirTemp("", "stagent-record-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(scratch)
	tree, n, err := t.snapshot(ctx, filepath.Join(scratch, "index"), limit)
	if err != nil {
		return "", err
	}
	return t.keep(ctx, ref, tree, n)
}

// snapshot makes index an index of the work tree as it is now and returns
// its tree, with what the tree does not tell of it.
func (t *Tree) snapshot(ctx context.Context, index string, limit int64) (tree string, n notes, err error) {
	if err := copyIndex(filepath.Join(t.GitDir, "index"), index); err != nil {
		return "", n, err
	}
	nested, size, err := t.unrecorded(ctx, index)
	if err != nil {
		return "", n, err
	}
	if limit > 0 && size > limit {
		return "", n, ErrTooLarge
	}
	set, err := t.settings(ctx)
	if err != nil {
		return "", n, err
	}
	n = notes{nested: nested, exclude: t.outerRules(set), set: set}
	if len(nested) == 0 {
		_, err = t.git(ctx, index, nil, "add", "-A", "--", ".")
	} else {
		// git refuses a repository with no commit and would record the
		// others as submodules.
		spec := ".\x00"
		for _, dir := range nested {
			spec += ":(top,exclude,literal)" + dir + "\x00"
		}
		_, err = t.git(ctx, index, strings.NewReader(spec), "add", "-A", "--pathspec-from-file=-", "--pathspec-file-nul")
	}
	if err != nil {
		return "", n, err
	}
	if n.sizes, err = t.sizes(ctx, index, set); err != nil {
		return "", n, err
	}
	tree, err = t.writeTree(ctx, index)
	return tree, n, err
}

func (t *Tree) writeTree(ctx context.Context, index string) (string, error) {
	return oneLine(t.git(ctx, index, nil, "write-tree"))
}

func oneLine(out []byte, err error) (string, error) {
	return strings.TrimSpace(string(out)), err
}

// copyIndex copies the repository's index, if it has one yet. The copy
// keeps the time: git re-reads the files as new as their index, which it
// could have missed a change of.
func copyIndex(from, to string) error {
	st, err := os.Stat(from)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := copyFile(from, to, 0o600); err != nil {
		return err
	}
	return os.Chtimes(to, st.ModTime(), st.ModTime())
}

func copyFile(from, to string, perm os.FileMode) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err = errors.Join(err, out.Close()); err != nil {
		os.Remove(to)
	}
	return err
}

// unrecorded lists what the index does not hold as it is on disk: the
// untracked repositories inside the work tree, and the size of the changed
// and untracked files.
func (t *Tree) unrecorded(ctx context.Context, index string) (nested []string, size int64, err error) {
	out, err := t.git(ctx, index, nil, "ls-files", "-z", "-o", "-m", "--exclude-standard")
	if err != nil {
		return nil, 0, err
	}
	for path := range fields(out) {
		if dir, ok := strings.CutSuffix(path, "/"); ok {
			nested = append(nested, dir)
		} else if st, err := os.Lstat(t.path(path)); err == nil && st.Mode().IsRegular() {
			size += st.Size()
		}
	}
	return nested, size, nil
}

// fields yields the NUL-terminated fields of git's -z output.
func fields(b []byte) func(yield func(string) bool) {
	return func(yield func(string) bool) {
		for len(b) > 0 {
			f, rest, _ := bytes.Cut(b, []byte{0})
			if !yield(string(f)) {
				return
			}
			b = rest
		}
	}
}

func (t *Tree) path(rel string) string { return filepath.Join(t.Top, filepath.FromSlash(rel)) }
