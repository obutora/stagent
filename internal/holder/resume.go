package holder

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/obutora/stagent/internal/osc7577"
	"github.com/obutora/stagent/internal/ptable"
	"github.com/obutora/stagent/internal/resumerules"
	"github.com/obutora/stagent/internal/wire"
)

// The resume watch of a kept shell (wire.KeptShell; Linux and macOS, not
// as root): the shell gets a fresh OSC7577_TOKEN, and the watch records
// what a restart would need to bring the session back — the shell's
// directory, the program that reported its resume command (OSC 7577), and
// the program found running in front of the shell — and sends it to the
// daemon (holder.resume) whenever it changes. Whether a record is trusted
// is the daemon's to decide (resumerules); the watch only checks that a
// report comes from a process of this shell, as the same user on the same
// terminal, and notes what it found about the process.

const (
	// resumeTick is how often the watch looks at the process table.
	resumeTick = 2 * time.Second
	// detectAfter: a program in front of the shell for this many looks in
	// a row is recorded (a short command never is).
	detectAfter = 2
	// maxAncestors bounds the walk from a process up to the shell.
	maxAncestors = 64
	// resumeQueue bounds the reports waiting for the watch.
	resumeQueue = 8
)

// procSource reads single processes (ptable).
type procSource interface {
	Process(pid int) (ptable.Proc, bool)
	Argv(pid int) ([]string, error)
	Cwd(pid int) (string, error)
	Owner(pid int) (string, error)
}

type osProcs struct{}

func (osProcs) Process(pid int) (ptable.Proc, bool) { return ptable.Process(pid) }
func (osProcs) Argv(pid int) ([]string, error)      { return ptable.Argv(pid) }
func (osProcs) Cwd(pid int) (string, error)         { return ptable.Cwd(pid) }
func (osProcs) Owner(pid int) (string, error)       { return ptable.Owner(pid) }

// resumeWatched reports whether a session running command gets the watch
// (and the token) on this host.
func resumeWatched(command []string) bool {
	if !wire.StoppedAgentsServedOn(runtime.GOOS) || os.Geteuid() == 0 {
		return false
	}
	_, ok := wire.KeptShellLogin(command)
	return ok
}

type resumeWatchConfig struct {
	id       string
	token    string
	shellPID int
	cwd      string // the shell's directory at its start
	procs    procSource
	self     string // the user this holder runs as (ptable owner form)
	// send delivers the whole state after a change (the daemon link).
	send func(wire.HolderResumeParams)
	// lastInput is when the session last got input (unix ms).
	lastInput func() int64
}

type resumeWatch struct {
	c      resumeWatchConfig
	reader *osc7577.Reader
	bodies chan []byte

	mu       sync.Mutex
	state    wire.HolderResumeParams
	cwdAt    int64 // when the shell's directory was last read (unix ms)
	front    int   // the group in front last time (0: the shell)
	frontFor int   // looks in a row it was there
	frontAt  time.Time
}

func newResumeWatch(c resumeWatchConfig) *resumeWatch {
	return &resumeWatch{
		c: c, reader: osc7577.NewReader(c.token), bodies: make(chan []byte, resumeQueue),
		state: wire.HolderResumeParams{ID: c.id, Cwd: c.cwd},
	}
}

// report takes an OSC 7577 body from the output path; it never blocks (a
// report the queue has no room for is dropped, as a cut one would be).
func (w *resumeWatch) report(body []byte) {
	select {
	case w.bodies <- body:
	default:
	}
}

// run handles reports and looks at the process table until ctx ends.
func (w *resumeWatch) run(ctx context.Context) {
	t := time.NewTicker(resumeTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case b := <-w.bodies:
			w.handle(b, time.Now())
		case now := <-t.C:
			w.tick(now)
		}
	}
}

// current is the state as sent last.
func (w *resumeWatch) current() wire.HolderResumeParams {
	w.mu.Lock()
	defer w.mu.Unlock()
	return cloneResume(w.state)
}

func cloneResume(p wire.HolderResumeParams) wire.HolderResumeParams {
	if p.Reported != nil {
		r := *p.Reported
		p.Reported = &r
	}
	if p.Detected != nil {
		d := *p.Detected
		p.Detected = &d
	}
	return p
}

func (w *resumeWatch) changed() {
	w.c.send(cloneResume(w.state))
}

