package daemon

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"github.com/obutora/stagent/internal/fsutil"
	"github.com/obutora/stagent/internal/limitstop"
	"github.com/obutora/stagent/internal/notify"
	"github.com/obutora/stagent/internal/usage"
	"github.com/obutora/stagent/internal/wire"
)

// Resume at reset (リセットで続ける, #2102). The daemon finds the turns of
// a session's agent that stopped on a limit window (Session.limit_stop):
//
//   - Claude Code: its StopFailure hook with error rate_limit, then the
//     end of its transcript (limitstop.Claude);
//   - Codex: no hook comes, so every ResumeTick the rollout of each live
//     Codex session is read where it grew (limitstop.Codex), and the stop
//     also ends the turn's working;
//   - omp: its Stop hook, then the end of its session file (limitstop.Omp);
//   - Antigravity CLI: its Stop hook with terminationReason ERROR, then
//     the end of its transcript (limitstop.Antigravity).
//
// The window to wait for is, of the windows the record names and the
// account's windows that ran out (usage.get's limits), the one that resets
// last; omp and Antigravity CLI name none, so their stop waits for the
// account's windows to be measured again (asked at once, looked at every
// tick). The next prompt (its hook) drops the stop.
//
// Only the user books (session.resume_at; ADR 0004). At the booking's time
// the daemon types the short "continue" of the configured language
// (notify.lang) into the agent, through the send gate (sendgate.go): not
// while the agent is busy or a menu is on its screen, nor once anyone went
// on — a prompt since the stop (claude continuing by itself included) or
// input since the booking. What happened stays in Session.resume, and a
// booking that could not be sent is notified (reason resume). The
// bookings live in <root>/state/resumes.json: one that came while the
// daemon was down is sent once its session registers again, and one the
// daemon stopped amid is never sent again (wire.SendFailed).

const (
	// defaultResumeTick is how often the bookings' times are compared with
	// the wall clock (Options.Now) and Codex's rollouts are read; a Go
	// timer may not advance while the machine sleeps.
	defaultResumeTick = 10 * time.Second
	// resumeMargin is how long after the reset a booking without a time
	// sends; resumeMarginClaude is Claude Code's, which continues by itself
	// right after the reset (autoContinueAtUsageLimit) and should go first.
	resumeMargin       = 30 * time.Second
	resumeMarginClaude = 2 * time.Minute
	// resumeRegisterGrace: after the daemon starts, how long a due booking
	// waits for its session to register again before it counts as ended.
	resumeRegisterGrace = 30 * time.Second
	// limitTailBytes is how much of a record's end is read for a stop.
	limitTailBytes = 256 << 10
	// codexReadMax bounds one read of a rollout's growth.
	codexReadMax = 1 << 20
)

// resumeRec is what the daemon keeps of one live session's limit stop and
// booking (resumes.json).
type resumeRec struct {
	Stop *wire.LimitStop `json:"stop,omitempty"`
	// Find is what tells Stop's window while it is not known yet.
	Find *stopFind `json:"find,omitempty"`
	// Resume is the booking, or how the last one went; StopAt is the
	// time of the stop it was booked against (its At).
	Resume *wire.ResumeBooking `json:"resume,omitempty"`
	StopAt int64               `json:"stop_at,omitempty"`
	// Sending: the booked prompt is being typed. A daemon that starts with
	// it set never sends it again.
	Sending bool `json:"sending,omitempty"`
}

// stopFind is the account whose windows ran out (its harness), the model
// that ran (Antigravity CLI: its quota group) and the windows the record
// named.
type stopFind struct {
	Account string         `json:"account"`
	Model   string         `json:"model,omitempty"`
	Windows []usage.Window `json:"windows,omitempty"`
}

func (r *resumeRec) empty() bool { return r.Stop == nil && r.Resume == nil }

type resumesFile struct {
	Sessions map[string]*resumeRec `json:"sessions"`
}

// ---------------------------------------------------------------------------
// Keeping

func (d *Daemon) saveResumesLocked() {
	b, err := json.MarshalIndent(resumesFile{Sessions: d.resumes}, "", "  ")
	if err == nil {
		err = fsutil.WriteFileAtomic(d.layout.Resumes, b)
	}
	if err != nil {
		d.logf("daemon: resumes: %v", err)
	}
}

