package rewind

import (
	"context"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const undoRef = refRoot + "restores/0123456789abcdef/1"

func goOn() error { return nil }

func (r *repo) plan(s State) *Plan {
	r.t.Helper()
	p, err := r.open().Plan(context.Background(), s)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(p.Close)
	return p
}

// restore puts s back and returns the state it replaced, checking that
// exactly the files the plan told changed.
func (r *repo) restore(s State) State {
	r.t.Helper()
	before := r.files()
	p, undo := r.put(s)
	r.check(before, p)
	if left, _ := os.ReadDir(filepath.Join(r.open().GitDir, "stagent")); len(left) != 0 {
		r.t.Fatalf("left in .git/stagent: %v", left)
	}
	return undo
}

func (r *repo) put(s State) (*Plan, State) {
	r.t.Helper()
	p := r.plan(s)
	undo, err := p.Save(context.Background(), undoRef)
	if err != nil {
		r.t.Fatalf("%v %v", err, p.Blocked)
	}
	if err := p.Apply(goOn, nil); err != nil {
		r.t.Fatal(err)
	}
	p.Close()
	return p, undo
}

func (r *repo) check(before map[string]string, p *Plan) {
	r.t.Helper()
	after := r.files()
	did := map[string]string{}
	for path, v := range before {
		if w, ok := after[path]; !ok {
			did[path] = Delete
		} else if v != w {
			did[path] = Modify
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			did[path] = Create
		}
	}
	told := map[string]string{}
	for _, c := range p.Changes {
		told[c.Path] = c.Do
	}
	if !maps.Equal(did, told) {
		r.t.Fatalf("the restore changed %v, the plan told %v", did, told)
	}
}

func (r *repo) want(files map[string]string) {
	r.t.Helper()
	if got := r.files(); !equal(got, files) {
		r.t.Fatalf("work tree\n%q, want\n%q", got, files)
	}
}

func TestRestoreAndTakeItBack(t *testing.T) {
	r := newRepo(t)
	r.write(".gitignore", "*.log\n")
	r.write("same.txt", "same\n")
	r.write("edited.txt", "before\n")
	r.write("deleted/by/turn.txt", "before\n")
	r.commit()
	r.write("untracked.txt", "before\n")
	r.write("out.log", "ignored before\n")
	r.git("add", "untracked.txt")
	before := r.files()
	s := r.record()

	// The turn: edits, deletes, creates, commits.
	r.write("edited.txt", "after\n")
	r.write("untracked.txt", "after\n")
	r.remove("deleted")
	r.write("new/file.txt", "after\n")
	r.commit()
	r.write("out.log", "ignored after\n")
	after, head := r.files(), r.git("rev-parse", "HEAD")

	undo := r.restore(s)
	before["out.log"] = "ignored after\n" // not recorded: left alone
	r.want(before)
	if _, err := os.Lstat(r.path("new")); err == nil {
		t.Error("the directory the turn made is left empty")
	}
	if r.git("rev-parse", "HEAD") != head {
		t.Error("HEAD moved")
	}

	redo := r.restore(undo)
	r.want(after)
	r.restore(redo)
	r.want(before)
}

func TestPlanChangesNothing(t *testing.T) {
	r := newRepo(t)
	r.write("a", "1")
	r.commit()
	s := r.record()
	r.write("a", "2")
	r.write("b", "2")
	files := r.files()
	index, _ := os.ReadFile(r.path(".git/index"))
	p, q := r.plan(s), r.plan(s)
	if p.Token != q.Token {
		t.Error("two plans of the same state differ")
	}
	r.want(files)
	if after, _ := os.ReadFile(r.path(".git/index")); string(after) != string(index) {
		t.Error("the index changed")
	}
	r.write("c", "3")
	if r.plan(s).Token == p.Token {
		t.Error("the plan of a changed work tree has the same token")
	}
}

func TestRestoreModesAndLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no modes, and links need a privilege")
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "f"), []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := newRepo(t)
	link := func(to, at string) {
		t.Helper()
		if err := os.Symlink(to, r.path(at)); err != nil {
			t.Fatal(err)
		}
	}
	r.write("script", "#!/bin/sh\n")
	r.write("secret", "one")
	r.write("dir/f", "inside")
	r.write("file", "was a file")
	link("dir/f", "link")
	link("nowhere", "dangling")
	r.commit()
	os.Chmod(r.path("secret"), 0o600)
	before := r.files()
	s := r.record()

	os.Chmod(r.path("script"), 0o755)
	r.write("secret", "two")
	os.Chmod(r.path("secret"), 0o600)
	// A directory became a link out of the work tree.
	r.remove("dir")
	link(outside, "dir")
	r.remove("file")
	link("script", "file")
	r.remove("link")
	r.write("link", "now a file")
	r.remove("dangling")
	link("elsewhere", "dangling")
	after := r.files()

	undo := r.restore(s)
	r.want(before)
	if st, _ := os.Stat(r.path("secret")); st.Mode().Perm() != 0o600 {
		t.Errorf("secret came back %v", st.Mode())
	}
	r.restore(undo)
	r.want(after)
	if b, _ := os.ReadFile(filepath.Join(outside, "f")); string(b) != "outside" {
		t.Errorf("the file behind the link is %q", b)
	}
}

