package daemon

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/transcript"
	"github.com/obutora/stagent/internal/wire"
)

// recordedHooks reads testdata/<name>: one hook payload per line, each
// with the time it came (timestamp).
func recordedHooks(t *testing.T, name string) ([]json.RawMessage, []time.Time) {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var hooks []json.RawMessage
	var stamps []time.Time
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var p struct {
			Timestamp time.Time `json:"timestamp"`
		}
		if err := json.Unmarshal(sc.Bytes(), &p); err != nil {
			t.Fatalf("%s line %d: %v", name, len(hooks)+1, err)
		}
		hooks = append(hooks, json.RawMessage(slices.Clone(sc.Bytes())))
		stamps = append(stamps, p.Timestamp)
	}
	return hooks, stamps
}

// childrenWatch records what a watcher sees of session sid: each state
// it moves to, each children_working it shows, and the turn_complete
// notifications.
type childrenWatch struct {
	states   []string
	children []int
	turns    int
}

func (w *childrenWatch) take(m *wire.Msg) {
	switch {
	case m.Method == wire.NotifySessionUpdated:
		var s wire.Session
		json.Unmarshal(m.Params, &s)
		if s.ID != sid {
			return
		}
		if w.states[len(w.states)-1] != s.State {
			w.states = append(w.states, s.State)
		}
		if w.children[len(w.children)-1] != s.ChildrenWorking {
			w.children = append(w.children, s.ChildrenWorking)
		}
	case notificationWith(reasonTurnComplete)(m):
		w.turns++
	}
}

// settle hands w the notifications of events until it saw children and
// turns, or for at most 5s; then a moment more, for any that should
// not come.
func (w *childrenWatch) settle(events chan *wire.Msg, children []int, turns int) {
	drain(events, w.take, func() bool {
		return len(w.children) >= len(children) && w.turns >= turns
	})
	deadline := time.After(100 * time.Millisecond)
	for {
		select {
		case m := <-events:
			w.take(m)
		case <-deadline:
			return
		}
	}
}

func newChildrenWatch() *childrenWatch {
	return &childrenWatch{states: []string{wire.StateIdle}, children: []int{0}}
}

// childrenSession starts a daemon on fake timers with one session of
// harness, and a watcher of it.
func childrenSession(t *testing.T, harness string, start time.Time, roots transcript.Roots) (*testEnv, *fakeTimers, *rpc.Client, chan *wire.Msg) {
	t.Helper()
	timers := &fakeTimers{clock: &fakeClock{t: start}}
	e := startDaemon(t, fastConfig(), Options{Now: timers.clock.Now, AfterFunc: timers.AfterFunc, Roots: roots})
	watcher, events := e.client()
	call(t, watcher, wire.MethodWatch, wire.WatchParams{}, nil)
	holder, _ := e.client()
	ws := testSession(sid)
	ws.Harness, ws.Command = harness, []string{harness}
	call(t, holder, wire.MethodHolderRegister, ws, nil)
	return e, timers, holder, events
}

func (e *testEnv) hookOf(harness string, payload json.RawMessage) {
	e.t.Helper()
	_, reply := e.hookAsync(wire.HookEventParams{Harness: harness, SessionID: sid, Payload: payload})
	answered(e.t, reply, "hook "+string(payload[:min(len(payload), 60)]))
}

// testdata/claude-children-hooks.jsonl: the hooks Claude Code 2.1.330 sent
// (#2096; paths shortened) for one prompt that started a background shell
// (sleep 30) and a background subagent (sleep 15) and ended its turn at
// once: Stop lists both as background_tasks; an internal agent of Claude's
// (agent_type "") stops after each Stop; the subagent stops, Claude takes
// a turn of its own for it (UserPromptSubmit <task-notification>), ends
// it with the shell still running, and takes another when the shell is
// done.
//
// The agent works while its subagent lives (children_working 1, no
// turn_complete); a background shell is not waited on.
func TestClaudeWorksWhileItsSubagentLives(t *testing.T) {
	hooks, stamps := recordedHooks(t, "claude-children-hooks.jsonl")
	e, timers, _, events := childrenSession(t, wire.HarnessClaude, stamps[0], nil)
	w := newChildrenWatch()
	for i, payload := range hooks {
		timers.advance(stamps[i])
		e.hookOf(wire.HarnessClaude, payload)
	}
	timers.advance(stamps[len(stamps)-1].Add(time.Minute))
	w.settle(events, []int{0, 1, 0}, 2)

	wantStates := []string{
		wire.StateIdle,
		wire.StateWorking,                 // the prompt, then the subagent, then Claude's turn for it
		wire.StateIdle,                    // only the shell left
		wire.StateWorking, wire.StateIdle, // Claude's turn for the shell
	}
	if !slices.Equal(w.states, wantStates) {
		t.Errorf("states %v, want %v", w.states, wantStates)
	}
	if want := []int{0, 1, 0}; !slices.Equal(w.children, want) {
		t.Errorf("children_working %v, want %v", w.children, want)
	}
	if w.turns != 2 {
		t.Errorf("%d turn_complete notifications, want 2", w.turns)
	}
}

