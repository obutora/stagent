package daemon

import (
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/obutora/stagent/internal/harness"
	"github.com/obutora/stagent/internal/notify"
	"github.com/obutora/stagent/internal/task"
	"github.com/obutora/stagent/internal/wire"
)

// session is one registered PTY session.
type session struct {
	s      wire.Session
	track  stateTrack
	since  stateSince // Session.state_since
	holder *connState // current holder connection, nil while disconnected
	ended  bool

	gone   *time.Timer // holder connection lost, waiting for re-registration
	remove *time.Timer // ended, lingering in the list
	// pushedAt is when holderUpdate last broadcast this session; activity-only
	// changes are held back until activityPushInterval has passed.
	pushedAt int64

	// Debounced state_changed: logged is the state the last event recorded.
	logged       string
	debounce     *time.Timer
	debounceGen  int
	pendingSince time.Time

	lastTerminal time.Time // rate limit of holder.notify
	// lastFinished: rate limit of the notifications of programs that
	// finished (programFinishedLocked).
	lastFinished time.Time

	// base is the harness the session registered with. A session started
	// as another program (a shell) is promoted by hooks to the agent that
	// runs in it, and returns to base once that agent is gone (probe.go).
	base string
	// hookGen counts the hooks applied to the session; a probe result
	// taken before a newer hook is stale.
	hookGen int
	// hookAt is when the last hook of the session came (unix ms, by
	// Options.Now), but for idle_prompt notifications of a harness that
	// sends one with every reply; replyIdle is the timer of the latest of
	// those that may count, stopped by the next hook (replyIdleLocked).
	hookAt    int64
	replyIdle Timer
	// childWake waits for the agent's own turn after the last child its
	// turn waited on stopped; childScan is how far its Codex rollout was
	// read for its children (codex.go; its own lock, not Daemon.mu).
	childWake Timer
	childScan codexScan
	// agent is what is known of the permission of the agent the session
	// runs, and turnScan how far its Codex rollout was read for it
	// (permission.go; its own lock, not Daemon.mu).
	agent    agentPermission
	turnScan codexTurnScan
	// agentSeen: a probe found the promoted agent running; missed counts
	// the probes that did not since the promotion.
	agentSeen bool
	missed    int
	// pages holds whether each port the ports lookup lists for the
	// session serves a page, while it is listed (ports.go).
	pages map[wire.Port]pageVerdict

	// promptGen is the session holder's current prompt watch (0: none),
	// kept while a claude approval of the session holds its hook;
	// promptHarness is the harness whose menu it watches for.
	promptGen     int64
	promptHarness string
	// questionGen is the session holder's current question watch (0:
	// none), kept while a question of the session is in force (question.go).
	questionGen int64

	// checkTool and checkInput are the tool the latest permission check
	// of a harness that asks before its menu (daemonHarness.checkHook:
	// Copilot CLI, Grok Build, Antigravity CLI) named, for the approval its
	// menu brings, and checkFacts that approval's facts.
	checkTool  string
	checkInput json.RawMessage
	checkFacts *wire.ApprovalFacts
	// checkGen is the prompt watch that looks for the menu the latest
	// permission check may bring, of a harness whose menu comes with no
	// hook (daemonHarness.menuOnScreen; 0: none); its holder.prompt_shown
	// registers the approval (prompt.go).
	checkGen int64

	// Pushes (push.go). remoteControl: the session's latest hook ran
	// connected to Claude's Remote Control. graceTimers hold pushes back
	// (passthrough); pushGen voids them when the session settles. pushed:
	// a push of the session may be on the phone (cleared when it
	// settles); pushFromHook: its latest push came from a hook-derived
	// state.
	remoteControl bool
	graceTimers   []*time.Timer
	pushGen       int
	pushed        bool
	pushFromHook  bool
	// named: the session's nickname is settled (nicknames.go): a prompt
	// gave one, or the user set or removed one.
	named bool
	// toolRead is the size of the transcript when lasttool.go last read
	// it for Session.last_tool, and toolPath the transcript read.
	toolRead int64
	toolPath string

	// Tasks (tasks.go): taskWant is the task_id the holder was started
	// with, cwd the session's cwd made canonical (task.CanonicalPath).
	taskWant string
	cwd      string

	// endSignal is the signal session.end gave the session's program
	// (sessionend.go): a hangup there is a hangup when the holder reports
	// the exit it caused.
	endSignal string
	// endTimer ends the session at Session.EndsAt (endlater.go).
	endTimer *time.Timer

	// promptAt is when the session's agent last had a prompt submitted
	// (its prompt hook; unix ms by Options.Now): the send gate's newer
	// prompt (sendgate.go).
	promptAt int64
	// idlePromptAt is the time of the hook-derived waiting_input that
	// claude's idle_prompt set (0: another hook set the last one): the
	// agent rests at its prompt, no question or dialog (restsAtPrompt).
	idlePromptAt int64

	// turns: the turns of the session's agent and the restores done
	// (turns.go); recording closes once the state before the latest turn
	// is recorded (nil: no turn yet).
	turns     turnsFile
	recording chan struct{}
}

