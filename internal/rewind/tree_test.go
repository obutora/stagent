package rewind

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// repo is a git work tree of a test.
type repo struct {
	t   *testing.T
	dir string
}

func newRepo(t *testing.T) *repo {
	t.Helper()
	// The user's settings must not reach the tests.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &repo{t, dir}
	r.git("init", "-q", "-b", "main")
	return r
}

func (r *repo) git(args ...string) string {
	r.t.Helper()
	c := exec.Command("git", append([]string{"-c", "user.name=u", "-c", "user.email=u@example.com"}, args...)...)
	c.Dir = r.dir
	out, err := c.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *repo) path(rel string) string { return filepath.Join(r.dir, filepath.FromSlash(rel)) }

func (r *repo) write(rel, content string) {
	r.t.Helper()
	if err := os.MkdirAll(filepath.Dir(r.path(rel)), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(r.path(rel), []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *repo) remove(rel string) {
	r.t.Helper()
	if err := os.RemoveAll(r.path(rel)); err != nil {
		r.t.Fatal(err)
	}
}

func (r *repo) commit() {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "-q", "-m", "c")
}

// files is every file of the work tree but .git's: its content, its mode's
// x, or where it links to.
func (r *repo) files() map[string]string {
	r.t.Helper()
	m := map[string]string{}
	err := filepath.WalkDir(r.dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(r.dir, p)
		rel = filepath.ToSlash(rel)
		if d.Type()&os.ModeSymlink != 0 {
			to, err := os.Readlink(p)
			m[rel] = "-> " + to
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		st, err := d.Info()
		if err == nil && st.Mode()&0o100 != 0 {
			m[rel] = "x "
		}
		m[rel] += string(b)
		return err
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return m
}

func (r *repo) open() *Tree {
	r.t.Helper()
	tr, err := Open(context.Background(), r.dir)
	if err != nil {
		r.t.Fatal(err)
	}
	return tr
}

const ref = refRoot + "turns/0123456789abcdef/1"

func (r *repo) record() State {
	r.t.Helper()
	c, err := r.open().Record(context.Background(), ref, 0)
	if err != nil {
		r.t.Fatal(err)
	}
	return State{Commit: c}
}

func TestRecordTouchesNeitherIndexNorWorkTree(t *testing.T) {
	r := newRepo(t)
	r.write(".gitignore", "*.log\n")
	r.write("staged.txt", "one\n")
	r.write("changed.txt", "one\n")
	r.write("gone.txt", "one\n")
	r.commit()
	r.write("staged.txt", "two\n")
	r.git("add", "staged.txt")
	r.write("staged.txt", "three\n")
	r.write("changed.txt", "two\n")
	r.remove("gone.txt")
	r.write("new dir/日本語.txt", "untracked\n")
	r.write("out.log", "ignored\n")
	files, status, head := r.files(), r.git("status", "--porcelain"), r.git("rev-parse", "HEAD")
	index, err := os.ReadFile(r.path(".git/index"))
	if err != nil {
		t.Fatal(err)
	}

	c := r.record().Commit

	if after, err := os.ReadFile(r.path(".git/index")); err != nil || string(after) != string(index) {
		t.Fatalf("the index changed (%v)", err)
	}
	if after := r.files(); !equal(files, after) {
		t.Fatalf("the work tree changed: %q, was %q", after, files)
	}
	if r.git("status", "--porcelain") != status || r.git("rev-parse", "HEAD") != head {
		t.Fatal("the status or HEAD changed")
	}
	if got := r.git("rev-parse", ref); got != c {
		t.Fatalf("%s is %s, want %s", ref, got, c)
	}
	want := ".gitignore\nchanged.txt\nnew dir/日本語.txt\nstaged.txt"
	if got := r.git("-c", "core.quotePath=false", "ls-tree", "-r", "--name-only", c); got != want {
		t.Fatalf("recorded %q, want %q", got, want)
	}
	for path, want := range map[string]string{"staged.txt": "three", "changed.txt": "two", "new dir/日本語.txt": "untracked"} {
		if got := r.git("show", c+":"+path); got != want {
			t.Errorf("recorded %s is %q, want %q", path, got, want)
		}
	}
}

func equal(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || v != w {
			return false
		}
	}
	return true
}

func TestRecordBeforeTheFirstCommit(t *testing.T) {
	r := newRepo(t)
	r.write("a", "1")
	if got := r.git("ls-tree", "-r", "--name-only", r.record().Commit); got != "a" {
		t.Fatalf("recorded %q", got)
	}
}

// Repositories inside the work tree (agents keep worktrees there) are not
// the work tree's files, and one with no commit does not keep the rest from
// being recorded.
func TestRecordLeavesOtherRepositoriesOut(t *testing.T) {
	r := newRepo(t)
	r.write("a", "1")
	r.commit()
	r.git("worktree", "add", "-q", "inside/wt")
	r.git("init", "-q", "empty")
	r.write("empty/x", "1")
	r.write("b", "2")
	if got := r.git("ls-tree", "-r", "--name-only", r.record().Commit); got != "a\nb" {
		t.Fatalf("recorded %q, want a and b", got)
	}
}

func TestRecordOverTheLimit(t *testing.T) {
	r := newRepo(t)
	r.write("big", strings.Repeat("x", 100))
	r.commit() // what is committed adds nothing
	r.write("new", strings.Repeat("y", 50))
	tr := r.open()
	if _, err := tr.Record(context.Background(), ref, 49); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Record over the limit: %v", err)
	}
	if _, err := tr.Record(context.Background(), ref, 50); err != nil {
		t.Fatalf("Record at the limit: %v", err)
	}
}

func TestOpenOutsideGit(t *testing.T) {
	newRepo(t)
	if _, err := Open(context.Background(), t.TempDir()); !errors.Is(err, ErrNotGit) {
		t.Fatalf("Open: %v, want ErrNotGit", err)
	}
}
