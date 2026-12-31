package install

import (
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/obutora/stagent/internal/rewind"
	"github.com/obutora/stagent/internal/wire"
)

// work is a git work tree of the user's.
type work struct {
	t   *testing.T
	dir string
}

func newWork(t *testing.T, dir string) *work {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	w := &work{t, dir}
	writeFile(t, filepath.Join(dir, "main.go"), "package main\n")
	w.git("init", "-q", "-b", "main")
	w.git("add", "main.go")
	w.git("commit", "-q", "-m", "first")
	return w
}

func (w *work) git(args ...string) string {
	w.t.Helper()
	c := exec.Command("git", append([]string{"-c", "user.name=u", "-c", "user.email=u@example.com"}, args...)...)
	c.Dir = w.dir
	out, err := c.CombinedOutput()
	if err != nil {
		w.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (w *work) refs() string { return w.git("for-each-ref", "--format=%(refname)") }

func (w *work) open() *rewind.Tree {
	w.t.Helper()
	tree, err := rewind.Open(w.t.Context(), w.dir)
	if err != nil {
		w.t.Fatal(err)
	}
	return tree
}

// note notes the work tree in session's turns.json, as the daemon does.
func (w *work) note(te *testEnv, session string) {
	w.t.Helper()
	path := filepath.Join(te.l.SessionDataDir(session), rewind.NotesFile)
	notes := struct {
		Repos map[string]string `json:"repos"`
	}{map[string]string{}}
	if b, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(b, &notes); err != nil {
			w.t.Fatal(err)
		}
	}
	tree := w.open()
	notes.Repos[tree.GitDir] = tree.Repo
	b, err := json.Marshal(notes)
	if err != nil {
		w.t.Fatal(err)
	}
	writeFile(w.t, path, string(b))
}

// record records a state before turn 1 of session, an untracked file in it.
func (w *work) record(te *testEnv, session string) {
	w.t.Helper()
	writeFile(w.t, filepath.Join(w.dir, ".env"), "SECRET=1")
	w.note(te, session)
	if _, err := w.open().Record(w.t.Context(), rewind.TurnRef(session, 1), 0); err != nil {
		w.t.Fatal(err)
	}
}

// sh runs a command stagent printed for the user.
func sh(t *testing.T, dir, command string) {
	t.Helper()
	c := exec.Command("sh", "-c", command)
	c.Dir = dir
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", command, err, out)
	}
}

const (
	sidA = "00000000000000a1"
	sidB = "00000000000000a2"
)

// A purge takes this installation's states and scratch out of every
// repository, a linked worktree's and a removed worktree's included, and
// nothing else.
func TestPurgeForgetsTheStatesInTheRepositories(t *testing.T) {
	te, _ := installed(t)
	app, lib := newWork(t, te.home("src", "app")), newWork(t, te.home("src", "it's lib"))
	app.git("worktree", "add", "-q", "-b", "fix", te.home("src", "fix"))
	fix := &work{t, te.home("src", "fix")}
	app.git("worktree", "add", "-q", "-b", "done", te.home("src", "done"))
	done := &work{t, te.home("src", "done")}
	app.git("tag", "v1")
	app.git("update-ref", "refs/other/x", "HEAD")
	app.git("update-ref", "refs/stagent/turns/00000000000000ff/1", "HEAD") // another installation's

	app.record(te, sidA)
	lib.record(te, sidA)
	fix.record(te, sidB)
	done.record(te, sidB)
	app.git("update-ref", rewind.RestoreRef(sidA, 1), "HEAD")
	app.git("worktree", "remove", "--force", done.dir)
	cut := filepath.Join(fix.open().GitDir, "stagent", "restore-1", "moved")
	if err := os.MkdirAll(cut, 0o700); err != nil {
		t.Fatal(err)
	}
	app.git("pack-refs", "--all")
	files := func() map[string]string {
		all := homeTree(t, te.home("src"))
		maps.DeleteFunc(all, func(p, _ string) bool {
			return strings.Contains(p, "stagent") || strings.HasSuffix(p, "packed-refs")
		})
		return all
	}
	before := files()

	te.reload()
	if r := te.uninstall("unhook", false, false); len(r.Remaining) != 0 || !strings.Contains(app.refs(), sidA) {
		t.Fatalf("unhook: remaining %+v, refs %s", r.Remaining, app.refs())
	}
	te.reload()
	r := te.uninstall("purge", false, false)
	if len(r.Failed) != 0 || len(r.Remaining) != 0 {
		t.Fatalf("failed %+v, remaining %+v", r.Failed, r.Remaining)
	}
	want := []string{"refs/heads/done", "refs/heads/fix", "refs/heads/main", "refs/other/x", "refs/stagent/turns/00000000000000ff/1", "refs/tags/v1"}
	if got := strings.Split(app.refs(), "\n"); !slices.Equal(got, want) {
		t.Errorf("app's refs %q, want %q", got, want)
	}
	if got := lib.refs(); got != "refs/heads/main" {
		t.Errorf("lib's refs %q", got)
	}
	if exists(filepath.Dir(filepath.Dir(cut))) {
		t.Error("the scratch of a restore that was cut off stayed")
	}
	if !maps.Equal(files(), before) {
		t.Error("something else in the repositories changed")
	}
}

