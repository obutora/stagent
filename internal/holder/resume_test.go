package holder

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/ptable"
	"github.com/obutora/stagent/internal/wire"
)

// fakeProcs is a process table for the resume watch.
type fakeProcs struct {
	procs map[int]ptable.Proc
	argv  map[int][]string
	cwd   map[int]string
	owner map[int]string
}

func (f *fakeProcs) Process(pid int) (ptable.Proc, bool) { p, ok := f.procs[pid]; return p, ok }
func (f *fakeProcs) Argv(pid int) ([]string, error) {
	if a, ok := f.argv[pid]; ok {
		return a, nil
	}
	return nil, errors.New("unreadable")
}
func (f *fakeProcs) Cwd(pid int) (string, error) {
	if c, ok := f.cwd[pid]; ok {
		return c, nil
	}
	return "", errors.New("unreadable")
}
func (f *fakeProcs) Owner(pid int) (string, error) {
	if o, ok := f.owner[pid]; ok {
		return o, nil
	}
	return "", errors.New("unreadable")
}

const (
	watchToken = "token-of-the-shell-session-1234"
	shellPID   = 100
	tty        = 7
)

var watchStart = time.Unix(1_800_000_000, 0)

// add puts process pid (child of ppid, in group pgrp) in the table.
func (f *fakeProcs) add(pid, ppid, pgrp int, name string, argv []string, cwd string) {
	f.procs[pid] = ptable.Proc{PID: pid, PPID: ppid, Name: name, Pgrp: pgrp, Tpgid: shellPID, TTY: tty, Start: watchStart.Add(time.Duration(pid) * time.Second)}
	f.argv[pid], f.cwd[pid], f.owner[pid] = argv, cwd, "501"
}

// foreground makes group pgrp the terminal's foreground.
func (f *fakeProcs) foreground(pgrp int) {
	for pid, p := range f.procs {
		p.Tpgid = pgrp
		f.procs[pid] = p
	}
}

type watchEnv struct {
	procs *fakeProcs
	w     *resumeWatch
	sent  []wire.HolderResumeParams
	input int64
}

func newWatchEnv(t *testing.T) *watchEnv {
	t.Helper()
	e := &watchEnv{procs: &fakeProcs{procs: map[int]ptable.Proc{}, argv: map[int][]string{}, cwd: map[int]string{}, owner: map[int]string{}}}
	e.procs.add(1, 0, 1, "launchd", nil, "/")
	e.procs.add(shellPID, 1, shellPID, "zsh", []string{"/bin/zsh", "-l"}, "/home/u")
	e.w = newResumeWatch(resumeWatchConfig{
		id: "00000000000000aa", token: watchToken, shellPID: shellPID, cwd: "/home/u", procs: e.procs, self: "501",
		send:      func(p wire.HolderResumeParams) { e.sent = append(e.sent, p) },
		lastInput: func() int64 { return e.input },
	})
	return e
}

func (e *watchEnv) last(t *testing.T) wire.HolderResumeParams {
	t.Helper()
	if len(e.sent) == 0 {
		t.Fatal("nothing sent")
	}
	return e.sent[len(e.sent)-1]
}

// report builds an OSC 7577 body signed with the session's token.
func report(pid int, at time.Time, argv ...string) []byte {
	enc := make([]string, len(argv))
	for i, a := range argv {
		enc[i] = base64.StdEncoding.EncodeToString([]byte(a))
	}
	keys := "pid=" + strconv.Itoa(pid) + ":time=" + strconv.FormatInt(at.Unix(), 10) + ":argv=" + strings.Join(enc, ",")
	sum := sha256.Sum256([]byte(keys + ":" + watchToken))
	return []byte(keys + ":mac=" + hex.EncodeToString(sum[:]))
}

// A program in the shell that reports is recorded with what the process
// table says of it; a report of a process outside the shell is refused and
// takes the record of its owner with it.
func TestResumeWatchRecordsReports(t *testing.T) {
	e := newWatchEnv(t)
	e.procs.add(200, shellPID, 200, "nvim", []string{"nvim", "-S", "/s/w.vim"}, "/home/u/code")
	now := watchStart.Add(time.Hour)
	e.w.handle(report(200, now, "nvim", "-S", "/s/w.vim"), now)
	got := e.last(t).Reported
	want := wire.ProgramRecord{
		Source: wire.ProgramReported, PID: 200, Name: "nvim", StartedAt: watchStart.Add(200 * time.Second).UnixMilli(),
		Argv: []string{"nvim", "-S", "/s/w.vim"}, Launch: []string{"nvim", "-S", "/s/w.vim"}, Cwd: "/home/u/code",
		ReportedAt: now.UnixMilli(),
	}
	if got == nil || got.Source != want.Source || got.PID != want.PID || got.Name != want.Name || got.StartedAt != want.StartedAt ||
		!slices.Equal(got.Argv, want.Argv) || !slices.Equal(got.Launch, want.Launch) || got.Cwd != want.Cwd ||
		got.ReportedAt != want.ReportedAt || got.ProgramDiffers || got.Wrapped || got.CwdReported {
		t.Fatalf("reported %+v, want %+v", got, want)
	}

	// Another user's terminal, outside the shell: refused, the record
	// stays.
	e.procs.add(300, 1, 300, "nvim", []string{"nvim"}, "/tmp")
	n := len(e.sent)
	e.w.handle(report(300, now, "nvim"), now)
	if len(e.sent) != n {
		t.Fatalf("a report from outside the shell changed the records: %+v", e.last(t))
	}
	// A process of the shell's that has no terminal is not on the shell's
	// terminal: refused.
	e.procs.add(250, shellPID, 250, "nvim", []string{"nvim"}, "/tmp")
	noTTY := e.procs.procs[250]
	noTTY.TTY = 0
	e.procs.procs[250] = noTTY
	e.w.handle(report(250, now, "nvim"), now)
	if len(e.sent) != n {
		t.Fatalf("a report from a process with no terminal changed the records: %+v", e.last(t))
	}
	// The owner's own report that is rejected (relative program) takes its
	// record away.
	e.w.handle(report(200, now, "./nvim"), now)
	if r := e.last(t).Reported; r != nil {
		t.Fatalf("record after its owner's rejected report %+v", r)
	}
}