// Claude takes a turn of its own when its last subagent is done; when none
// comes within childWakeGrace, the turn ended with that subagent.
func TestClaudeTurnEndsWhenItsLastSubagentEndsUnanswered(t *testing.T) {
	hooks, stamps := recordedHooks(t, "claude-children-hooks.jsonl")
	e, timers, _, events := childrenSession(t, wire.HarnessClaude, stamps[0], nil)
	w := newChildrenWatch()
	const subagentStop = 8 // the subagent's SubagentStop
	for i, payload := range hooks[:subagentStop+1] {
		timers.advance(stamps[i])
		e.hookOf(wire.HarnessClaude, payload)
	}
	w.settle(events, []int{0, 1, 0}, 0)
	if want := []string{wire.StateIdle, wire.StateWorking}; !slices.Equal(w.states, want) || w.turns != 0 {
		t.Fatalf("right after the subagent: states %v, %d turn_complete; want %v, none", w.states, w.turns, want)
	}
	timers.advance(stamps[subagentStop].Add(childWakeGrace))
	w.settle(events, []int{0, 1, 0}, 1)
	if want := []string{wire.StateIdle, wire.StateWorking, wire.StateIdle}; !slices.Equal(w.states, want) || w.turns != 1 {
		t.Errorf("after the grace: states %v, %d turn_complete; want %v, 1", w.states, w.turns, want)
	}
}

// The count goes with the agent's process: when it ends, or the harness
// leaves (SessionEnd), no child keeps the session working.
func TestChildrenGoWithTheAgentsProcess(t *testing.T) {
	hooks, stamps := recordedHooks(t, "claude-children-hooks.jsonl")
	const firstStop = 5
	for _, end := range []string{"exit", "SessionEnd"} {
		t.Run(end, func(t *testing.T) {
			e, timers, holder, events := childrenSession(t, wire.HarnessClaude, stamps[0], nil)
			w := newChildrenWatch()
			for i, payload := range hooks[:firstStop+1] {
				timers.advance(stamps[i])
				e.hookOf(wire.HarnessClaude, payload)
			}
			w.settle(events, []int{0, 1}, 0)
			wantState := wire.StateExited
			if end == "exit" {
				holder.Notify(wire.MethodHolderEnded, wire.ClosedParams{ID: sid})
			} else {
				wantState = wire.StateIdle
				e.hookOf(wire.HarnessClaude, json.RawMessage(`{"hook_event_name":"SessionEnd","session_id":"0cba2bb1","reason":"other"}`))
			}
			w.settle(events, []int{0, 1, 0}, 0)
			if !slices.Equal(w.children, []int{0, 1, 0}) || w.states[len(w.states)-1] != wantState {
				t.Errorf("children_working %v, states %v; want [0 1 0], ending %s", w.children, w.states, wantState)
			}
			// The subagent's end tells nothing any more.
			e.hookOf(wire.HarnessClaude, hooks[8])
			timers.advance(stamps[8].Add(childWakeGrace))
			w.settle(events, nil, 0)
			if w.turns != 0 || w.states[len(w.states)-1] != wantState {
				t.Errorf("after the subagent's end: states %v, %d turn_complete", w.states, w.turns)
			}
		})
	}
}

