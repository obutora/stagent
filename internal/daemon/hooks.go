package daemon

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/obutora/stagent/internal/harness"
	"github.com/obutora/stagent/internal/limitstop"
	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/transcript"
	"github.com/obutora/stagent/internal/wire"
)

// approval is a pending permission request of a stagent session. Nothing
// in stagent answers it: the program's own screen does (the PC, Claude's
// Remote Control, or SSH Term typing the option's key into that screen).
type approval struct {
	a wire.Approval
	// hold is non-nil while a claude hook waits on the approval, and is
	// closed when the approval closes so the hook returns (no decision).
	hold chan struct{}
	// gen is the prompt watch started with a claude or Codex approval (0:
	// none): a holder.prompt_gone of this watch or a later one closes it.
	gen  int64
	done bool
}

// hookEvent applies one harness hook event. A PermissionRequest of a claude
// running in a stagent session keeps its hook open, with no time limit,
// until the approval closes: the session's holder saw claude's permission
// menu leave the screen (it was answered somewhere), claude stopped the
// hook (the approved tool finished, or claude was interrupted) or the turn
// moved on. claude shows the same prompt on its screen meanwhile, so nobody
// waits on the hook. A PermissionRequest naming claude's question tool
// (AskUserQuestion runs through claude's permission flow) is a question,
// not an approval, and returns at once like every other event (ADR 0002,
// addendum of 2026-11-14).
func (d *Daemon) hookEvent(cs *connState, id *int64, p wire.HookEventParams) (any, error) {
	pl := parseHookPayload(p.Payload)
	eff := classifyHook(p.Harness, p.Event, pl)
	now := d.opts.Now().UnixMilli()
	// A turn that may have ended on a limit window: its record tells
	// (resume.go), read before the lock; so does a Codex agent's rollout
	// of the children its turn ends with (codex.go).
	var stop limitstop.Stop
	stopped := false
	if hookLimitStop(p.Harness, eff.event, pl) {
		stop, stopped = d.readLimitStop(p.Harness, pl.TranscriptPath)
	}
	var cx codexChildren
	if eff.turnComplete && daemonHarnesses[p.Harness].children == childrenTracked {
		cx = d.readCodexChildren(p, pl)
	}

	turn := d.readCodexTurn(p, pl)
	var facts *wire.ApprovalFacts
	if eff.approval || eff.permissionCheck {
		facts = d.approvalFacts(p, pl)
	}
	d.mu.Lock()
	s := d.hookSessionLocked(p, pl)
	changed := false
	var turnBefore chan struct{}
	if s != nil {
		turnBefore = s.recording
		s.hookGen++
		s.stopReplyIdle() // any hook of the session voids its idle_prompt
		s.remoteControl = p.RemoteControl
		// A child's hook tells nothing of the agent's conversation.
		if !isChildHook(eff.event) {
			changed = d.hookMetaLocked(s, p.Harness, pl)
			changed = d.hookPermissionLocked(cs, s, p.Harness, eff.event, pl, turn) || changed
		}
		// Any other hook tells that the latest check went by without
		// its menu (the call ran, the turn moved on).
		if !eff.permissionCheck {
			d.endCheckWatchLocked(s)
		}
	}
	d.noteUnwrappedLocked(p, pl, eff, s != nil, now)
	// An idle_prompt of a harness that sends one with every reply (Qwen
	// Code) is told apart from the others by the hooks around it.
	if eff.event == hookNotification && pl.NotificationType == "idle_prompt" && daemonHarnesses[p.Harness].idleEveryReply {
		if s == nil || s.track.question() == nil {
			d.replyIdleLocked(s, now)
		}
		eff = hookEffect{event: eff.event}
	} else if s != nil {
		s.hookAt = now
	}
	// While the session waits on a question, a notification is about that
	// question (claude sends a permission_prompt for AskUserQuestion), not
	// an approval.
	if s != nil && eff.event == hookNotification && s.track.question() != nil {
		eff = hookEffect{event: eff.event}
	}
	label := sessionLabel(p.Harness, pl.Cwd)
	if s != nil {
		label = s.label()
	}
	lang := d.eff.Notify.Lang

	// A turn that ends with children at work waits on them (children.go).
	waits := false
	if s != nil {
		switch {
		case isChildHook(eff.event):
			changed = d.childHookLocked(s, p.Harness, eff.event, pl) || changed
		case eff.event == hookUserPromptSubmit:
			s.track = s.track.turnStarted()
		case eff.turnComplete:
			if waits = s.turnEnd(p.Harness, pl, cx, now); waits {
				eff.state = ""
				changed = d.recomputeLocked(s, false) || changed
			}
		}
	}

	var ap *approval
	switch {
	case eff.permissionCheck:
		// Its menu, if it comes, is told by the harness's notification,
		// or by the screen for a harness that sends none (menuOnScreen).
		if s != nil {
			s.checkTool, s.checkInput, s.checkFacts = pl.ToolName, pl.ToolInput, facts
			if daemonHarnesses[p.Harness].menuOnScreen && s.s.ScheduleID == "" {
				d.startCheckWatchLocked(s, p.Harness)
			}
		}
	case eff.approval:
		// A request outside stagent sessions (an IDE, `claude -p`, the SDK)
		// is neither registered nor pushed: nothing here can answer it. Nor
		// is one of a schedule run's session: nobody watches it, and claude
		// -p refuses the tool once the hook returns.
		if s != nil && s.s.ScheduleID == "" {
			ap = d.newApprovalLocked(s, p.Harness, pl, facts, now, 0)
			s.track = s.track.hookState(wire.StateNeedsApproval, now)
			changed = d.recomputeLocked(s, false) || changed
		}
	case eff.ask:
		q := questionOf(pl.ToolName, pl.ToolInput)
		if s != nil {
			s.track = s.track.hookQuestion(q, now)
			changed = d.recomputeLocked(s, false) || changed
		} else if eff.event == questionShownHook(p.Harness, pl.ToolName) {
			// Outside stagent sessions: in-app only, once per question,
			// by the hook that comes when it shows (claude's
			// PermissionRequest follows its PreToolUse).
			d.notifyLocked(nil, waitingInputNotice(lang, label, q), nil)
		}
	case eff.state != "":
		if s != nil {
			// omp's extension sends the prompt as message.
			if prompt := firstNonBlank(pl.Prompt, pl.Message); eff.state == wire.StateWorking && prompt != "" {
				s.s.LastMessage = clipLine(prompt, 120)
				changed = true
			}
			s.track = s.track.hookState(eff.state, now)
			s.idlePromptAt = 0
			if eff.event == hookNotification && pl.NotificationType == "idle_prompt" {
				s.idlePromptAt = now // it rests at its prompt (sendgate.go)
			}
			changed = d.recomputeLocked(s, eff.state == wire.StateWorking) || changed
		} else if eff.state == wire.StateWaitingInput {
			// Outside stagent sessions: in-app only (notifyLocked).
			d.notifyLocked(nil, waitingInputNotice(lang, label, nil), nil)
		}
	case eff.clear:
		if s != nil {
			s.track = s.track.harnessLeft()
			changed = d.recomputeLocked(s, false) || changed
		}
	}
	if eff.answered && s != nil {
		// After its state: the session works on, not idle in between.
		d.cancelApprovalsLocked(s.s.ID)
	}
	if eff.turnComplete {
		if s != nil {
			d.cancelApprovalsLocked(s.s.ID) // the turn ended without them
			s.checkTool, s.checkInput, s.checkFacts = "", nil, nil
			if m := firstNonBlank(pl.LastAssistantMessage, pl.Message); m != "" {
				s.s.LastMessage = clipLine(m, 120)
				changed = true
				d.delegationReplyLocked(s, m)
			}
		}
		if !waits {
			d.notifyLocked(s, turnCompleteNotice(lang, label), nil)
		}
	}
	if s != nil && eff.event == hookUserPromptSubmit {
		d.limitPromptLocked(s, now)
		// omp's extension sends the prompt as message.
		changed = d.nameFromPromptLocked(s, firstNonBlank(pl.Prompt, pl.Message)) || changed
		if s.s.LastTool != "" {
			s.s.LastTool, changed = "", true // the last turn's
		}
	}
	if stopped && s != nil {
		d.limitStoppedLocked(s, p.Harness, stop, now)
	}
	if changed && s != nil {
		d.sessionChangedLocked(s)
	}
	// The hook started a turn, or tells of the prompt of one that its typing
	// started: the agent goes on once the state before it is recorded
	// (turns.go).
	var recording chan struct{}
	if s != nil && (s.recording != turnBefore || eff.event == hookUserPromptSubmit) {
		recording = s.recording
	}
	d.mu.Unlock()
	if recording != nil {
		<-recording
	}

	if ap == nil || ap.hold == nil {
		return struct{}{}, nil
	}
	go func() {
		select {
		case <-ap.hold:
			cs.c.ReplyResult(id, struct{}{}, nil)
		case <-cs.c.Context().Done():
			// claude stopped the hook: the approved tool finished, or
			// claude was interrupted. (Answering the prompt does not stop
			// it; the holder's prompt watch reports that.)
			d.mu.Lock()
			d.resolveLocked(ap)
			d.mu.Unlock()
		}
	}()
	return rpc.Async, nil
}