// restoreResumes reads resumes.json at the daemon's start and keeps the
// entries of the sessions whose holder still answers. A booking the
// daemon stopped amid is over: it is not sent again.
func (d *Daemon) restoreResumes() {
	b, err := os.ReadFile(d.layout.Resumes)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var f resumesFile
	if err == nil {
		err = json.Unmarshal(b, &f)
	}
	if err != nil {
		d.logf("daemon: resumes: %v (starting without them)", err)
		return
	}
	now := d.opts.Now().UnixMilli()
	for id, r := range f.Sessions {
		if r == nil || r.empty() || !d.holderAnswers(id) {
			continue
		}
		if r.Sending && r.Resume != nil {
			r.Resume = &wire.ResumeBooking{State: wire.ResumeFailed, At: r.Resume.At, BookedAt: r.Resume.BookedAt, DoneAt: now, Reason: wire.SendFailed}
		}
		r.Sending = false
		d.resumes[id] = r
	}
	if len(d.resumes) != len(f.Sessions) {
		d.saveResumesLocked()
	}
}

// publishResumeLocked puts id's record into its session and tells the
// watchers.
func (d *Daemon) publishResumeLocked(id string) {
	s := d.sessions[id]
	if s == nil {
		return
	}
	s.s.LimitStop, s.s.Resume = d.resumeFieldsLocked(id)
	d.sessionChangedLocked(s)
}

// resumeFieldsLocked are id's Session.limit_stop and Session.resume, as
// copies.
func (d *Daemon) resumeFieldsLocked(id string) (*wire.LimitStop, *wire.ResumeBooking) {
	r := d.resumes[id]
	if r == nil {
		return nil, nil
	}
	var stop *wire.LimitStop
	var res *wire.ResumeBooking
	if r.Stop != nil {
		c := *r.Stop
		stop = &c
	}
	if r.Resume != nil {
		c := *r.Resume
		res = &c
	}
	return stop, res
}

// changedResumeLocked saves the records after id's changed, drops it when
// empty and tells the watchers.
func (d *Daemon) changedResumeLocked(id string) {
	if r := d.resumes[id]; r != nil && r.empty() {
		delete(d.resumes, id)
	}
	d.saveResumesLocked()
	d.publishResumeLocked(id)
}

// ---------------------------------------------------------------------------
// Finding limit stops

// limitStopReader is how the hooks of a harness tell a turn that may have
// stopped on a limit window, and its record the stop
// (daemonHarness.limitStop).
type limitStopReader struct {
	// onHook: the hook may end a turn on a limit stop that the record
	// shows.
	onHook func(event string, pl hookPayload) bool
	// read finds the stop in the end of the record.
	read func(tail []byte) (limitstop.Stop, bool)
	// account is the harness whose windows the stop's provider ran out
	// of (nil: the harness's own); false: its windows are not measured.
	account func(provider string) (string, bool)
}

// hookLimitStop tells whether a hook of harness h may end a turn on a
// limit stop that the record shows.
func hookLimitStop(h, event string, pl hookPayload) bool {
	ls := daemonHarnesses[h].limitStop
	return ls != nil && ls.onHook(event, pl)
}

// readLimitStop reads the end of the record a hook of harness h named
// (path, checked to be one of h's transcripts) for a limit stop. Not under
// Daemon.mu.
func (d *Daemon) readLimitStop(h, path string) (limitstop.Stop, bool) {
	ls := daemonHarnesses[h].limitStop
	p, _ := d.sessionTranscript(h, path)
	if ls == nil || p == "" {
		return limitstop.Stop{}, false
	}
	tail, err := readTail(p, limitTailBytes)
	if err != nil {
		return limitstop.Stop{}, false
	}
	return ls.read(tail)
}