// codexRollout writes a Codex rollout of thread id under root
// (sessions/YYYY/MM/DD) holding records, and returns its path.
func codexRollout(t *testing.T, root, id string, records ...string) string {
	t.Helper()
	dir := filepath.Join(root, "sessions", "2026", "12", "05")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "rollout-2026-12-05T19-28-01-"+id+".jsonl")
	var b []byte
	for _, r := range records {
		b = append(b, r...)
		b = append(b, '\n')
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

const (
	codexParent = "01a245bf-1b28-7421-a89a-f916a4246f02"
	codexChild  = "01a245bf-6034-7021-85d3-afd62685a072"
)

func codexSubagentActivity(kind, child string) string {
	return `{"timestamp":"2026-12-05T10:28:19.643Z","type":"event_msg","payload":{"type":"item_completed","thread_id":"` + codexParent +
		`","item":{"type":"SubAgentActivity","id":"call_9d56","kind":"` + kind + `","agent_thread_id":"` + child + `","agent_path":"/root/sleep20"}}}`
}

func codexEvent(kind string) string {
	return `{"timestamp":"2026-12-05T10:28:20.000Z","type":"event_msg","payload":{"type":"` + kind + `"}}`
}

func codexHook(event, transcript, extra string) json.RawMessage {
	return json.RawMessage(`{"hook_event_name":"` + event + `","session_id":"` + codexParent + `","transcript_path":"` + transcript + `","cwd":"/w"` + extra + `}`)
}

// Codex (#2096) ends its turn with its subagent running and never wakes
// for it; the subagent's SubagentStart may come after that Stop (0.5 s
// after it), but the parent's rollout records the subagent started before
// it. The agent works until its last subagent stops, then its turn ends
// there, with one turn_complete.
func TestCodexWorksUntilItsLastSubagentStops(t *testing.T) {
	start := time.Date(2026, 12, 5, 10, 28, 15, 0, time.UTC)
	root := t.TempDir() // CODEX_HOME
	e, _, _, events := childrenSession(t, wire.HarnessCodex, start, transcript.Roots{wire.HarnessCodex: root})
	parent := codexRollout(t, root, codexParent, codexEvent("task_started"), codexSubagentActivity("started", codexChild))
	codexRollout(t, root, codexChild, codexEvent("task_started"))
	w := newChildrenWatch()

	e.hookOf(wire.HarnessCodex, codexHook("UserPromptSubmit", parent, `,"prompt":"spawn one"`))
	e.hookOf(wire.HarnessCodex, codexHook("Stop", parent, `,"last_assistant_message":"STARTED"`))
	e.hookOf(wire.HarnessCodex, codexHook("SubagentStart", parent, `,"agent_id":"`+codexChild+`"`))
	w.settle(events, []int{0, 1}, 0)
	if want := []string{wire.StateIdle, wire.StateWorking}; !slices.Equal(w.states, want) || w.turns != 0 {
		t.Fatalf("subagent running: states %v, %d turn_complete; want %v, none", w.states, w.turns, want)
	}
	e.hookOf(wire.HarnessCodex, codexHook("SubagentStop", parent, `,"agent_id":"`+codexChild+`"`))
	w.settle(events, []int{0, 1, 0}, 1)
	if want := []string{wire.StateIdle, wire.StateWorking, wire.StateIdle}; !slices.Equal(w.states, want) || w.turns != 1 {
		t.Errorf("subagent stopped: states %v, %d turn_complete; want %v, 1", w.states, w.turns, want)
	}
}

// A Codex subagent stopped with interrupt_agent sends no SubagentStop
// (openai/codex#38142): at the parent's next Stop, a subagent whose own
// rollout ends its turn (turn_aborted, task_complete) is no longer
// counted.
func TestCodexInterruptedSubagentIsNotWaitedOn(t *testing.T) {
	start := time.Date(2026, 12, 5, 10, 28, 15, 0, time.UTC)
	root := t.TempDir() // CODEX_HOME
	e, _, _, events := childrenSession(t, wire.HarnessCodex, start, transcript.Roots{wire.HarnessCodex: root})
	parent := codexRollout(t, root, codexParent, codexEvent("task_started"))
	codexRollout(t, root, codexChild, codexEvent("task_started"))
	w := newChildrenWatch()

	e.hookOf(wire.HarnessCodex, codexHook("UserPromptSubmit", parent, `,"prompt":"spawn one"`))
	e.hookOf(wire.HarnessCodex, codexHook("SubagentStart", parent, `,"agent_id":"`+codexChild+`"`))
	e.hookOf(wire.HarnessCodex, codexHook("Stop", parent, ``))
	w.settle(events, []int{0, 1}, 0)
	if w.turns != 0 {
		t.Fatalf("turn_complete with the subagent running")
	}
	// The user has the agent interrupt it.
	e.hookOf(wire.HarnessCodex, codexHook("UserPromptSubmit", parent, `,"prompt":"stop it"`))
	codexRollout(t, root, codexChild, codexEvent("task_started"), codexEvent("turn_aborted"))
	e.hookOf(wire.HarnessCodex, codexHook("Stop", parent, ``))
	w.settle(events, []int{0, 1, 0}, 1)
	if want := []string{wire.StateIdle, wire.StateWorking, wire.StateIdle}; !slices.Equal(w.states, want) || w.turns != 1 {
		t.Errorf("states %v, %d turn_complete; want %v, 1", w.states, w.turns, want)
	}
}

// Any process of the user can report a hook: a Stop naming a file outside
// Codex's transcripts as its rollout is not read for subagents.
func TestCodexRolloutOutsideTranscriptsNotRead(t *testing.T) {
	start := time.Date(2026, 12, 5, 10, 28, 15, 0, time.UTC)
	e, _, _, events := childrenSession(t, wire.HarnessCodex, start, transcript.Roots{wire.HarnessCodex: t.TempDir()})
	elsewhere := codexRollout(t, t.TempDir(), codexParent, codexEvent("task_started"), codexSubagentActivity("started", codexChild))
	w := newChildrenWatch()

	e.hookOf(wire.HarnessCodex, codexHook("UserPromptSubmit", elsewhere, `,"prompt":"spawn one"`))
	e.hookOf(wire.HarnessCodex, codexHook("Stop", elsewhere, ``))
	w.settle(events, []int{0}, 1)
	if want := []string{wire.StateIdle, wire.StateWorking, wire.StateIdle}; !slices.Equal(w.states, want) || w.turns != 1 {
		t.Errorf("states %v, %d turn_complete; want %v, 1", w.states, w.turns, want)
	}
}