func firstNonBlank(ss ...string) string {
	for _, s := range ss {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
	}
	return ""
}

// hookSessionLocked finds the PTY session a hook belongs to: by
// $STAGENT_SESSION_ID, else by the harness conversation id.
func (d *Daemon) hookSessionLocked(p wire.HookEventParams, pl hookPayload) *session {
	if p.SessionID != "" {
		if s := d.sessions[p.SessionID]; s != nil && !s.ended {
			return s
		}
	}
	if pl.SessionID == "" {
		return nil
	}
	for _, s := range d.sessions {
		if !s.ended && s.s.ConversationID == pl.SessionID && (p.Harness == "" || s.s.Harness == p.Harness) {
			return s
		}
	}
	return nil
}

// daemonHarness is what the daemon does its own way for one harness's hooks
// (claude.go, codex.go, omp.go, pi.go, copilot.go, qwen.go, opencode.go,
// grok.go, antigravity.go).
type daemonHarness struct {
	// watchPrompt: while an approval of the harness is pending, the
	// session's holder watches the screen for its permission menu
	// (prompt.go).
	watchPrompt bool
	// checkHook is the hook that names the tool a harness checks the
	// permission of next, for a harness whose checks come before its menu
	// and may allow the tool without one ("": none, its PermissionRequest
	// is its menu): Copilot CLI's PermissionRequest, Grok Build's
	// PreToolUse (it has no PermissionRequest). Its menu then comes with
	// a permission_prompt Notification, which registers the approval
	// (named by the tool the latest check named), or on the screen alone
	// (menuOnScreen).
	checkHook string
	// menuOnScreen: the harness sends no hook when its permission menu
	// shows (Antigravity CLI): after each check (checkHook) the session's
	// holder watches the screen for the menu, whose coming registers the
	// approval (prompt.go).
	menuOnScreen bool
	// turnEndsUnheard: a turn of the harness may end with no hook (an Esc
	// while its model works or at its menu ends the turn without Stop),
	// so a hook-derived working ends once its output went quiet: the
	// holder reports idle (stateTrack.quietEnded).
	turnEndsUnheard bool
	// launch tells how the agent of a sessionless hook was started, from
	// what the harness reports about itself (unwrapped.go); nil when it
	// reports nothing.
	launch func(p wire.HookEventParams) launchKind
	// questionShown is the hook that comes when the question of its
	// question tool (harness.Harness.QuestionTool) shows; "" is its
	// PreToolUse.
	questionShown string
	// idleEveryReply: the harness sends the idle_prompt notification at
	// the end of every reply of its model, also amid a turn; only one that
	// comes alone counts (replyIdleLocked).
	idleEveryReply bool
	// modes are the modes the harness's hooks report as permission_mode,
	// with what the agent does without asking in each (permission.go). A
	// mode that is not here is one whose scope cannot be told; nil: the
	// hooks report none, or one that does not tell (Codex).
	modes map[string]string
	// children: how the agent's children (background subagents) are
	// known (children.go); wakesForChildren: the agent takes a turn of
	// its own when they are done.
	children         childKind
	wakesForChildren bool
	// limitStop reads the turns its hooks end that stopped on a limit
	// window (resume.go); nil: none are read from its hooks (Codex's
	// rollouts are polled).
	limitStop *limitStopReader
}

