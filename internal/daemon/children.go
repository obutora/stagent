package daemon

import (
	"slices"
	"time"

	"github.com/obutora/stagent/internal/notify"
	"github.com/obutora/stagent/internal/wire"
)

// Children (#2097): an agent may end its turn with children still at work
// (Claude Code's background subagents, Codex's subagents). Its turn is not
// over then: the session stays working (Session.children_working counts
// them) and no turn_complete is told until the last one is done. A child
// is known by the hooks (SubagentStart, SubagentStop) and by what the
// harness reports at Stop (daemonHarness.children); the count goes with
// the agent's process (stateTrack.exited, harnessLeft), never outliving
// it.

// childKind is how stagent learns the children of a harness's agent.
type childKind int

const (
	// childrenNone: not read (the harness's own extension waits for
	// them, as omp's, or it has none).
	childrenNone childKind = iota
	// childrenListed: its Stop lists the children alive then
	// (claudeChildren), which replace those known.
	childrenListed
	// childrenTracked: SubagentStart and SubagentStop tell them, and its
	// rollout at Stop (readCodexChildren).
	childrenTracked
)

// childWakeGrace: how long an agent that takes a turn of its own when its
// children are done (daemonHarness.wakesForChildren; Claude Code's comes
// with the last SubagentStop) has to start it before its turn counts as
// ended with that child.
const childWakeGrace = 3 * time.Second

// backgroundTask is an entry of Claude Code's Stop background_tasks.
type backgroundTask struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Status string `json:"status"`
}

// claudeChildren are the children Claude Code's Stop lists as running:
// its background agents of any type but shell and monitor. A shell may
// never end (a dev server, tail -f); Claude Code itself waits on its
// agents only.
func claudeChildren(tasks []backgroundTask) []string {
	var ids []string
	for _, bt := range tasks {
		if bt.ID != "" && bt.Status == "running" && bt.Type != "shell" && bt.Type != "monitor" {
			ids = append(ids, bt.ID)
		}
	}
	return ids
}

// childStarted adds a child that works.
func (t stateTrack) childStarted(id string) stateTrack {
	if !slices.Contains(t.Children, id) {
		t.Children = append(slices.Clone(t.Children), id)
	}
	return t
}

// childStopped drops a child that is done, reporting whether it was known.
func (t stateTrack) childStopped(id string) (stateTrack, bool) {
	i := slices.Index(t.Children, id)
	if i < 0 {
		return t, false
	}
	t.Children = slices.Delete(slices.Clone(t.Children), i, i+1)
	return t, true
}

// childrenAre replaces the children known by those listed.
func (t stateTrack) childrenAre(ids []string) stateTrack {
	t.Children = ids
	return t
}

// turnEnded applies the end of the agent's turn (Stop) at at: with
// children working, the turn waits on them (Awaiting; working, no hook
// state in force). It reports whether the turn waits; when it does not,
// the Stop's idle applies as for any agent.
func (t stateTrack) turnEnded(at int64) (stateTrack, bool) {
	t.Awaiting = len(t.Children) > 0
	if t.Awaiting {
		t.Hook, t.HookAt, t.Question = "", at, nil
	}
	return t, t.Awaiting
}

// turnStarted applies a turn of the agent's (UserPromptSubmit): its last
// turn waits no more; its children may still work.
func (t stateTrack) turnStarted() stateTrack {
	t.Awaiting = false
	return t
}

// childrenDone ends the turn that waited on children: the agent is idle.
func (t stateTrack) childrenDone(at int64) stateTrack {
	t.Awaiting = false
	return t.hookState(wire.StateIdle, at)
}

// harnessLeft applies the end of the agent's harness (SessionEnd, the
// agent of a shell session gone): its hook state and children go.
func (t stateTrack) harnessLeft() stateTrack {
	t.Children, t.Awaiting = nil, false
	return t.hookClear()
}

// childrenWorking is Session.children_working: the children a turn that
// ended waits on, while the session works for them.
func (t stateTrack) childrenWorking() int {
	if state, _ := t.merged(); !t.Awaiting || state != wire.StateWorking {
		return 0
	}
	return len(t.Children)
}

func isChildHook(event string) bool {
	return event == hookSubagentStart || event == hookSubagentStop
}

// childHookLocked applies a SubagentStart or SubagentStop of s's agent
// (harness harnessID). A stop of a child unknown (Claude Code's internal
// agents stop after each Stop, and never start) tells nothing. When the
// last child a turn waits on stops, the turn ends there, or, for an agent
// that takes a turn of its own for it, after childWakeGrace without one.
// It reports a change of s.
func (d *Daemon) childHookLocked(s *session, harnessID, event string, pl hookPayload) bool {
	dh := daemonHarnesses[harnessID]
	if dh.children == childrenNone || pl.AgentID == "" {
		return false
	}
	if event == hookSubagentStart {
		s.track = s.track.childStarted(pl.AgentID)
		return d.recomputeLocked(s, false)
	}
	var known bool
	s.track, known = s.track.childStopped(pl.AgentID)
	if !known || !s.track.Awaiting || len(s.track.Children) > 0 {
		return d.recomputeLocked(s, false)
	}
	if !dh.wakesForChildren {
		d.childrenDoneLocked(s)
		return true
	}
	if s.childWake != nil {
		s.childWake.Stop()
	}
	s.childWake = d.opts.AfterFunc(childWakeGrace, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.closed || s.ended || !s.track.Awaiting || len(s.track.Children) > 0 {
			return
		}
		s.childWake = nil
		d.childrenDoneLocked(s)
		d.sessionChangedLocked(s)
	})
	return d.recomputeLocked(s, false)
}

// turnEnd applies the Stop of s's agent (harness harnessID): the children
// alive then are read (a Codex agent's from its rollout, cx), and with
// any the turn waits on them. It reports whether it waits. Under
// Daemon.mu.
func (s *session) turnEnd(harnessID string, pl hookPayload, cx codexChildren, now int64) bool {
	switch daemonHarnesses[harnessID].children {
	case childrenListed:
		s.track = s.track.childrenAre(claudeChildren(pl.BackgroundTasks))
	case childrenTracked:
		s.track = cx.apply(s.track)
	}
	var waits bool
	s.track, waits = s.track.turnEnded(now)
	return waits
}

// childrenDoneLocked ends s's turn that waited on children: idle, and the
// turn_complete held back since its Stop. The caller tells the change.
func (d *Daemon) childrenDoneLocked(s *session) {
	s.track = s.track.childrenDone(d.opts.Now().UnixMilli())
	d.recomputeLocked(s, false)
	d.notifyLocked(s, turnCompleteNotice(d.eff.Notify.Lang, sessionLabel(s.s.Harness, s.s.Cwd)), nil)
}

func turnCompleteNotice(lang, label string) wire.NotificationData {
	return wire.NotificationData{Title: label, Body: notify.Text(lang, notify.PhraseTurnComplete), Level: wire.LevelInfo, Reason: reasonTurnComplete}
}