func TestRestoreBetweenFileAndDirectory(t *testing.T) {
	r := newRepo(t)
	r.write("a", "file")
	r.write("b/c/d", "dir")
	s := r.record()
	before := r.files()
	r.remove("a")
	r.write("a/x/y", "dir")
	r.remove("b")
	r.write("b", "file")
	after := r.files()
	undo := r.restore(s)
	r.want(before)
	r.restore(undo)
	r.want(after)
}

// The turn began to ignore a file and changed it: what it is now is in no
// snapshot of the unignored files.
func TestRestoreRecordsAFileIgnoredSince(t *testing.T) {
	r := newRepo(t)
	r.write("notes", "before")
	r.write("sub/x", "before")
	s := r.record()
	r.write(".gitignore", "notes\nsub\n")
	r.write("notes", "after")
	r.remove("sub")
	r.write("sub", "a file now")
	after := r.files()
	undo := r.restore(s)
	r.want(map[string]string{"notes": "before", "sub/x": "before"})
	r.restore(undo)
	r.want(after)
}

// The turn stopped ignoring a file that was there all along (.env): it is
// not the turn's, so it stays.
func TestRestoreLeavesAFileIgnoredThen(t *testing.T) {
	r := newRepo(t)
	r.write(".gitignore", ".env\ncache/\n")
	r.write("sub/.gitignore", "local\n")
	r.write(".env", "KEY=1")
	r.write("cache/c", "1")
	r.write("sub/local", "1")
	r.commit()
	s := r.record()
	r.write(".gitignore", "")
	r.remove("sub/.gitignore")
	r.write("made", "by the turn")
	p := r.plan(s)
	p.Close()
	want := []Reason{{".env", WhyIgnored}, {"cache/c", WhyIgnored}, {"sub/local", WhyIgnored}}
	if !slices.Equal(p.Left, want) {
		t.Fatalf("left %v, want %v", p.Left, want)
	}
	r.restore(s)
	r.want(map[string]string{
		".gitignore": ".env\ncache/\n", "sub/.gitignore": "local\n",
		".env": "KEY=1", "cache/c": "1", "sub/local": "1",
	})
}

// Rules outside the work tree are in no state's tree. One that went during
// the turn uncovers files that were there all along: they are not the
// turn's either.
func TestRestoreLeavesAFileIgnoredByARuleThatWent(t *testing.T) {
	r := newRepo(t)
	r.write(".gitignore", "*.log\n!keep.log\n")
	r.commit()
	global := filepath.Join(os.Getenv("HOME"), ".config", "git", "ignore")
	for path, rules := range map[string]string{r.path(".git/info/exclude"): "/secret\n*.tmp\nkeep.log\n", global: ".idea\n"} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(rules), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r.write("secret", "mine")
	r.write("sub/x.tmp", "mine")
	r.write(".idea/w", "mine")
	s := r.record()
	for _, path := range []string{r.path(".git/info/exclude"), global} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	r.write("sub/secret", "made by the turn")
	r.write("keep.log", "made by the turn") // .gitignore says it is not ignored
	p := r.plan(s)
	p.Close()
	want := []Reason{{".idea/w", WhyIgnored}, {"secret", WhyIgnored}, {"sub/x.tmp", WhyIgnored}}
	if !slices.Equal(p.Left, want) {
		t.Fatalf("left %v, want %v", p.Left, want)
	}
	r.restore(s)
	r.want(map[string]string{".gitignore": "*.log\n!keep.log\n", "secret": "mine", "sub/x.tmp": "mine", ".idea/w": "mine"})
}