// daemonHarnesses has an entry for every harness of the registry.
var daemonHarnesses = map[string]daemonHarness{
	wire.HarnessClaude:      claudeDaemon,
	wire.HarnessCodex:       codexDaemon,
	wire.HarnessOmp:         ompDaemon,
	wire.HarnessPi:          piDaemon,
	wire.HarnessCopilot:     copilotDaemon,
	wire.HarnessQwen:        qwenDaemon,
	wire.HarnessOpenCode:    openCodeDaemon,
	wire.HarnessGrok:        grokDaemon,
	wire.HarnessAntigravity: antigravityDaemon,
}

// hookMetaLocked records what a hook tells about the session: harness,
// conversation id and transcript path. It reports a change. A session that
// registered as another program (a shell) is promoted to the hook's agent;
// the probe returns it to its base harness once that agent is gone.
func (d *Daemon) hookMetaLocked(s *session, harnessID string, pl hookPayload) bool {
	changed := false
	if harness.Known(harnessID) && s.s.Harness != harnessID {
		s.s.Harness, changed = harnessID, true
		if s.base == wire.HarnessOther {
			s.agentSeen, s.missed = false, 0
			d.startProbeLocked()
		}
	}
	if pl.SessionID != "" && pl.SessionID != s.s.ConversationID {
		s.s.ConversationID, changed = pl.SessionID, true
	}
	if pl.TranscriptPath != "" && pl.TranscriptPath != s.s.TranscriptPath {
		s.s.TranscriptPath, changed = pl.TranscriptPath, true
	}
	return changed
}