// What cannot be deleted, or may be a file's only copy, is named with the
// command that deletes it, and the rest is purged all the same.
func TestPurgeNamesWhatStaysInARepository(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the commands are run with sh")
	}
	te, _ := installed(t)
	moved, locked, ok := newWork(t, te.home("src", "moved")), newWork(t, te.home("src", "it's locked")), newWork(t, te.home("src", "ok"))
	for _, w := range []*work{moved, locked, ok} {
		w.record(te, sidA)
	}
	movedRepo := moved.open().Repo
	if err := os.Rename(moved.dir, moved.dir+"-away"); err != nil {
		t.Fatal(err)
	}
	moved.dir += "-away"
	// Another git command holds the ref.
	lock := filepath.Join(locked.open().Repo, filepath.FromSlash(rewind.TurnRef(sidA, 1))+".lock")
	writeFile(t, lock, "")
	kept := filepath.Join(ok.open().GitDir, "stagent", "restore-1")
	writeFile(t, filepath.Join(kept, "moved", "1"), "the only copy")

	te.reload()
	r := te.uninstall("purge", false, false)
	if exists(te.l.Root) || len(r.Failed) != 0 {
		t.Fatalf("not purged: %+v", r.Failed)
	}
	byKind := map[string]Finding{}
	for _, f := range r.Remaining {
		byKind[f.Kind] = f
	}
	if len(r.Remaining) != 3 || byKind[repoMissing].Target != movedRepo || byKind[repoRecords].Target != locked.open().Repo || byKind[repoMoved].Target != kept {
		t.Fatalf("remaining %+v", r.Remaining)
	}
	if got := ok.refs(); got != "refs/heads/main" {
		t.Errorf("ok's refs %q", got)
	}
	if got := readFile(t, filepath.Join(kept, "moved", "1")); got != "the only copy" {
		t.Errorf("the file moved out holds %q", got)
	}

	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	sh(t, moved.dir, byKind[repoMissing].Command)
	sh(t, "/", byKind[repoRecords].Command)
	sh(t, "/", byKind[repoMoved].Command)
	for _, w := range []*work{moved, locked} {
		if got := w.refs(); got != "refs/heads/main" {
			t.Errorf("%s's refs after the command: %q", w.dir, got)
		}
	}
	if exists(kept) {
		t.Error("the command did not delete the files")
	}
}

func TestPurgeWithoutGit(t *testing.T) {
	te, _ := installed(t)
	w := newWork(t, te.home("src", "app"))
	w.record(te, sidA)
	repo := w.open().Repo
	path := os.Getenv("PATH")
	t.Setenv("PATH", t.TempDir())
	te.reload()
	r := te.uninstall("purge", false, false)
	t.Setenv("PATH", path)
	if exists(te.l.Root) {
		t.Fatal("not purged")
	}
	if len(r.Remaining) != 1 || r.Remaining[0].Kind != repoRecords || r.Remaining[0].Target != repo || r.Remaining[0].Command == "" {
		t.Fatalf("remaining %+v", r.Remaining)
	}
}

func TestPurgeUnlessRunningLeavesTheStates(t *testing.T) {
	te, _ := installed(t)
	w := newWork(t, te.home("src", "app"))
	w.record(te, sidA)
	te.reload()
	te.daemon.sessions = []wire.Session{{ID: sidA, State: wire.StateIdle}}
	if r := te.uninstallUnlessRunning("purge", false, false); len(r.Running) != 1 {
		t.Fatalf("running %+v", r.Running)
	}
	if !strings.Contains(w.refs(), rewind.TurnRef(sidA, 1)) {
		t.Fatal("the states of a running session are gone")
	}
}

// The commands a purge prints are pasted into PowerShell on Windows, which
// ends a '…' string at a typographic quote too: O’Brien's folder must not
// cut a Remove-Item -Recurse -Force short.
func TestLeftoverCommandsQuoteForPowerShell(t *testing.T) {
	e := &env{goos: "windows"}
	dir := `C:\Users\O’Brien\it's ‘a‚b‛\.git`
	quoted := `'C:\Users\O’’Brien\it''s ‘‘a‚‚b‛‛\.git'`
	if got, want := e.deleteCommand(dir), "Remove-Item -Recurse -Force -LiteralPath "+quoted; got != want {
		t.Errorf("delete: %s, want %s", got, want)
	}
	git := "git --git-dir=" + quoted
	want := git + " for-each-ref --format='%(refname)' refs/stagent/ | ForEach-Object { " + git + " update-ref -d $_ }"
	if got := e.forgetCommand(dir); got != want {
		t.Errorf("forget: %s, want %s", got, want)
	}
}
