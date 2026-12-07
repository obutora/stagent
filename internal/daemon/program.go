package daemon

import (
	"strconv"
	"time"

	"github.com/obutora/stagent/internal/notify"
	"github.com/obutora/stagent/internal/wire"
)

// Program status (OSC 7501): the holder keeps the records the session's
// programs report and sends them with holder.update; the state they make
// comes as the holder's state with source program (stateTrack.merged).

// programStatusLocked takes the records a holder.update carries (empty: none
// left) and tells a record that newly finished (done, error).
func (d *Daemon) programStatusLocked(s *session, p *wire.ProgramStatus) {
	if p.Empty() {
		p = nil
	}
	old := s.s.Program
	s.s.Program = p
	if r := programFinished(old, p); r != nil {
		d.programFinishedLocked(s, r.State == wire.ProgramError, r.Msg)
	}
	d.recomputeLocked(s, true)
}

// programFinished is the first record of cur (the root, then the children
// as shown) that is done or error and was not so in old, nil when none.
func programFinished(old, cur *wire.ProgramStatus) *wire.StatusRecord {
	if cur == nil {
		return nil
	}
	known := map[string]wire.StatusRecord{}
	if old != nil {
		if old.Root != nil {
			known[""] = *old.Root
		}
		for _, r := range old.Children {
			known[r.ID] = r
		}
	}
	finished := func(r *wire.StatusRecord) bool {
		if r.State != wire.ProgramDone && r.State != wire.ProgramError {
			return false
		}
		k, ok := known[r.ID]
		return !ok || k.State != r.State || k.Since != r.Since
	}
	if cur.Root != nil && finished(cur.Root) {
		return cur.Root
	}
	for i := range cur.Children {
		if finished(&cur.Children[i]) {
			return &cur.Children[i]
		}
	}
	return nil
}

// programFinishedLocked notifies that a program of s finished its work
// (failed: on an error) with the message msg ("" none): a turn_complete,
// at warn level when it failed, at most one per debounce interval. Every
// "a program finished" notification goes through here.
func (d *Daemon) programFinishedLocked(s *session, failed bool, msg string) {
	now := time.Now()
	if now.Sub(s.lastFinished) < time.Duration(d.eff.Notify.DebounceMs)*time.Millisecond {
		return
	}
	s.lastFinished = now
	lang := d.eff.Notify.Lang
	n := wire.NotificationData{Title: s.label(), Body: notify.Text(lang, notify.PhraseTurnComplete), Level: wire.LevelInfo, Reason: reasonTurnComplete}
	if failed {
		n.Body, n.Level = notify.Text(lang, notify.PhraseProgramError), wire.LevelWarn
	}
	n, push := programNotice(n, &wire.StatusRecord{Msg: msg})
	d.notifyLocked(s, n, push)
}

// holderCommandDone notifies a shell command of the session that ended
// after running notify.command_after_s or longer (negative: never), as a
// program that finished its work: failed when it exited with a code other
// than 0, which the in-app notification names.
func (d *Daemon) holderCommandDone(cs *connState, p wire.HolderCommandDoneParams) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.liveSessionLocked(cs, p.ID)
	after := d.eff.Notify.CommandAfterS
	if s == nil || after < 0 || p.DurationMs < int64(after)*1000 {
		return
	}
	failed := p.ExitCode != nil && *p.ExitCode != 0
	msg := ""
	if failed {
		msg = "exit " + strconv.Itoa(*p.ExitCode)
	}
	d.programFinishedLocked(s, failed, msg)
}

// programNotice adds the message of the record r (nil: none) to the
// in-app notification n; the push keeps n's fixed phrase, as the program's
// text stays in the app.
func programNotice(n wire.NotificationData, r *wire.StatusRecord) (wire.NotificationData, *wire.NotificationData) {
	push := n
	if r != nil && r.Msg != "" {
		n.Body += ": " + clipLine(r.Msg, 200)
	}
	return n, &push
}

// programBlocked is the blocked record that makes the session wait: the
// root's, else the first child's (children are shown blocked first).
func programBlocked(p *wire.ProgramStatus) *wire.StatusRecord {
	if p == nil {
		return nil
	}
	if p.Root != nil && p.Root.State == wire.ProgramBlocked {
		return p.Root
	}
	for i := range p.Children {
		if p.Children[i].State == wire.ProgramBlocked {
			return &p.Children[i]
		}
	}
	return nil
}

// programChildrenWorking counts the child records that work.
func programChildrenWorking(p *wire.ProgramStatus) int {
	n := 0
	if p != nil {
		for _, r := range p.Children {
			if r.State == wire.ProgramWorking {
				n++
			}
		}
	}
	return n
}

// programName names a session by its program's records: the root's app,
// else its title, else a child's app ("" none).
func programName(p *wire.ProgramStatus) string {
	if p == nil {
		return ""
	}
	if p.Root != nil {
		if p.Root.App != "" {
			return p.Root.App
		}
		if p.Root.Title != "" {
			return p.Root.Title
		}
	}
	for _, r := range p.Children {
		if r.App != "" {
			return r.App
		}
	}
	return ""
}

// label names s in notifications (sessionLabel): a session that runs no
// harness goes by the name of the program that reports its status.
func (s *session) label() string {
	name := s.s.Harness
	if name == "" || name == wire.HarnessOther {
		if pn := programName(s.s.Program); pn != "" {
			name = pn
		}
	}
	return sessionLabel(name, s.s.Cwd)
}