// newApprovalLocked registers a pending approval of s. A harness that shows
// its prompt while its hook runs (claude) has the hook wait on it; Codex
// shows its prompt only once the hook returned, so its hook is answered at
// once. Copilot CLI's approval comes with its notification, which names no
// tool: the latest permission check's tool names it, else the
// notification's message. For the harnesses with watchPrompt, s's holder
// watches for the permission menu meanwhile (prompt.go): watch gen, which
// saw the menu come already (holder.prompt_shown), or else a new one; a
// Codex or Copilot CLI approval also closes on output activity or Stop.
// facts are the hook's (approvalFacts), for an approval it names itself.
func (d *Daemon) newApprovalLocked(s *session, harnessID string, pl hookPayload, facts *wire.ApprovalFacts, now int64, gen int64) *approval {
	tool, input := pl.ToolName, pl.ToolInput
	if tool == "" && len(input) == 0 {
		tool, input = s.checkTool, s.checkInput
		if s.checkFacts != nil {
			facts = s.checkFacts
		}
	}
	s.checkTool, s.checkInput, s.checkFacts = "", nil, nil
	summary := approvalSummary(tool, input)
	if summary == "" {
		summary = clipLine(strings.TrimSpace(pl.Message), 120)
	}
	ap := &approval{
		a: wire.Approval{
			RequestID: wire.NewSessionID(),
			SessionID: s.s.ID,
			Harness:   harnessID,
			ToolName:  tool,
			Summary:   summary,
			CreatedAt: now,
			Facts:     facts,
		},
	}
	d.approvals[ap.a.RequestID] = ap
	logged := ap.a
	logged.Facts = nil
	d.emitAsLocked(s.s.ID, wire.EventApprovalRequested, logged, ap.a)
	if h, _ := harness.Lookup(harnessID); h.HookHeldForPrompt {
		ap.hold = make(chan struct{})
	}
	switch {
	case gen > 0:
		ap.gen = gen
	case daemonHarnesses[harnessID].watchPrompt:
		d.startPromptWatchLocked(s, ap)
	}
	return ap
}

// approvalSummary describes a permission request in one line, e.g.
// "Bash: rm -rf build".
func approvalSummary(tool string, input json.RawMessage) string {
	s := transcript.Summarize(input)
	switch {
	case tool == "":
		return s
	case s == "":
		return tool
	}
	return tool + ": " + s
}

// resolveLocked closes an approval once: it releases a waiting hook and
// records the outcome. When no other approval of the session is pending,
// the session's pushes settle (the request was answered or the turn moved
// on) and the hook-derived needs_approval goes too, so the session shows
// what its terminal shows again.
func (d *Daemon) resolveLocked(ap *approval) {
	if ap.done {
		return
	}
	ap.done = true
	delete(d.approvals, ap.a.RequestID)
	if ap.hold != nil {
		close(ap.hold)
	}
	d.emitLocked(ap.a.SessionID, wire.EventApprovalResolved, wire.ApprovalResolvedData{
		RequestID: ap.a.RequestID, By: "cancelled",
	})
	if d.closed {
		return
	}
	s := d.sessions[ap.a.SessionID]
	if s == nil || s.ended {
		return
	}
	if ap.gen > 0 {
		d.endPromptWatchLocked(s)
	}
	if d.firstApprovalLocked(s.s.ID) != nil {
		return
	}
	d.settlePushLocked(s)
	if s.track.Hook != wire.StateNeedsApproval {
		return
	}
	s.track = s.track.hookClear()
	if d.recomputeLocked(s, false) {
		d.sessionChangedLocked(s)
	}
}

// cancelApprovalsLocked closes a session's pending approvals: the terminal
// (or the end of the turn) already settled them.
func (d *Daemon) cancelApprovalsLocked(sessionID string) {
	for _, ap := range d.approvals {
		if ap.a.SessionID == sessionID && sessionID != "" {
			d.resolveLocked(ap)
		}
	}
}

func (d *Daemon) firstApprovalLocked(sessionID string) *approval {
	var first *approval
	for _, ap := range d.approvals {
		if ap.a.SessionID == sessionID && (first == nil || ap.a.CreatedAt < first.a.CreatedAt) {
			first = ap
		}
	}
	return first
}

func (d *Daemon) approvalList() []wire.Approval {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.approvalListLocked()
}

func (d *Daemon) approvalListLocked() []wire.Approval {
	out := make([]wire.Approval, 0, len(d.approvals))
	for _, ap := range d.approvals {
		out = append(out, ap.a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out
}