// The files of a repository inside the work tree were not recorded. When
// the turn takes its .git away, or makes a submodule's files its own, they
// look like files the turn made.
func TestRestoreLeavesTheFilesOfARepositoryThatWent(t *testing.T) {
	lib := newRepo(t)
	lib.write("l", "1")
	lib.commit()
	r := newRepo(t)
	r.git("-c", "protocol.file.allow=always", "submodule", "add", "-q", lib.dir, "lib")
	r.write("a", "1")
	r.commit()
	r.git("init", "-q", "inner")
	r.write("inner/x", "mine")
	r.write("inner/y/z", "mine")
	s := r.record()
	r.remove("inner/.git")
	r.git("rm", "-q", "--cached", "lib")
	r.remove("lib/.git")
	r.write("a", "2")
	r.write("made", "by the turn")
	r.commit()
	p := r.plan(s)
	p.Close()
	want := []Reason{{"inner", WhyOtherRepo}, {"lib", WhySubmodule}}
	if !slices.Equal(p.Left, want) {
		t.Fatalf("left %v, want %v", p.Left, want)
	}
	undo := r.restore(s)
	got := r.files()
	if got["a"] != "1" || got["inner/x"] != "mine" || got["inner/y/z"] != "mine" || got["lib/l"] != "1" || got["made"] != "" {
		t.Fatalf("work tree %q", got)
	}
	r.restore(undo)
	if got := r.files(); got["a"] != "2" || got["made"] != "by the turn" {
		t.Fatalf("work tree after taking it back %q", got)
	}
}

// git gives some files back with other bytes than they had. The plan tells
// which, and only those.
func TestPlanTellsWhichFilesComeBackInexact(t *testing.T) {
	inexact := func(r *repo, s State) []string {
		t.Helper()
		p := r.plan(s)
		defer p.Close()
		paths, err := p.Inexact(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return paths
	}
	t.Run("line endings", func(t *testing.T) {
		r := newRepo(t)
		r.git("config", "core.autocrlf", "input")
		r.write("dos", "a\r\nb\r\n")
		r.write("unix", "a\nb\n")
		r.write("gone", "a\r\n")
		r.commit()
		r.write("untracked", "a\r\n")
		r.write("same", "a\r\n")
		s := r.record()
		for _, f := range []string{"dos", "unix", "untracked"} {
			r.write(f, "changed\n")
		}
		r.remove("gone")
		if got, want := inexact(r, s), []string{"dos", "gone", "untracked"}; !slices.Equal(got, want) {
			t.Fatalf("inexact %q, want %q", got, want)
		}
		// What the restore replaced comes back as it was, and says so.
		r.write("dos", "changed\r\n")
		undo := r.restore(s)
		if got := inexact(r, undo); len(got) != 0 {
			t.Fatalf("taking it back: inexact %q", got)
		}
	})
	// The restore wrote over a file that was ignored: the state it replaced
	// has one file more than the snapshot first had.
	t.Run("with an ignored file in the way", func(t *testing.T) {
		r := newRepo(t)
		r.git("config", "core.autocrlf", "input")
		r.write("a", "before\n")
		r.write("z", "a\r\nb\r\n")
		s := r.record()
		r.write(".git/info/exclude", "a\n")
		r.write("a", "ignored now\n")
		undo := r.restore(s)
		r.write("a", "changed\n")
		r.write("z", "changed\n")
		if got, want := inexact(r, undo), []string{"z"}; !slices.Equal(got, want) {
			t.Fatalf("inexact %q, want %q", got, want)
		}
	})
	t.Run("a filter that drops something", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("the filter is a shell command")
		}
		r := newRepo(t)
		r.git("config", "filter.strip.clean", "grep -v output")
		r.git("config", "filter.strip.smudge", "cat")
		r.write(".gitattributes", "*.nb filter=strip\n")
		r.write("with.nb", "code\noutput\n")
		r.write("without.nb", "code\n")
		s := r.record()
		r.write("with.nb", "code 2\noutput 2\n")
		r.write("without.nb", "code 2\n")
		if got, want := inexact(r, s), []string{"with.nb"}; !slices.Equal(got, want) {
			t.Fatalf("inexact %q, want %q", got, want)
		}
	})
}

