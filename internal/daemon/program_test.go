package daemon

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/wire"
)

// The program's own report beats a hook; once it has none, the hook's
// state is back.
func TestProgramStateBeatsHookState(t *testing.T) {
	tr := stateTrack{}.hookState(wire.StateNeedsApproval, 1000)
	tr = tr.holderReport(wire.StateWorking, wire.SourceProgram, 1100)
	if st, src := tr.merged(); st != wire.StateWorking || src != wire.SourceProgram {
		t.Fatalf("merged = %s/%s, want working/program", st, src)
	}
	tr = tr.holderReport(wire.StateIdle, wire.SourceActivity, 1200)
	if st, src := tr.merged(); st != wire.StateNeedsApproval || src != wire.SourceHook {
		t.Fatalf("merged = %s/%s after the records went, want needs_approval/hook", st, src)
	}
	tr = tr.holderReport(wire.StateWaitingInput, wire.SourceProgram, 1300).exited()
	if st, src := tr.merged(); st != wire.StateExited || src != wire.SourceProcess {
		t.Fatalf("merged = %s/%s after the exit, want exited/process", st, src)
	}
}

// A program asking the user is a fresh ask, even when the session was
// idle before (output alone from idle to waiting_input is a reminder).
func TestProgramQuestionFromIdlePushes(t *testing.T) {
	e, reqs := pushEnv(t, nil, Options{})
	h := e.register(shellSession(sid))
	q := &wire.ProgramStatus{Root: &wire.StatusRecord{State: wire.ProgramBlocked, Kind: wire.ProgramKindQuestion, Since: 1}}
	h.Notify(wire.MethodHolderUpdate, wire.SessionPatch{ID: sid, State: ptr(wire.StateWaitingInput),
		StateSource: ptr(wire.SourceProgram), Program: q})
	wantPush(t, reqs, "question pushed", sid, "Waiting for input")
}

func shellSession(id string) wire.Session {
	s := testSession(id)
	s.Harness, s.Command = wire.HarnessOther, []string{"bash"}
	return s
}

func noticeOf(t *testing.T, m *wire.Msg) wire.NotificationData {
	t.Helper()
	_, n := decodeEvent[wire.NotificationData](t, m)
	return n
}

// A kept shell whose program reports it is blocked lists as waiting for
// approval and pushes; the push carries a fixed phrase, the program's
// message stays in the app. Back to working settles the push.
func TestProgramBlockedPushesAndSettles(t *testing.T) {
	e, reqs := pushEnv(t, nil, Options{})
	watcher, events := e.client()
	call(t, watcher, wire.MethodWatch, wire.WatchParams{}, nil)
	h := e.register(shellSession(sid))

	blocked := &wire.ProgramStatus{Root: &wire.StatusRecord{State: wire.ProgramBlocked, Kind: wire.ProgramKindPermission,
		App: "terraform", Msg: "Apply 3 to add?", Since: 1}}
	h.Notify(wire.MethodHolderUpdate, wire.SessionPatch{ID: sid, State: ptr(wire.StateNeedsApproval),
		StateSource: ptr(wire.SourceProgram), Program: blocked})
	m := await(t, events, "listed as needs_approval", sessionState(wire.StateNeedsApproval))
	var s wire.Session
	json.Unmarshal(m.Params, &s)
	if s.StateSource != wire.SourceProgram || s.Program == nil || s.Program.Root == nil || s.Program.Root.Msg != "Apply 3 to add?" {
		t.Fatalf("session %+v program %+v", s, s.Program)
	}
	n := noticeOf(t, await(t, events, "needs_approval in-app", notificationWith(reasonNeedsApproval)))
	if n.Body != "Needs approval: Apply 3 to add?" || n.Title != "terraform · proj" {
		t.Fatalf("in-app notification %+v", n)
	}
	wantPush(t, reqs, "needs_approval pushed", sid, "Needs approval")

	working := &wire.ProgramStatus{Root: &wire.StatusRecord{State: wire.ProgramWorking, App: "terraform", Since: 2}}
	h.Notify(wire.MethodHolderUpdate, wire.SessionPatch{ID: sid, State: ptr(wire.StateWorking),
		StateSource: ptr(wire.SourceProgram), Program: working})
	wantClear(t, reqs, "back to working", sid)
}