// A process that is not the program it reports, or that runs under a
// program other than a shell, is recorded with that finding.
func TestResumeWatchProcessFacts(t *testing.T) {
	e := newWatchEnv(t)
	now := watchStart.Add(time.Hour)
	e.procs.add(200, shellPID, 200, "vim", []string{"vim"}, "/w")
	e.w.handle(report(200, now, "nvim"), now)
	if r := e.last(t).Reported; r == nil || !r.ProgramDiffers || r.Wrapped {
		t.Fatalf("other program: %+v", r)
	}
	e.procs.add(400, shellPID, 400, "bwrap", []string{"bwrap", "--", "lazygit"}, "/w")
	e.procs.add(401, 400, 400, "lazygit", []string{"lazygit"}, "/w")
	e.w.handle(report(401, now, "lazygit"), now)
	if r := e.last(t).Reported; r == nil || r.PID != 401 || !r.Wrapped || r.ProgramDiffers {
		t.Fatalf("sandboxed: %+v", r)
	}
}

// The record's owner exiting ends it; the daemon decides how long an ended
// one counts.
func TestResumeWatchOwnerExit(t *testing.T) {
	e := newWatchEnv(t)
	now := watchStart.Add(time.Hour)
	e.procs.add(200, shellPID, 200, "nvim", []string{"nvim"}, "/w")
	e.w.handle(report(200, now, "nvim"), now)
	e.w.tick(now.Add(time.Second))
	if r := e.last(t).Reported; r == nil || r.EndedAt != 0 {
		t.Fatalf("running owner: %+v", r)
	}
	delete(e.procs.procs, 200)
	e.w.tick(now.Add(2 * time.Second))
	if r := e.last(t).Reported; r == nil || r.EndedAt != now.Add(2*time.Second).UnixMilli() {
		t.Fatalf("exited owner: %+v", r)
	}
	// A new process that got the same pid is not the owner either.
	e.procs.add(200, shellPID, 200, "nvim", []string{"nvim"}, "/w")
	p := e.procs.procs[200]
	p.Start = p.Start.Add(time.Minute)
	e.procs.procs[200] = p
	n := len(e.sent)
	e.w.tick(now.Add(3 * time.Second))
	if len(e.sent) != n {
		t.Fatalf("recycled pid revived the record: %+v", e.last(t).Reported)
	}
}

// A program that stays in front of the shell is recorded from its command
// line; it ends when the shell is in front again.
func TestResumeWatchDetects(t *testing.T) {
	e := newWatchEnv(t)
	now := watchStart.Add(time.Hour)
	e.procs.add(500, shellPID, 500, "ssh", []string{"ssh", "devbox"}, "/home/u/x")
	e.procs.foreground(500)
	e.w.tick(now)
	for _, p := range e.sent {
		if p.Detected != nil {
			t.Fatalf("detected after one look: %+v", p.Detected)
		}
	}
	e.w.tick(now.Add(2 * time.Second))
	d := e.last(t).Detected
	if d == nil || d.Source != wire.ProgramDetected || d.PID != 500 || !slices.Equal(d.Launch, []string{"ssh", "devbox"}) ||
		d.Cwd != "/home/u/x" || d.EndedAt != 0 || d.Argv != nil {
		t.Fatalf("detected %+v", d)
	}
	e.procs.foreground(shellPID)
	e.w.tick(now.Add(4 * time.Second))
	if d := e.last(t).Detected; d == nil || d.EndedAt != now.Add(4*time.Second).UnixMilli() {
		t.Fatalf("after ssh left: %+v", d)
	}
}

// The shell's directory is read again after input, while the shell is in
// front.
func TestResumeWatchFollowsShellDir(t *testing.T) {
	e := newWatchEnv(t)
	now := watchStart.Add(time.Hour)
	e.procs.cwd[shellPID] = "/home/u/code"
	e.w.tick(now)
	for _, p := range e.sent {
		if p.Cwd == "/home/u/code" {
			t.Fatal("read without input")
		}
	}
	e.input = now.UnixMilli()
	e.w.tick(now.Add(time.Second))
	if c := e.last(t).Cwd; c != "/home/u/code" {
		t.Fatalf("cwd %q", c)
	}
}