func (s *session) stopTimers() {
	for _, t := range append([]*time.Timer{s.gone, s.remove, s.debounce}, s.graceTimers...) {
		if t != nil {
			t.Stop()
		}
	}
	s.gone, s.remove, s.debounce, s.graceTimers = nil, nil, nil, nil
	s.stopReplyIdle()
	s.stopEndLater()
	if s.childWake != nil {
		s.childWake.Stop()
		s.childWake = nil
	}
}

// stopReplyIdle stops the timer of the session's idle_prompt, if any
// (replyIdleLocked).
func (s *session) stopReplyIdle() {
	if s.replyIdle != nil {
		s.replyIdle.Stop()
		s.replyIdle = nil
	}
}

func nowMs() int64 { return time.Now().UnixMilli() }

// holderRegister adds a session, or re-attaches a holder that reconnected
// (to this daemon or after a daemon restart).
func (d *Daemon) holderRegister(cs *connState, ws wire.Session) (wire.HolderRegisterResult, error) {
	if ws.ID == "" {
		return wire.HolderRegisterResult{}, wire.Errorf(wire.ErrBadRequest, "session id required")
	}
	// The daemon judges the command itself: an older holder sends no
	// command_harness.
	ws.CommandHarness = harness.Command(ws.Command)
	if ws.Harness == "" {
		ws.Harness = ws.CommandHarness
	}
	if ws.Mode == "" {
		ws.Mode = wire.ModePassthrough
	}
	cwd := ""
	if ws.Cwd != "" {
		cwd = task.CanonicalPath(ws.Cwd)
	}
	now := nowMs()
	d.mu.Lock()
	defer d.mu.Unlock()
	if cs.holderID != "" && cs.holderID != ws.ID {
		return wire.HolderRegisterResult{}, wire.Errorf(wire.ErrBadRequest, "connection already registered %s", cs.holderID)
	}
	cs.holderID = ws.ID
	res := wire.HolderRegisterResult{IdleAfterMs: d.eff.IdleAfterMs}

	if s := d.sessions[ws.ID]; s != nil && !s.ended {
		s.base = ws.Harness
		if s.gone != nil {
			s.gone.Stop()
			s.gone = nil
		}
		s.holder = cs
		// Hook-derived facts survive a holder reconnect.
		if ws.ConversationID == "" {
			ws.ConversationID = s.s.ConversationID
		}
		if ws.TranscriptPath == "" {
			ws.TranscriptPath = s.s.TranscriptPath
		}
		if ws.LastMessage == "" {
			ws.LastMessage = s.s.LastMessage
		}
		if ws.Harness == wire.HarnessOther {
			ws.Harness = s.s.Harness
		}
		// The nickname is the daemon's; the holder only mirrors it.
		held := ws.Nickname
		ws.Nickname, ws.NicknameAuto, ws.Muted = s.s.Nickname, s.s.NicknameAuto, s.s.Muted
		ws.Groups = s.s.Groups
		ws.LastTool = s.s.LastTool
		ws.LimitStop, ws.Resume, ws.EndsAt = s.s.LimitStop, s.s.Resume, s.s.EndsAt
		// The ports are the daemon's too (ports.go).
		ws.Ports = s.s.Ports
		state, source := s.s.State, s.s.StateSource
		s.s = ws
		s.s.State, s.s.StateSource, s.s.StateSince = state, source, s.since.At
		s.permissionLocked()
		s.taskWant, s.cwd = ws.TaskID, cwd
		s.s.TaskID = d.taskOfLocked(s)
		s.s.DelegatedBy = d.delegatedByLocked(ws.ID)
		s.track = s.track.holderInput(ws.LastInputAt).holderReport(ws.State, ws.StateSource, now)
		d.recomputeLocked(s, true)
		d.sessionChangedLocked(s)
		if held != s.s.Nickname {
			d.sendNicknameLocked(s)
		}
		// A holder that reconnected while an approval was pending
		// watches for its prompt again, and for the question in force.
		if s.promptGen != 0 {
			d.sendPromptWatchLocked(s, true)
		}
		if s.questionGen != 0 {
			d.sendQuestionWatchLocked(s, true)
		}
		return res, nil
	}
	// A session that was taken for lost and registers again is the same
	// session: it keeps its nickname, whether that is settled, its muting
	// and its groups.
	held, nick := ws.Nickname, d.nicknames[ws.ID]
	auto := nick != "" && d.autoNamed[ws.ID]
	settled, muted := d.settled[ws.ID], d.muted[ws.ID]
	groups := d.keptGroupsLocked(ws.ID)
	if old := d.sessions[ws.ID]; old != nil {
		old.stopTimers()
		if nick == "" {
			nick, auto = old.s.Nickname, old.s.NicknameAuto
		}
		settled, muted = settled || old.named, muted || old.s.Muted
		if groups == nil && old.s.Groups != nil {
			groups = old.s.Groups
			d.groups[ws.ID] = *groups
			d.saveNicknamesLocked()
		}
	}
	s := &session{s: ws, holder: cs, base: ws.Harness, taskWant: ws.TaskID, cwd: cwd}
	s.s.TaskID = d.taskOfLocked(s)
	s.s.DelegatedBy = d.delegatedByLocked(ws.ID)
	s.s.Nickname, s.s.NicknameAuto, s.named = nick, auto, settled || nick != ""
	s.s.Muted, s.s.Groups, s.s.LastTool = muted, groups, ""
	d.storeNicknameLocked(ws.ID, nick, auto)
	d.storeSettledLocked(ws.ID, s.named)
	d.storeMutedLocked(ws.ID, muted)
	s.s.LimitStop, s.s.Resume = d.resumeFieldsLocked(ws.ID)
	// Its chat message from before a daemon restart is on the phone:
	// resolved when the session settles.
	if d.chatSent[ws.ID] {
		delete(d.chatSent, ws.ID)
		s.pushed = true
	}
	s.track = stateTrack{}.holderInput(ws.LastInputAt).holderReport(ws.State, ws.StateSource, now)
	s.s.State, s.s.StateSource = s.track.merged()
	s.since = stateSince{At: d.opts.Now().UnixMilli()}
	s.s.StateSince = s.since.At
	s.logged = s.s.State
	s.s.Ports = nil // the daemon's (ports.go), whatever the holder sent
	s.agent = startedAgent(ws.CommandHarness, 0, wire.AgentArgv(ws.Command))
	d.sessions[ws.ID] = s
	d.startPortsLocked()
	d.startToolsLocked()
	d.adoptAgentLocked(s)
	s.permissionLocked()
	d.restoreTurnsLocked(s)
	d.followTurnLocked(s)
	if held != s.s.Nickname {
		d.sendNicknameLocked(s)
	}
	// A holder re-registering with a restarted daemon already has its
	// session_started in the log.
	known := d.log.Any(func(e *wire.Event) bool {
		return e.SessionID == ws.ID && e.Kind == wire.EventSessionStarted
	})
	if !known {
		d.emitLocked(ws.ID, wire.EventSessionStarted, wire.SessionStartedData{
			Harness: ws.Harness, Command: ws.Command, Cwd: ws.Cwd, Mode: ws.Mode,
		})
	}
	d.sessionChangedLocked(s)
	return res, nil
}