func rawString(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

// readTail is the last n bytes of the file at path.
func readTail(path string, n int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	off := max(st.Size()-n, 0)
	b := make([]byte, st.Size()-off)
	_, err = f.ReadAt(b, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return b, nil
}

// limitStoppedLocked records that s's agent (of harness h) stopped on a
// limit, as st tells it, at now; a working its hooks left in force (Codex
// sends none at the stop) ends.
func (d *Daemon) limitStoppedLocked(s *session, h string, st limitstop.Stop, now int64) {
	account := h
	if ls := daemonHarnesses[h].limitStop; ls != nil && ls.account != nil {
		a, ok := ls.account(st.Provider)
		if !ok {
			return // its windows are not measured: no reset to wait for
		}
		account = a
	}
	r := d.resumes[s.s.ID]
	if r == nil {
		r = &resumeRec{}
		d.resumes[s.s.ID] = r
	}
	r.Stop = &wire.LimitStop{At: now}
	r.Find = &stopFind{Account: account, Model: st.Model, Windows: st.Windows}
	if !d.resolveStopLocked(r, now) {
		// Measure the account's windows again now.
		d.apiOpened = true
		d.nudgePrivateAPI()
	}
	if s.track.Hook == wire.StateWorking {
		s.track = s.track.hookState(wire.StateIdle, now)
		d.recomputeLocked(s, false)
	}
	d.changedResumeLocked(s.s.ID)
}

// resolveStopLocked tells r's stop its window and reset when they are
// known now (stopWindow), and reports whether they are.
func (d *Daemon) resolveStopLocked(r *resumeRec, now int64) bool {
	if r.Find == nil {
		return true
	}
	var account []wire.UsageLimitWindow
	for _, a := range d.limits.Report(time.UnixMilli(now)) {
		if a.Harness == r.Find.Account {
			account = append(account, a.Windows...)
		}
	}
	w, ok := stopWindow(r.Find.Windows, account, r.Find.Model, now)
	if !ok {
		return false
	}
	r.Stop.Window, r.Stop.Label, r.Stop.ResetsAt = w.ID, w.Label, w.ResetsAt
	r.Find = nil
	return true
}

// stopWindow is the window a limit stop waits for: of the windows the
// record named and the account's windows that ran out (100% or more, reset
// ahead) — for an Antigravity CLI model, those of its quota group — the one
// whose reset is last.
func stopWindow(named []usage.Window, account []wire.UsageLimitWindow, model string, now int64) (usage.Window, bool) {
	var best usage.Window
	take := func(w usage.Window) {
		if w.ResetsAt > now && w.ResetsAt > best.ResetsAt {
			best = w
		}
	}
	for _, w := range named {
		take(w)
	}
	for _, w := range account {
		if w.UsedPercent != nil && *w.UsedPercent >= 100 && agyGroupOf(model, w.Window) {
			take(usage.Window{ID: w.Window, Label: w.Label, ResetsAt: w.ResetsAt})
		}
	}
	return best, best.ID != ""
}

// agyGroupOf reports whether window belongs to the quota group of
// Antigravity CLI's model: Claude and GPT models share the scoped windows,
// its own models (Gemini, the orchestrators) the plain ones. Any window
// for an unknown model ("": not Antigravity CLI, or not in the record's
// end).
func agyGroupOf(model, window string) bool {
	m := strings.ToLower(model)
	switch {
	case m == "":
		return true
	case strings.HasPrefix(m, "claude") || strings.HasPrefix(m, "gpt"):
		return wire.UsageWindowScoped(window)
	}
	return !wire.UsageWindowScoped(window)
}

// limitPromptLocked follows a prompt of s at now: it drops s's limit stop
// and the result of its last booking (a booking in force stays: it is sent
// or not at its time).
func (d *Daemon) limitPromptLocked(s *session, now int64) {
	s.promptAt = now
	r := d.resumes[s.s.ID]
	if r == nil || r.Stop == nil && (r.Resume == nil || r.Resume.State == wire.ResumeBooked) {
		return
	}
	r.Stop, r.Find = nil, nil
	if r.Resume != nil && r.Resume.State != wire.ResumeBooked {
		r.Resume = nil
	}
	d.changedResumeLocked(s.s.ID)
}

// ---------------------------------------------------------------------------
// Booking

// resumeAt is session.resume_at.
func (d *Daemon) resumeAt(p wire.ResumeAtParams) (wire.ResumeBooking, error) {
	if p.ID == "" {
		return wire.ResumeBooking{}, wire.Errorf(wire.ErrBadRequest, "%s: id is empty", wire.MethodSessionResumeAt)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.sessions[p.ID]
	if s == nil || s.ended {
		return wire.ResumeBooking{}, wire.Errorf(wire.ErrNotFound, "no live session %s", p.ID)
	}
	r := d.resumes[p.ID]
	if r == nil || r.Stop == nil {
		return wire.ResumeBooking{}, wire.Errorf(wire.ErrBadRequest, "%s: session %s did not stop on a limit", wire.MethodSessionResumeAt, p.ID)
	}
	at := p.At
	switch {
	case at == 0 && r.Stop.ResetsAt == 0:
		return wire.ResumeBooking{}, wire.Errorf(wire.ErrBadRequest, "%s: the reset of session %s's limit is not known yet; give at", wire.MethodSessionResumeAt, p.ID)
	case at == 0:
		margin := resumeMargin
		if s.s.Harness == wire.HarnessClaude {
			margin = resumeMarginClaude
		}
		at = r.Stop.ResetsAt + margin.Milliseconds()
	case at < r.Stop.ResetsAt:
		return wire.ResumeBooking{}, wire.Errorf(wire.ErrBadRequest, "%s: at is before the reset of the limit", wire.MethodSessionResumeAt)
	}
	r.Resume = &wire.ResumeBooking{State: wire.ResumeBooked, At: at, BookedAt: d.opts.Now().UnixMilli()}
	r.StopAt, r.Sending = r.Stop.At, false
	d.changedResumeLocked(p.ID)
	return *r.Resume, nil
}

// resumeCancel is session.resume_cancel: the booking, or the result of the
// last one, goes.
func (d *Daemon) resumeCancel(p wire.SessionRef) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.sessions[p.ID]
	if s == nil {
		return wire.Errorf(wire.ErrNotFound, "no session %s", p.ID)
	}
	r := d.resumes[p.ID]
	if r == nil || r.Resume == nil || r.Sending {
		return nil
	}
	r.Resume = nil
	d.changedResumeLocked(p.ID)
	return nil
}

// ---------------------------------------------------------------------------
// Sending

// runResumes compares the bookings' times with the wall clock and reads
// Codex's rollouts every ResumeTick.
func (d *Daemon) runResumes() {
	t := time.NewTicker(d.opts.ResumeTick)
	defer t.Stop()
	tails := map[string]*codexTail{}
	for {
		select {
		case <-d.shutdown:
			return
		case <-t.C:
		}
		d.pollCodexStops(tails)
		d.tickResumes()
	}
}

// dueResume is a booked prompt to type into session id.
type dueResume struct {
	id, text string
}

// tickResumes resolves the stops whose window was not known and sends the
// bookings whose time came, one by one.
func (d *Daemon) tickResumes() {
	now := d.opts.Now().UnixMilli()
	d.mu.Lock()
	var due []dueResume
	for id, r := range d.resumes {
		if r.Find != nil && d.resolveStopLocked(r, now) {
			d.changedResumeLocked(id)
		}
		if r.Resume == nil || r.Resume.State != wire.ResumeBooked || r.Sending || r.Resume.At > now {
			continue
		}
		s := d.sessions[id]
		if s == nil && time.Since(d.started) < resumeRegisterGrace {
			continue // its holder registers again after a restart
		}
		if block := d.sendBlockLocked(s, sendGate{promptSince: r.StopAt, inputSince: r.Resume.BookedAt}); block != "" {
			d.resumeDoneLocked(id, block, now)
			continue
		}
		r.Sending = true
		d.saveResumesLocked()
		due = append(due, dueResume{id: id, text: notify.Text(d.eff.Notify.Lang, notify.PhraseResumeContinue)})
	}
	d.mu.Unlock()
	for _, x := range due {
		reason := d.sendMessage(x.id, x.text)
		d.mu.Lock()
		d.resumeDoneLocked(x.id, reason, d.opts.Now().UnixMilli())
		d.mu.Unlock()
	}
}

// resumeDoneLocked records how session id's booking went at now: sent
// (reason ""), or not, which is notified.
func (d *Daemon) resumeDoneLocked(id, reason string, now int64) {
	r := d.resumes[id]
	if r == nil || r.Resume == nil {
		return
	}
	res := *r.Resume
	res.DoneAt, res.Reason, res.State = now, reason, wire.ResumeSent
	if reason != "" {
		res.State = wire.ResumeFailed
	}
	r.Resume, r.Sending = &res, false
	s := d.sessions[id]
	if reason != "" {
		label := ""
		if s != nil {
			label = sessionLabel(s.s.Harness, s.s.Cwd)
		}
		n := wire.NotificationData{Title: label, Body: notify.Text(d.eff.Notify.Lang, resumePhrase(reason)), Level: wire.LevelWarn, Reason: wire.ReasonResume, SessionID: id}
		d.notifyLocked(s, n, nil)
	}
	if s != nil && !s.ended {
		d.changedResumeLocked(id)
		return
	}
	// An ended session keeps showing the result while it is listed.
	delete(d.resumes, id)
	d.saveResumesLocked()
	if s != nil {
		s.s.LimitStop, s.s.Resume = nil, &res
		d.sessionChangedLocked(s)
	}
}

// resumePhrase is the body of the notification of a booking not sent for
// reason.
func resumePhrase(reason string) notify.Phrase {
	switch reason {
	case wire.SendBusy:
		return notify.PhraseResumeBusy
	case wire.SendMenuOpen:
		return notify.PhraseResumeMenuOpen
	case wire.SendNewerInput:
		return notify.PhraseResumeNewerInput
	case wire.SendEnded:
		return notify.PhraseResumeEnded
	}
	return notify.PhraseResumeFailed
}

// resumeSessionEndedLocked follows the end of s: a booking still waiting
// is not sent (notified), and its record goes.
func (d *Daemon) resumeSessionEndedLocked(s *session) {
	r := d.resumes[s.s.ID]
	if r == nil {
		return
	}
	if r.Resume != nil && r.Resume.State == wire.ResumeBooked && !r.Sending {
		d.resumeDoneLocked(s.s.ID, wire.SendEnded, d.opts.Now().UnixMilli())
		return
	}
	if r.Sending {
		return // the send in progress records its end
	}
	delete(d.resumes, s.s.ID)
	d.saveResumesLocked()
}

// ---------------------------------------------------------------------------
// Codex

// codexTail is how far the stop reader read one Codex session's rollout,
// and what it read. Kept by runResumes alone.
type codexTail struct {
	cur  rolloutCursor
	read limitstop.Codex
}

// pollCodexStops reads, of each live Codex session's rollout, what was
// appended since the last look; a rollout seen the first time is read
// from its end on.
func (d *Daemon) pollCodexStops(tails map[string]*codexTail) {
	type live struct{ id, path string }
	var ls []live
	d.mu.Lock()
	for id, s := range d.sessions {
		if s.ended || s.s.Harness != wire.HarnessCodex {
			continue
		}
		p, _ := d.sessionTranscript(wire.HarnessCodex, s.s.TranscriptPath)
		if p == "" && s.s.ConversationID != "" {
			p, _ = d.index.Find(wire.HarnessCodex, s.s.ConversationID)
		}
		if p != "" {
			ls = append(ls, live{id, p})
		}
	}
	d.mu.Unlock()
	seen := map[string]bool{}
	for _, l := range ls {
		seen[l.id] = true
		t := tails[l.id]
		if t == nil {
			t = &codexTail{}
			tails[l.id] = t
		}
		b, restarted := t.cur.grow(l.path, 0, codexReadMax)
		if restarted {
			t.read = limitstop.Codex{}
		}
		if len(b) == 0 {
			continue
		}
		stop, hit := t.read.Feed(b)
		if !hit {
			continue
		}
		d.mu.Lock()
		if s := d.sessions[l.id]; s != nil && !s.ended {
			d.limitStoppedLocked(s, wire.HarnessCodex, stop, d.opts.Now().UnixMilli())
		}
		d.mu.Unlock()
	}
	for id := range tails {
		if !seen[id] {
			delete(tails, id)
		}
	}
}
