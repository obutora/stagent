package daemon

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/obutora/stagent/internal/daemonclient"
	"github.com/obutora/stagent/internal/resumerules"
	"github.com/obutora/stagent/internal/wire"
)

// Kept shells (保持シェル) across a host restart. The daemon keeps a record
// of every live kept shell (wire.KeptShell: the login shell, or a program
// followed by it; not a schedule run) with agents.json: its login shell,
// last directory and nickname, its task, and the programs its holder
// recorded (holder.resume: the one that reported its resume command over
// OSC 7577, the one found in front of the shell). Like an agent's record,
// a kept shell that ends on its own (not hung up by the user) keeps its
// record agentEndedKeep longer, and one hung up goes at once; a program
// that exited keeps its record programEndedGrace (it may have gone down
// with the host just before its shell).
//
// After a reboot every record is a stopped shell (止まったシェル; reason
// reboot), and in the same boot a kept shell whose holder went away is one
// at once (reason lost) — unless its session's agent became a stopped
// agent: resuming that agent gives the kept shell back. A stopped shell
// stays listed like a stopped agent. stopped.restore brings it back in its
// directory: its program too when the rules in force trust it, once (the
// try is recorded before anything starts). With resume.auto on, the daemon
// does that itself for the shells a reboot stopped.

// programEndedGrace is how long a program that exited still counts: the
// holder looks every 2 s, and a program may exit a moment before its shell
// as the host shuts down.
const programEndedGrace = 4 * time.Second

// keptShell is a live kept shell's record as agents.json keeps it.
type keptShell struct {
	ID       string `json:"id"`
	Shell    string `json:"shell"`
	Cwd      string `json:"cwd"`
	Nickname string `json:"nickname,omitempty"`
	Muted    bool   `json:"muted,omitempty"`
	// Groups is Session.Groups, a new pointer whenever it changes.
	Groups    *[]wire.SessionGroup `json:"groups,omitempty"`
	TaskID    string               `json:"task_id,omitempty"`
	StartedAt int64                `json:"started_at"`
	EndedAt   int64                `json:"ended_at,omitempty"`
	Reported  *wire.ProgramRecord  `json:"reported,omitempty"`
	Detected  *wire.ProgramRecord  `json:"detected,omitempty"`
}

type shellRec struct {
	a     keptShell
	prune *time.Timer // drops an ended record after agentEndedKeep
	// programs drops the program records that exited
	// programEndedGrace ago.
	programs *time.Timer
}

// stoppedShell is a stopped shell as agents.json keeps it: Tried once a
// restore took its program.
type stoppedShell struct {
	keptShell
	FoundAt int64  `json:"found_at"`
	Reason  string `json:"reason"`
	Tried   bool   `json:"tried,omitempty"`
}

// setRulesLocked takes the resume rules from the config in force.
func (d *Daemon) setRulesLocked() {
	rs, warnings := resumerules.Parse(d.eff.Resume.Defaults, d.eff.Resume.Trust, d.layout.Home)
	for _, w := range warnings {
		d.logf("daemon: config: %s", w)
	}
	d.rules = rs
}

// noteShellLocked records the kept shell s, keeping its directory and
// program records.
func (d *Daemon) noteShellLocked(s *session) {
	if !stoppedServed || d.closed || s.ended || s.s.RunID != "" {
		return
	}
	shell, ok := wire.KeptShellLogin(s.s.Command)
	if !ok {
		return
	}
	id := s.s.ID
	r := d.shells[id]
	if r == nil {
		r = &shellRec{a: keptShell{Cwd: s.s.Cwd}}
		d.shells[id] = r
	}
	if r.prune != nil {
		r.prune.Stop()
		r.prune = nil
	}
	a := r.a
	a.ID, a.Shell, a.Nickname, a.Muted, a.TaskID, a.StartedAt, a.EndedAt = id, shell, s.s.Nickname, s.s.Muted, s.s.TaskID, s.s.StartedAt, 0
	a.Groups = s.s.Groups
	if a.ID != r.a.ID || a.Shell != r.a.Shell || a.Nickname != r.a.Nickname || a.Muted != r.a.Muted || a.TaskID != r.a.TaskID || a.Groups != r.a.Groups ||
		a.StartedAt != r.a.StartedAt || r.a.EndedAt != 0 {
		r.a = a
		d.saveAgentsSoonLocked()
	}
}

// holderResume takes a kept shell's directory and program records.
func (d *Daemon) holderResume(cs *connState, p wire.HolderResumeParams) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.liveSessionLocked(cs, p.ID)
	if s == nil {
		return
	}
	d.noteShellLocked(s)
	r := d.shells[s.s.ID]
	if r == nil {
		return
	}
	if p.Cwd != "" {
		r.a.Cwd = p.Cwd
	}
	r.a.Reported, r.a.Detected = p.Reported, p.Detected
	d.pruneProgramsLocked(r)
	d.saveAgentsSoonLocked()
}