// handle reads one report at now.
func (w *resumeWatch) handle(body []byte, now time.Time) {
	rep, out := w.reader.Read(body, now)
	if out == osc7577.Ignored {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if out == osc7577.Accepted && !rep.Clear {
		if rec, ok := w.record(rep, now); ok {
			w.state.Reported = rec
			w.changed()
			return
		}
	}
	// A clear, a rejected report, or one of a process that is not of
	// this shell: the owner's record goes.
	if r := w.state.Reported; r != nil && rep.PID != 0 && r.PID == rep.PID {
		w.state.Reported = nil
		w.changed()
	}
}

// record checks the owner of an accepted report and builds its record;
// false refuses the report.
func (w *resumeWatch) record(rep osc7577.Report, now time.Time) (*wire.ProgramRecord, bool) {
	p, ok := w.c.procs.Process(rep.PID)
	if !ok {
		return nil, false
	}
	if owner, err := w.c.procs.Owner(rep.PID); err != nil || owner != w.c.self {
		return nil, false
	}
	shell, ok := w.c.procs.Process(w.c.shellPID)
	if !ok || p.TTY != shell.TTY {
		return nil, false
	}
	wrapped, ok := w.ancestry(p)
	if !ok {
		return nil, false
	}
	rec := &wire.ProgramRecord{
		Source: wire.ProgramReported, PID: rep.PID, Name: p.Name, StartedAt: startMs(p),
		Argv: rep.Argv, Cwd: rep.Cwd, CwdReported: rep.Cwd != "", ReportedAt: now.UnixMilli(), Wrapped: wrapped,
	}
	if launch, err := w.c.procs.Argv(rep.PID); err == nil && len(launch) > 0 {
		rec.Launch = launch
		rec.ProgramDiffers = !resumerules.IsProgram(launch, rep.Argv)
	}
	if rec.Cwd == "" {
		rec.Cwd, _ = w.c.procs.Cwd(rep.PID)
	}
	return rec, true
}

// ancestry walks from p up to the shell: ok is false when p is not the
// shell's descendant; wrapped when a process between them is neither a
// shell nor the same program (one that restarts itself).
func (w *resumeWatch) ancestry(p ptable.Proc) (wrapped, ok bool) {
	name := filepath.Base(p.Name)
	cur := p
	for range maxAncestors {
		if cur.PPID == w.c.shellPID {
			return wrapped, true
		}
		parent, found := w.c.procs.Process(cur.PPID)
		if !found || cur.PPID <= 1 {
			return false, false
		}
		if !wire.LoginShellName(parent.Name) && filepath.Base(parent.Name) != name {
			wrapped = true
		}
		cur = parent
	}
	return false, false
}

func startMs(p ptable.Proc) int64 {
	if p.Start.IsZero() {
		return 0
	}
	return p.Start.UnixMilli()
}

// gone reports whether the process of rec no longer runs (its pid gone or
// taken by another process).
func (w *resumeWatch) gone(rec *wire.ProgramRecord) bool {
	p, ok := w.c.procs.Process(rec.PID)
	return !ok || rec.StartedAt != 0 && startMs(p) != rec.StartedAt
}

// tick looks at the process table at now: the reported program's
// process, the program in front of the shell and, after input, the
// shell's directory.
func (w *resumeWatch) tick(now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	changed := false
	ms := now.UnixMilli()
	if r := w.state.Reported; r != nil && r.EndedAt == 0 && w.gone(r) {
		r.EndedAt = ms
		changed = true
	}
	shell, ok := w.c.procs.Process(w.c.shellPID)
	if !ok {
		if changed {
			w.changed()
		}
		return
	}
	front := 0
	if shell.Tpgid > 0 && shell.Tpgid != shell.Pgrp {
		front = shell.Tpgid
	}
	if front != w.front {
		w.front, w.frontFor = front, 0
	}
	w.frontFor++
	d := w.state.Detected
	if d != nil && d.EndedAt == 0 && (d.PID != front || w.gone(d)) {
		d.EndedAt = ms
		changed = true
	}
	if front != 0 && w.frontFor == detectAfter {
		if rec := w.detect(front, now); rec != nil {
			w.state.Detected = rec
			changed = true
		}
	}
	if front == 0 {
		if in := w.c.lastInput(); in > w.cwdAt {
			w.cwdAt = ms
			if cwd, err := w.c.procs.Cwd(w.c.shellPID); err == nil && cwd != "" && cwd != w.state.Cwd {
				w.state.Cwd = cwd
				changed = true
			}
		}
	}
	if changed {
		w.changed()
	}
}

// detect records the leader of group pgrp in front of the shell.
func (w *resumeWatch) detect(pgrp int, now time.Time) *wire.ProgramRecord {
	p, ok := w.c.procs.Process(pgrp)
	if !ok {
		return nil
	}
	wrapped, ok := w.ancestry(p)
	if !ok {
		return nil
	}
	launch, err := w.c.procs.Argv(pgrp)
	if err != nil || len(launch) == 0 {
		return nil
	}
	cwd, _ := w.c.procs.Cwd(pgrp)
	return &wire.ProgramRecord{
		Source: wire.ProgramDetected, PID: pgrp, Name: p.Name, StartedAt: startMs(p),
		Launch: slices.Clone(launch), Cwd: cwd, ReportedAt: now.UnixMilli(), Wrapped: wrapped,
	}
}

// selfOwner is the user this holder runs as, in ptable's owner form.
func selfOwner() string {
	if o, err := ptable.CurrentOwner(); err == nil {
		return o
	}
	return strconv.Itoa(os.Geteuid())
}