// liveSessionLocked returns the registered, not ended session id (or the
// connection's own session when id is empty).
func (d *Daemon) liveSessionLocked(cs *connState, id string) *session {
	if id == "" {
		id = cs.holderID
	}
	s := d.sessions[id]
	if s == nil || s.ended {
		return nil
	}
	return s
}

func (d *Daemon) holderUpdate(cs *connState, p wire.SessionPatch) {
	now := nowMs()
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.liveSessionLocked(cs, p.ID)
	if s == nil {
		return
	}
	changed, activity := false, false
	if p.Title != nil && *p.Title != s.s.Title {
		s.s.Title, changed = *p.Title, true
	}
	if p.LastActivityAt != nil && *p.LastActivityAt != s.s.LastActivityAt {
		s.s.LastActivityAt, activity = *p.LastActivityAt, true
	}
	// Keystrokes at the session's own terminal are what the app checks
	// before typing into the agent, so they go out at once; the holder
	// already sends them at most once per second.
	if p.LastLocalInputAt != nil && *p.LastLocalInputAt != s.s.LastLocalInputAt {
		s.s.LastLocalInputAt, changed = *p.LastLocalInputAt, true
	}
	// Input rides along with the next change, before the state its output
	// brings: it lets that output end a hook state waiting for the user.
	if p.LastInputAt != nil {
		s.s.LastInputAt = *p.LastInputAt
		s.track = s.track.holderInput(*p.LastInputAt)
	}
	if p.Cols != nil && *p.Cols != s.s.Cols {
		s.s.Cols, changed = *p.Cols, true
	}
	if p.Rows != nil && *p.Rows != s.s.Rows {
		s.s.Rows, changed = *p.Rows, true
	}
	if p.Mode != nil && *p.Mode != s.s.Mode {
		s.s.Mode, changed = *p.Mode, true
	}
	if p.Attached != nil && *p.Attached != s.s.Attached {
		s.s.Attached, changed = *p.Attached, true
	}
	if p.Focused != nil && *p.Focused != s.s.Focused {
		s.s.Focused, changed = *p.Focused, true
	}
	if p.Foreground != nil && *p.Foreground != s.s.Foreground {
		s.s.Foreground, changed = *p.Foreground, true
	}
	if p.ForegroundCwd != nil && *p.ForegroundCwd != s.s.ForegroundCwd {
		s.s.ForegroundCwd, changed = *p.ForegroundCwd, true
	}
	if p.Program != nil {
		d.programStatusLocked(s, p.Program)
		changed = true
	}
	if p.State != nil {
		source := ""
		if p.StateSource != nil {
			source = *p.StateSource
		}
		s.track = s.track.holderReport(*p.State, source, now)
		if daemonHarnesses[s.s.Harness].turnEndsUnheard && *p.State == wire.StateIdle {
			if t := s.track.quietEnded(); t.Hook != s.track.Hook {
				// The turn ended with no hook: so did its last check.
				s.track = t
				d.endCheckWatchLocked(s)
			}
		}
		if d.recomputeLocked(s, true) {
			changed = true
		}
	}
	// Busy agents report activity every second. Pushing each one to every
	// watcher would make the app's list traffic grow with the number of
	// sessions even when nothing is attached, so a bare timestamp change
	// rides along with the next real change or goes out after the interval.
	if changed || (activity && now-s.pushedAt >= activityPushInterval.Milliseconds()) {
		s.pushedAt = now
		d.sessionChangedLocked(s)
	}
}