func TestRestoreLeavesSubmodulesAlone(t *testing.T) {
	lib := newRepo(t)
	lib.write("l", "1")
	lib.commit()
	r := newRepo(t)
	r.git("-c", "protocol.file.allow=always", "submodule", "add", "-q", lib.dir, "lib")
	r.write("a", "1")
	r.commit()
	s := r.record()
	sub := &repo{t, r.path("lib")}
	sub.write("l", "2")
	sub.commit()
	sub.write("l", "uncommitted")
	r.write("a", "2")
	p := r.plan(s)
	p.Close()
	if want := []Reason{{"lib", WhySubmodule}}; !slices.Equal(p.Left, want) {
		t.Fatalf("left %v, want %v", p.Left, want)
	}
	head := sub.git("rev-parse", "HEAD")
	r.restore(s)
	if got := r.files(); got["a"] != "1" || got["lib/l"] != "uncommitted" || sub.git("rev-parse", "HEAD") != head {
		t.Fatalf("work tree %q", got)
	}
}

// blocked checks that s cannot be put back because of the file at path, and
// that trying leaves everything as it is.
func (r *repo) blocked(s State, path, why string) {
	r.t.Helper()
	before := r.files()
	p := r.plan(s)
	if want := []Reason{{path, why}}; !slices.Equal(p.Blocked, want) {
		r.t.Fatalf("blocked by %v, want %v", p.Blocked, want)
	}
	if _, err := p.Save(context.Background(), undoRef); !errors.Is(err, ErrBlocked) {
		r.t.Fatalf("Save: %v, want ErrBlocked", err)
	}
	if err := p.Apply(goOn, nil); !errors.Is(err, ErrBlocked) {
		r.t.Fatalf("Apply: %v, want ErrBlocked", err)
	}
	r.want(before)
}

func TestIgnoredFilesInTheWayBlock(t *testing.T) {
	r := newRepo(t)
	r.write(".gitignore", "*.log\n")
	r.write("out", "file")
	r.write("other", "1")
	s := r.record()
	r.remove("out")
	r.write("out/a", "1")
	r.write("out/keep.log", "ignored")
	r.write("other", "2")
	r.blocked(s, "out", WhyInTheWay)
}

func TestAnotherRepositoryInTheWayBlocks(t *testing.T) {
	r := newRepo(t)
	r.write("lib/x", "vendored")
	r.write("other", "1")
	s := r.record()
	r.remove("lib")
	r.git("init", "-q", "lib")
	r.write("lib/x", "theirs")
	r.write("other", "2")
	r.blocked(s, "lib/x", WhyOtherRepo)
}

// Files git was told not to look at are not what the index says.
func TestRestoreLeavesHiddenFilesAlone(t *testing.T) {
	r := newRepo(t)
	r.write("local.cfg", "1")
	r.write("sparse", "1")
	r.write("a", "1")
	r.commit()
	s := r.record()
	r.write("local.cfg", "2")
	r.write("sparse", "2")
	r.write("a", "2")
	r.commit()
	r.git("update-index", "--assume-unchanged", "local.cfg")
	r.git("update-index", "--skip-worktree", "sparse")
	r.write("local.cfg", "mine")
	r.remove("sparse")
	p := r.plan(s)
	p.Close()
	want := []Reason{{"local.cfg", WhyHidden}, {"sparse", WhyHidden}}
	if !slices.Equal(p.Left, want) {
		t.Fatalf("left %v, want %v", p.Left, want)
	}
	r.restore(s)
	r.want(map[string]string{"a": "1", "local.cfg": "mine"})
}