// pruneProgramsLocked drops r's program records that exited
// programEndedGrace ago, and times the next drop.
func (d *Daemon) pruneProgramsLocked(r *shellRec) {
	if r.programs != nil {
		r.programs.Stop()
		r.programs = nil
	}
	now := d.opts.Now().UnixMilli()
	next := int64(0)
	keep := func(p *wire.ProgramRecord) *wire.ProgramRecord {
		if p == nil || p.EndedAt == 0 {
			return p
		}
		due := p.EndedAt + programEndedGrace.Milliseconds()
		if due <= now {
			return nil
		}
		if next == 0 || due < next {
			next = due
		}
		return p
	}
	r.a.Reported, r.a.Detected = keep(r.a.Reported), keep(r.a.Detected)
	if next == 0 {
		return
	}
	id := r.a.ID
	r.programs = time.AfterFunc(time.Duration(next-now)*time.Millisecond, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.closed || d.shells[id] != r {
			return
		}
		d.pruneProgramsLocked(r)
		d.saveAgentsSoonLocked()
	})
}

// shellEndedLocked handles the end of session s: a lost kept shell is a
// stopped shell (unless its agent is a stopped agent), one hung up goes,
// any other keeps its record agentEndedKeep longer.
func (d *Daemon) shellEndedLocked(s *session, lost, hungUp bool) {
	if !stoppedServed || d.closed {
		return
	}
	id := s.s.ID
	r := d.shells[id]
	if r == nil || r.a.EndedAt != 0 {
		return
	}
	if r.programs != nil {
		r.programs.Stop()
	}
	switch {
	case lost:
		delete(d.shells, id)
		if !d.stoppedAgentLocked(id) {
			d.addStoppedShellLocked(stoppedShellOf(r.a, wire.StoppedLost, d.opts.Now().UnixMilli()))
			d.stoppedChangedLocked()
		}
		d.saveAgentsSoonLocked()
	case hungUp:
		delete(d.shells, id)
		d.saveAgentsSoonLocked()
	default:
		r.a.EndedAt = nowMs()
		d.saveAgentsSoonLocked()
		r.prune = time.AfterFunc(agentEndedKeep, func() {
			d.mu.Lock()
			defer d.mu.Unlock()
			if d.closed || d.shells[id] != r || r.a.EndedAt == 0 {
				return
			}
			delete(d.shells, id)
			d.saveAgentsSoonLocked()
		})
	}
}

// stoppedAgentLocked reports whether session id's agent is a stopped
// agent.
func (d *Daemon) stoppedAgentLocked(id string) bool {
	return slices.ContainsFunc(d.stopped, func(st wire.StoppedAgent) bool { return st.ID == id })
}

func stoppedShellOf(a keptShell, reason string, now int64) stoppedShell {
	a.EndedAt = 0
	return stoppedShell{keptShell: a, FoundAt: now, Reason: reason}
}

// restoreShellsLocked turns the kept shells of agents.json whose holders went
// away into stopped shells (restoreAgents, after the agents).
func (d *Daemon) restoreShellsLocked(f agentsFile, rebooted bool, now int64) {
	for _, st := range f.StoppedShells {
		if st.ID == "" || st.Shell == "" {
			continue
		}
		if rebooted && st.Reason == wire.StoppedLost && st.FoundAt >= f.SavedAt-agentEndedKeep.Milliseconds() {
			st.Reason = wire.StoppedReboot
		}
		d.addStoppedShellLocked(st)
	}
	for _, a := range f.Shells {
		if a.ID == "" || a.Shell == "" || d.stoppedAgentLocked(a.ID) {
			continue
		}
		switch {
		case rebooted:
			d.addStoppedShellLocked(stoppedShellOf(a, wire.StoppedReboot, now))
		case a.EndedAt != 0:
		case d.holderAnswers(a.ID):
			d.shells[a.ID] = &shellRec{a: a}
		default:
			d.addStoppedShellLocked(stoppedShellOf(a, wire.StoppedLost, now))
		}
	}
}

// addStoppedShellLocked adds st, replacing a stopped shell of the same id.
func (d *Daemon) addStoppedShellLocked(st stoppedShell) {
	d.stoppedShells = slices.DeleteFunc(d.stoppedShells, func(o stoppedShell) bool { return o.ID == st.ID })
	d.stoppedShells = append(d.stoppedShells, st)
}

// stoppedShellListLocked lists the stopped shells as the rules in force
// judge them, newest found_at first, then newest started_at.
func (d *Daemon) stoppedShellListLocked() []wire.StoppedShell {
	now := d.opts.Now().UnixMilli()
	out := make([]wire.StoppedShell, 0, len(d.stoppedShells))
	for _, st := range d.stoppedShells {
		if !stoppedShellExpired(st, now) {
			out = append(out, d.stoppedShellWireLocked(st))
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].FoundAt != out[j].FoundAt {
			return out[i].FoundAt > out[j].FoundAt
		}
		return out[i].StartedAt > out[j].StartedAt
	})
	return out
}