// activityPushInterval bounds how often a session whose only change is
// last_activity_at is pushed to watchers.
const activityPushInterval = 15 * time.Second

// holderNotify turns a notification the program emitted (OSC 9/99/777,
// BEL) into a notification event, at most one per debounce interval.
func (d *Daemon) holderNotify(cs *connState, p wire.HolderNotifyParams) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.liveSessionLocked(cs, p.ID)
	if s == nil {
		return
	}
	now := time.Now()
	if now.Sub(s.lastTerminal) < time.Duration(d.eff.Notify.DebounceMs)*time.Millisecond {
		return
	}
	s.lastTerminal = now
	lang := d.eff.Notify.Lang
	body := strings.TrimSpace(p.Body)
	if t := strings.TrimSpace(p.Title); t != "" {
		if body != "" {
			body = t + ": " + body
		} else {
			body = t
		}
	}
	if body == "" {
		body = notify.Text(lang, notify.PhraseBell)
	}
	n := wire.NotificationData{Title: s.label(), Body: clipLine(body, 200), Level: wire.LevelInfo, Reason: reasonTerminal}
	// The program's text stays in the app; pushes carry a fixed phrase.
	push := n
	push.Body = notify.Text(lang, notify.PhraseTerminal)
	d.notifyLocked(s, n, &push)
}

func (d *Daemon) holderEnded(cs *connState, p wire.ClosedParams) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if s := d.liveSessionLocked(cs, p.ID); s != nil {
		d.endLocked(s, p.ExitCode, false, p.HungUp || s.endSignal == wire.SignalHangup)
	}
}