// git gives a file with mixed line endings back with one kind: taking the
// restore back must not.
func TestTakingBackKeepsLineEndings(t *testing.T) {
	r := newRepo(t)
	r.write(".gitattributes", "* text=auto eol=lf\n")
	r.write("f", "one\n")
	s := r.record()
	r.write("f", "one\r\ntwo\nthree\r\n")
	after := r.files()
	undo := r.restore(s)
	if undo.Raw == "" {
		t.Fatal("no byte-for-byte copy was recorded")
	}
	r.restore(undo)
	r.want(after)
}

// The attributes in force are the recorded ones, not the turn's.
func TestRestoreReadsTheRecordedAttributes(t *testing.T) {
	r := newRepo(t)
	r.write(".gitattributes", "*.bat eol=crlf\n")
	r.write("run.bat", "a\r\n")
	before := r.files()
	s := r.record()
	r.write(".gitattributes", "*.bat eol=lf\n")
	r.write("run.bat", "b\n")
	r.restore(s)
	r.want(before)
}

func TestRestoreACaseRename(t *testing.T) {
	r := newRepo(t)
	r.write("Readme.md", "1")
	r.commit()
	s := r.record()
	r.git("mv", "Readme.md", "README.md")
	r.write("README.md", "2")
	after := r.files()
	_, undo := r.put(s)
	r.want(map[string]string{"Readme.md": "1"})
	// Where Readme.md is README.md, git tells the change of one file.
	r.put(undo)
	r.want(after)
}

// Whichever step fails, everything is as it was before the restore.
func TestAFailedRestoreIsUndone(t *testing.T) {
	r := newRepo(t)
	r.write("a", "1")
	r.write("d/deep/gone", "1")
	r.write("file", "1")
	s := r.record()
	r.write("a", "2")
	r.remove("d")
	r.remove("file")
	r.write("file/now/dir", "2")
	r.write("made/by/turn", "2")
	after := r.files()
	stop := errors.New("stop")
	for steps := 0; ; steps++ {
		p := r.plan(s)
		if _, err := p.Save(context.Background(), undoRef); err != nil {
			t.Fatal(err)
		}
		n := 0
		err := p.Apply(func() error {
			if n++; n > steps {
				return stop
			}
			return nil
		}, nil)
		p.Close()
		if err == nil {
			if steps < 5 {
				t.Fatalf("done after %d steps", steps)
			}
			break
		}
		if !errors.Is(err, stop) {
			t.Fatalf("step %d: %v", steps, err)
		}
		r.want(after)
	}
	r.want(map[string]string{"a": "1", "d/deep/gone": "1", "file": "1"})
}

// A file written between the plan and its turn to be replaced is not lost.
func TestAFileChangedMeanwhileEndsTheRestore(t *testing.T) {
	r := newRepo(t)
	r.write("a", "1")
	r.write("b", "1")
	r.write("new", "1")
	s := r.record()
	for name, meddle := range map[string]func(){
		"replaced": func() { r.write("b", "typed meanwhile") },
		"deleted":  func() { r.remove("b") },
		"created":  func() { r.write("new", "typed meanwhile") },
	} {
		t.Run(name, func(t *testing.T) {
			r := &repo{t, r.dir}
			r.write("a", "2")
			r.write("b", "2")
			r.remove("new")
			p := r.plan(s)
			if _, err := p.Save(context.Background(), undoRef); err != nil {
				t.Fatal(err)
			}
			meddle()
			files := r.files()
			if err := p.Apply(goOn, nil); err == nil {
				t.Fatal("the restore went on")
			}
			r.want(files)
		})
	}
}