// done and error records notify once each, as a turn complete; error at
// warn level.
func TestProgramDoneAndErrorNotify(t *testing.T) {
	e, reqs := pushEnv(t, nil, Options{})
	watcher, events := e.client()
	call(t, watcher, wire.MethodWatch, wire.WatchParams{}, nil)
	h := e.register(shellSession(sid))

	done := &wire.ProgramStatus{Root: &wire.StatusRecord{State: wire.ProgramDone, App: "brew", Msg: "Upgraded 12 packages", Since: 5}}
	h.Notify(wire.MethodHolderUpdate, wire.SessionPatch{ID: sid, State: ptr(wire.StateIdle),
		StateSource: ptr(wire.SourceProgram), Program: done})
	n := noticeOf(t, await(t, events, "done in-app", notificationWith(reasonTurnComplete)))
	if n.Level != wire.LevelInfo || n.Body != "Turn complete: Upgraded 12 packages" {
		t.Fatalf("done notification %+v", n)
	}
	wantPush(t, reqs, "done pushed", sid, "Turn complete")

	// The same record again (a redraw of the same report) is no news.
	again := &wire.ProgramStatus{Root: &wire.StatusRecord{State: wire.ProgramDone, App: "brew", Msg: "Upgraded 12 packages", Since: 5}}
	h.Notify(wire.MethodHolderUpdate, wire.SessionPatch{ID: sid, Program: again})
	noReq(t, reqs, "same done", 300*time.Millisecond)

	failed := &wire.ProgramStatus{Children: []wire.StatusRecord{{ID: "eu-west", State: wire.ProgramError, App: "deploy", Since: 9}}}
	h.Notify(wire.MethodHolderUpdate, wire.SessionPatch{ID: sid, Program: failed})
	n = noticeOf(t, await(t, events, "error in-app", func(m *wire.Msg) bool {
		return notificationWith(reasonTurnComplete)(m) && noticeOf(t, m).Level == wire.LevelWarn
	}))
	if n.Body != "Stopped with an error" {
		t.Fatalf("error notification %+v", n)
	}
	wantPush(t, reqs, "error pushed", sid, "Stopped with an error")
}

// What OSC 9;4 sends, progress and then its error (2) and progress again,
// is a working root that raises no notification.
func TestConEmuProgressDoesNotNotify(t *testing.T) {
	e, reqs := pushEnv(t, nil, Options{})
	watcher, events := e.client()
	call(t, watcher, wire.MethodWatch, wire.WatchParams{}, nil)
	h := e.register(shellSession(sid))
	for _, root := range []wire.StatusRecord{
		{State: wire.ProgramWorking, Progress: new(30), Since: 1},
		{State: wire.ProgramWorking, Since: 2},
		{State: wire.ProgramWorking, Progress: new(40), Since: 3},
	} {
		h.Notify(wire.MethodHolderUpdate, wire.SessionPatch{ID: sid, Program: &wire.ProgramStatus{Root: &root}})
	}
	noReq(t, reqs, "9;4 progress", 300*time.Millisecond)
	for {
		select {
		case m := <-events:
			if notificationWith(reasonTurnComplete)(m) {
				t.Fatalf("9;4 progress notified: %+v", noticeOf(t, m))
			}
		default:
			return
		}
	}
}

// Child records that work make children_working; with no records left the
// session has no program.
func TestProgramChildrenWorkingAndRemoval(t *testing.T) {
	e := startDaemon(t, fastConfig(), Options{})
	watcher, events := e.client()
	call(t, watcher, wire.MethodWatch, wire.WatchParams{}, nil)
	h := e.register(shellSession(sid))

	p := &wire.ProgramStatus{
		Root: &wire.StatusRecord{State: wire.ProgramWorking, App: "deploy", Since: 1},
		Children: []wire.StatusRecord{
			{ID: "a", State: wire.ProgramWorking, Since: 1},
			{ID: "b", State: wire.ProgramWorking, Since: 1},
			{ID: "c", State: wire.ProgramDone, Since: 1},
		},
	}
	h.Notify(wire.MethodHolderUpdate, wire.SessionPatch{ID: sid, State: ptr(wire.StateWorking),
		StateSource: ptr(wire.SourceProgram), Program: p})
	await(t, events, "two children working", func(m *wire.Msg) bool {
		var s wire.Session
		return m.Method == wire.NotifySessionUpdated && json.Unmarshal(m.Params, &s) == nil && s.ChildrenWorking == 2
	})
	h.Notify(wire.MethodHolderUpdate, wire.SessionPatch{ID: sid, State: ptr(wire.StateIdle),
		StateSource: ptr(wire.SourceActivity), Program: &wire.ProgramStatus{}})
	await(t, events, "records gone", func(m *wire.Msg) bool {
		var s wire.Session
		return m.Method == wire.NotifySessionUpdated && json.Unmarshal(m.Params, &s) == nil && s.Program == nil && s.ChildrenWorking == 0
	})
}