// holderGoneLocked handles a holder connection that closed. Without a
// holder.ended first, the session is declared lost after GoneGrace unless
// the holder re-registers (it reconnects on its own after transient drops).
func (d *Daemon) holderGoneLocked(cs *connState) {
	s := d.sessions[cs.holderID]
	if s == nil || s.holder != cs {
		return
	}
	s.holder = nil
	if s.ended || d.closed {
		return
	}
	s.gone = time.AfterFunc(d.opts.GoneGrace, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.closed || d.sessions[s.s.ID] != s || s.holder != nil || s.ended {
			return
		}
		s.gone = nil
		d.endLocked(s, -1, true, false)
	})
}

// endLocked records the end of a session: final state, session_ended, an
// exited notification, and removal from the list after EndedLinger. An
// exit is abnormal when the session was lost or its code is not 0, unless
// it was hung up (hungUp: the app ending a kept shell, or on Windows the
// user closing a passthrough session's console).
func (d *Daemon) endLocked(s *session, exitCode int, lost, hungUp bool) {
	s.ended = true
	s.stopEndLater()
	s.s.EndsAt = 0
	// Its nickname, muting and groups stay while it is listed, but not past
	// a restart.
	d.storeNicknameLocked(s.s.ID, "", false)
	d.storeSettledLocked(s.s.ID, false)
	d.storeMutedLocked(s.s.ID, false)
	d.dropGroupsLocked(s.s.ID)
	d.resumeSessionEndedLocked(s)
	code := exitCode
	s.s.ExitCode = &code
	s.s.Attached = false // its holder and clients are gone
	s.s.Focused = false
	s.s.Ports = nil // its program is gone
	s.track = s.track.exited()
	d.recomputeLocked(s, true)
	d.settleLocked(s) // the final transition is recorded right away
	d.settlePushLocked(s)
	d.emitLocked(s.s.ID, wire.EventSessionEnded, wire.SessionEndedData{ExitCode: exitCode, HungUp: hungUp})
	lang := d.eff.Notify.Lang
	n := wire.NotificationData{Title: s.label(), Level: wire.LevelInfo, Reason: reasonExited, Body: notify.Text(lang, notify.PhraseExited)}
	switch {
	case lost:
		n.Level, n.Body = wire.LevelWarn, notify.Text(lang, notify.PhraseSessionLost)
	case exitCode != 0 && !hungUp:
		n.Level, n.Body = wire.LevelWarn, notify.Text(lang, notify.PhraseExitedCode, exitCode)
	}
	d.notifyLocked(s, n, nil)
	if lost {
		d.agentLostLocked(s) // before its record would be marked ended
	}
	d.shellEndedLocked(s, lost, hungUp)
	d.delegationChildEndedLocked(s, exitCode, lost, hungUp)
	d.sessionChangedLocked(s)
	// A task this session prepared is interrupted.
	d.reviewTasksLocked(time.Now())
	if s.s.RunID != "" {
		d.scheduleRunEndedLocked(s, exitCode, lost)
	}
	s.remove = time.AfterFunc(d.opts.EndedLinger, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.closed || d.sessions[s.s.ID] != s {
			return
		}
		delete(d.sessions, s.s.ID)
		d.broadcastLocked(wire.NotifySessionRemoved, wire.SessionRef{ID: s.s.ID})
		d.scheduleSweepLocked(sweepAfterRemoval)
	})
}

// recomputeLocked derives the session state, the question it waits on and
// the children it works for from its track. On a change it updates the
// session, cancels approvals the terminal already answered (when
// cancelApprovals) and (re)starts the debounce of state_changed; a hook
// saying the agent works again (a prompt was submitted, a question
// answered) settles the session's pushes. It reports whether the session
// changed; the caller broadcasts.
func (d *Daemon) recomputeLocked(s *session, cancelApprovals bool) bool {
	state, source := s.track.merged()
	q := s.track.question()
	d.followQuestionLocked(s, q)
	shown := false
	if q != s.s.Question {
		s.s.Question, shown = q, true
	}
	n := s.track.childrenWorking()
	if state == wire.StateWorking && source == wire.SourceProgram {
		n = programChildrenWorking(s.s.Program)
	}
	if n != s.s.ChildrenWorking {
		s.s.ChildrenWorking, shown = n, true
	}
	if state == s.s.State && source == s.s.StateSource {
		return shown
	}
	s.since = s.since.change(s.s.State, state, source, s.s.LastInputAt, d.opts.Now().UnixMilli(),
		int64(d.eff.IdleAfterMs)+redrawGraceMs)
	s.s.State, s.s.StateSource, s.s.StateSince = state, source, s.since.At
	d.followTurnLocked(s)
	if cancelApprovals && (state == wire.StateWorking || state == wire.StateExited) {
		d.cancelApprovalsLocked(s.s.ID)
	}
	if state == wire.StateWorking && source == wire.SourceHook {
		d.settlePushLocked(s)
		d.suggestionTakenUpLocked(s)
	}
	d.debounceLocked(s)
	return true
}