// What cannot be put back is kept and named.
func TestAFailedRollbackKeepsTheFiles(t *testing.T) {
	r := newRepo(t)
	r.write("a", "1")
	r.write("b", "1")
	s := r.record()
	r.write("a", "2")
	r.write("b", "2")
	p := r.plan(s)
	undo, err := p.Save(context.Background(), undoRef)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	err = p.Apply(func() error {
		if n++; n == 2 { // a is out
			r.write("a", "someone else's")
			return errors.New("stop")
		}
		return nil
	}, nil)
	p.Close()
	rb, ok := errors.AsType[*RollbackError](err)
	if !ok {
		t.Fatalf("Apply: %v, want a RollbackError", err)
	}
	if b, _ := os.ReadFile(filepath.Join(rb.Dir, "moved", "1")); string(b) != "2" {
		t.Fatalf("the file moved out holds %q", b)
	}
	r.want(map[string]string{"a": "someone else's", "b": "2"})
	r.put(undo)
	r.want(map[string]string{"a": "2", "b": "2"})

	list, err := os.ReadFile(filepath.Join(rb.Dir, "moved.txt"))
	if want := "1\t" + r.path("a") + "\n"; err != nil || string(list) != want {
		t.Fatalf("moved.txt = %q (%v), want %q", list, err, want)
	}

	// It may be the only copy, so it is never deleted; a plan that was cut
	// off before it moved anything is, once old.
	cut := filepath.Join(filepath.Dir(rb.Dir), "restore-cut")
	if err := os.MkdirAll(filepath.Join(cut, "moved"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		before time.Time
		gone   bool
	}{{time.Now().Add(-time.Hour), false}, {time.Now().Add(time.Hour), true}} {
		kept, err := ClearScratch(r.open().GitDir, c.before)
		if err != nil || !slices.Equal(kept, []string{rb.Dir}) {
			t.Fatalf("kept %v (%v), want %s", kept, err, rb.Dir)
		}
		if _, err := os.Stat(cut); (err != nil) != c.gone {
			t.Fatalf("the plan cut off: %v, want gone %v", err, c.gone)
		}
	}
}

func TestRestoreKeepsAWorkingDirectory(t *testing.T) {
	r := newRepo(t)
	r.write("a", "1")
	s := r.record()
	r.write("cwd/sub/f", "2")
	p := r.plan(s)
	if _, err := p.Save(context.Background(), undoRef); err != nil {
		t.Fatal(err)
	}
	if err := p.Apply(goOn, []string{r.path("cwd")}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.path("cwd")); err != nil {
		t.Error("the working directory is gone")
	}
	if _, err := os.Stat(r.path("cwd/sub")); err == nil {
		t.Error("the empty directory in it is left")
	}
}

func TestRestoreInALinkedWorktree(t *testing.T) {
	r := newRepo(t)
	r.write("a", "1")
	r.commit()
	dir := filepath.Join(t.TempDir(), "wt")
	r.git("worktree", "add", "-q", dir)
	wt := &repo{t, dir}
	s := wt.record()
	wt.write("a", "2")
	wt.write("b", "2")
	undo := wt.restore(s)
	wt.want(map[string]string{"a": "1"})
	wt.restore(undo)
	wt.want(map[string]string{"a": "2", "b": "2"})
	r.want(map[string]string{"a": "1"})
}

func TestPlanOfAStateThatIsGone(t *testing.T) {
	r := newRepo(t)
	r.write("a", "1")
	_, err := r.open().Plan(context.Background(), State{Commit: strings.Repeat("0", 39) + "1"})
	if !errors.Is(err, ErrNoState) {
		t.Fatalf("Plan: %v, want ErrNoState", err)
	}
}

// A required filter that fails (git-lfs missing from the daemon's PATH)
// ends the restore before it touched a file.
func TestAFailingFilterChangesNothing(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	r := newRepo(t)
	r.git("config", "filter.f.clean", "cat")
	r.git("config", "filter.f.smudge", "cat")
	r.git("config", "filter.f.required", "true")
	r.write(".gitattributes", "*.bin filter=f\n")
	r.write("x.bin", "1")
	r.write("a", "1")
	s := r.record()
	r.write("x.bin", "2")
	r.write("a", "2")
	r.git("config", "filter.f.smudge", "false")
	files := r.files()
	if _, err := r.plan(s).Save(context.Background(), undoRef); err == nil {
		t.Fatal("Save succeeded")
	}
	r.want(files)
}