func (d *Daemon) stoppedShellWireLocked(st stoppedShell) wire.StoppedShell {
	return wire.StoppedShell{
		ID: st.ID, Shell: st.Shell, Cwd: st.Cwd, Nickname: st.Nickname, TaskID: st.TaskID,
		StartedAt: st.StartedAt, FoundAt: st.FoundAt, Reason: st.Reason, Program: d.programLocked(st, nil),
	}
}

// programLocked is what the rules in force make of st's program: the one
// that reported wins over the one found in front of the shell, which
// counts only when a detect rule names it. real: see
// resumerules.Record.Real.
func (d *Daemon) programLocked(st stoppedShell, real func(string) (string, error)) *wire.StoppedProgram {
	var rec *wire.ProgramRecord
	var v resumerules.Verdict
	if p := st.Reported; p != nil {
		rec = p
		v = d.rules.Evaluate(ruleRecord(p, real))
	} else if p := st.Detected; p != nil {
		var named bool
		if v, named = d.rules.Detect(ruleRecord(p, real)); !named {
			return nil
		}
		rec = p
	} else {
		return nil
	}
	out := &wire.StoppedProgram{
		Program: v.Program, Source: rec.Source, Cwd: rec.Cwd, ReportedAt: rec.ReportedAt,
		Trusted: v.Trusted, Rule: v.Rule, Command: v.Command, ReportedCommand: v.Reported,
		UntrustedReason: v.Reason, Tried: st.Tried,
	}
	if !v.Trusted {
		out.Rule = ""
	}
	return out
}

func ruleRecord(p *wire.ProgramRecord, real func(string) (string, error)) resumerules.Record {
	return resumerules.Record{
		Argv: p.Argv, Launch: p.Launch, Cwd: p.Cwd,
		ProgramDiffers: p.ProgramDiffers, Wrapped: p.Wrapped, Real: real,
	}
}

// stoppedShellClaimLocked reserves stopped shell i for the session
// p.SessionID a restore is about to start. The answer's Cwd is where to
// start it — the program's directory when the program is to run, else the
// shell's, or the home directory when that is gone — and its Program has
// a Command only when the program is to run: trusted by the rules in
// force (its under paths checked again with symbolic links followed), not
// tried, not left out (shell_only), its reported directory still there.
// The try is saved before the answer.
func (d *Daemon) stoppedShellClaimLocked(i int, p wire.StoppedClaimParams, now time.Time) (wire.StoppedClaimResult, error) {
	st := &d.stoppedShells[i]
	if c, ok := d.claims[p.ID]; ok && c.session != p.SessionID && now.Sub(c.at) < claimFor {
		return wire.StoppedClaimResult{}, wire.Errorf(wire.ErrBusy, "stopped shell %s is being restored", p.ID)
	}
	d.claims[p.ID] = stoppedClaim{session: p.SessionID, at: now}
	out := d.stoppedShellWireLocked(*st)
	cwd := out.Cwd
	if prog := out.Program; prog != nil {
		run := prog.Trusted && !prog.Tried && !p.ShellOnly
		if run {
			checked := d.programLocked(*st, filepath.EvalSymlinks)
			run = checked.Trusted && slices.Equal(checked.Command, prog.Command)
		}
		rec := st.Reported
		if rec == nil {
			rec = st.Detected
		}
		if run && rec.CwdReported && !isDir(rec.Cwd) {
			run = false // the directory the program named is gone
		}
		if run {
			st.Tried, prog.Tried = true, true
			d.saveAgentsLocked()
			if isDir(prog.Cwd) {
				cwd = prog.Cwd
			}
		} else {
			prog.Command = nil
		}
	}
	if !isDir(cwd) {
		cwd = d.layout.Home
	}
	out.Cwd = cwd
	return wire.StoppedClaimResult{Shell: &out}, nil
}

func isDir(p string) bool {
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// autoRestore restores the stopped shells ids by itself (resume.auto):
// each is claimed like stopped.restore's and started as a detached
// holder; a failure releases the claim, and the shell stays listed.
func (d *Daemon) autoRestore(ids []string) {
	defer d.wg.Done()
	exe, err := daemonclient.Exe()
	if err != nil {
		d.logf("daemon: restoring kept shells: %v", err)
		return
	}
	var env []string
	for _, id := range ids {
		sid := wire.NewSessionID()
		claim := wire.StoppedClaimParams{ID: id, SessionID: sid}
		res, err := d.stoppedClaim(claim)
		if err != nil || res.Shell == nil {
			continue
		}
		if env == nil {
			env = d.detachedEnv("restoring kept shells")
		}
		var program []string
		if res.Shell.Program != nil {
			program = res.Shell.Program.Command
		}
		var extra []string
		if res.Shell.TaskID != "" {
			extra = append(extra, "--task="+res.Shell.TaskID)
		}
		if _, _, err := d.spawnDetached(exe, sid, res.Shell.Cwd, extra, wire.RestoreCommand(res.Shell.Shell, program), env); err != nil {
			d.logf("daemon: restoring kept shell %s: %v", id, err)
			d.stoppedUnclaim(claim)
		}
	}
}