// debounceLocked schedules recording the current state once it has been
// stable for DebounceMs. Continuous flapping is still recorded after
// 4×DebounceMs.
func (d *Daemon) debounceLocked(s *session) {
	delay := time.Duration(d.eff.Notify.DebounceMs) * time.Millisecond
	now := time.Now()
	if s.debounce != nil {
		if now.Sub(s.pendingSince) >= 4*delay {
			return // let the pending timer fire
		}
		s.debounce.Stop()
	} else {
		s.pendingSince = now
	}
	s.debounceGen++
	gen := s.debounceGen
	s.debounce = time.AfterFunc(delay, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.closed || s.debounceGen != gen {
			return
		}
		d.settleLocked(s)
	})
}

// settleLocked records a state_changed event (and the notification the
// transition raises) if the state differs from the last recorded one.
func (d *Daemon) settleLocked(s *session) {
	if s.debounce != nil {
		s.debounce.Stop()
		s.debounce = nil
		s.debounceGen++
	}
	from, to := s.logged, s.s.State
	if from == to {
		return
	}
	s.logged = to
	d.emitLocked(s.s.ID, wire.EventStateChanged, wire.StateChangedData{From: from, To: to, Source: s.s.StateSource})
	// Back to working on the terminal's word settles what the session's
	// terminal-derived notifications were about; hook-derived ones wait
	// for the hooks (recomputeLocked, approvals), as a redraw is output too.
	if to == wire.StateWorking && s.s.StateSource != wire.SourceHook && !s.pushFromHook {
		d.settlePushLocked(s)
	}
	lang := d.eff.Notify.Lang
	fromProgram := s.s.StateSource == wire.SourceProgram
	var n wire.NotificationData
	switch notifyReasonForTransition(from, to, s.s.Question != nil || fromProgram) {
	case reasonWaitingInput:
		n = waitingInputNotice(lang, s.label(), s.s.Question)
	case reasonNeedsApproval:
		n = wire.NotificationData{
			Title: s.label(), Body: notify.Text(lang, notify.PhraseNeedsApproval),
			Level: wire.LevelInfo, Reason: reasonNeedsApproval,
		}
		if ap := d.firstApprovalLocked(s.s.ID); !fromProgram && ap != nil && ap.a.ToolName != "" {
			n.Body += ": " + ap.a.ToolName
		}
	default:
		return
	}
	var push *wire.NotificationData
	if fromProgram {
		n, push = programNotice(n, programBlocked(s.s.Program))
	}
	d.notifyLocked(s, n, push)
}

func (d *Daemon) sessionList() []wire.Session {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sessionListLocked()
}

// sessionListLocked lists sessions, newest first.
func (d *Daemon) sessionListLocked() []wire.Session {
	out := make([]wire.Session, 0, len(d.sessions))
	for _, s := range d.sessions {
		d.fillRelaysLocked(s)
	}
	for _, s := range d.sessions {
		d.relayOfSessionLocked(s)
		out = append(out, s.s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StartedAt != out[j].StartedAt {
			return out[i].StartedAt > out[j].StartedAt
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// sessionLabel names a session in notifications: "<harness> · <cwd base>".
func sessionLabel(harness, cwd string) string {
	if harness == "" {
		harness = wire.HarnessOther
	}
	base := folderName(cwd)
	if base == "" {
		return harness
	}
	return harness + " · " + base
}

// clipLine collapses whitespace and clips to max bytes on a rune boundary.
func clipLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= max {
		return s
	}
	cut := max - len("…")
	for cut > 0 && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return s[:cut] + "…"
}
