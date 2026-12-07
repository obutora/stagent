package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/wire"
)

func setMuted(id string, muted bool) wire.SessionMutedParams {
	return wire.SessionMutedParams{ID: id, Muted: muted}
}

// noNotification fails when a notification event comes within wait.
func noNotification(t *testing.T, events chan *wire.Msg, what string, wait time.Duration) {
	t.Helper()
	deadline := time.After(wait)
	for {
		select {
		case m := <-events:
			if event(wire.EventNotification, nil)(m) {
				t.Fatalf("%s: notification %s", what, m.Params)
			}
		case <-deadline:
			return
		}
	}
}

func prompt(id, text string) wire.HookEventParams {
	b, _ := json.Marshal(map[string]string{"prompt": text})
	return wire.HookEventParams{Harness: wire.HarnessClaude, Event: "UserPromptSubmit", SessionID: id, Payload: b}
}

// A muted session raises no notification, in-app or pushed, and stays
// muted across its holder reconnecting; unmuted, it notifies again.
func TestMutedSessionNotifiesNothing(t *testing.T) {
	e, reqs := pushEnv(t, nil, Options{})
	c, events := e.client()
	call(t, c, wire.MethodWatch, wire.WatchParams{}, nil)
	h := e.register(testSession(sid))

	call(t, c, wire.MethodSessionSetMuted, setMuted(sid, true), nil)
	sessionUpdate(t, events, "muted", sid, func(s wire.Session) bool { return s.Muted })
	h.Close()
	e.register(testSession(sid))
	if !listedSession(t, c, sid).Muted {
		t.Fatal("muting lost when the holder reconnected")
	}

	e.hook(stop(sid))
	noNotification(t, events, "muted turn end", 400*time.Millisecond)
	noReq(t, reqs, "muted turn end", 100*time.Millisecond)

	call(t, c, wire.MethodSessionSetMuted, setMuted(sid, false), nil)
	e.hook(prompt(sid, "go on"))
	e.hook(stop(sid))
	await(t, events, "unmuted turn end in-app", notificationWith("turn_complete"))
	wantPush(t, reqs, "unmuted turn end", sid, "Turn complete")

	if err := callErr(c, wire.MethodSessionSetMuted, setMuted("00000000000000ff", true), nil); errCode(err) != wire.ErrNotFound {
		t.Errorf("unknown session: %v, want %s", err, wire.ErrNotFound)
	}
}

// The first prompt names a session that has no nickname, its first line
// clipped to 40 characters; a command names nothing, later prompts do not
// rename, a nickname the user gave is kept, and naming.auto off names
// nothing.
func TestSessionNamedFromFirstPrompt(t *testing.T) {
	e := startDaemon(t, fastConfig(), Options{})
	c, events := e.client()
	call(t, c, wire.MethodWatch, wire.WatchParams{}, nil)
	const user, off = "00000000000000e1", "00000000000000e2"
	e.register(testSession(sid))
	e.register(testSession(user))

	e.hook(prompt(sid, "/clear"))
	if got := listedSession(t, c, sid); got.Nickname != "" {
		t.Fatalf("named by a command: %q", got.Nickname)
	}
	e.hook(prompt(sid, "\n  Fix   the login bug\nwith details on the second line"))
	got := sessionUpdate(t, events, "named", sid, func(s wire.Session) bool { return s.Nickname != "" })
	if got.Nickname != "Fix the login bug" || !got.NicknameAuto {
		t.Fatalf("nickname %q auto %v", got.Nickname, got.NicknameAuto)
	}
	e.hook(prompt(sid, "Now something else"))
	if got := listedSession(t, c, sid).Nickname; got != "Fix the login bug" {
		t.Fatalf("renamed by a later prompt: %q", got)
	}

	call(t, c, wire.MethodSessionSetNickname, setNickname(user, "ビルド係"), nil)
	e.hook(prompt(user, "Build the release"))
	if got := listedSession(t, c, user); got.Nickname != "ビルド係" || got.NicknameAuto {
		t.Fatalf("the user's nickname became %q (auto %v)", got.Nickname, got.NicknameAuto)
	}

	long := "あいうえおかきくけこさしすせそたちつてとなにぬねのはひふへほまみむめもやゆよらりるれろわをん"
	e.register(testSession("00000000000000e3"))
	e.hook(prompt("00000000000000e3", long))
	want := "あいうえおかきくけこさしすせそたちつてとなにぬねのはひふへほまみむめもやゆよら…"
	if got := listedSession(t, c, "00000000000000e3").Nickname; got != want {
		t.Fatalf("long prompt named %q, want %q", got, want)
	}

	call(t, c, wire.MethodConfigSet, wire.ConfigSetParams{Config: json.RawMessage(`{"naming": {"auto": false}}`)}, nil)
	e.register(testSession(off))
	e.hook(prompt(off, "Write the docs"))
	if got := listedSession(t, c, off).Nickname; got != "" {
		t.Fatalf("named with naming.auto off: %q", got)
	}
}

// A session taken for lost that registers again keeps its muting, and a
// nickname the user removed stays removed: its next prompt names nothing.
func TestLostSessionKeepsMutingAndSettledName(t *testing.T) {
	e := startDaemon(t, fastConfig(), Options{GoneGrace: 100 * time.Millisecond})
	c, events := e.client()
	call(t, c, wire.MethodWatch, wire.WatchParams{}, nil)
	h := e.register(testSession(sid))
	call(t, c, wire.MethodSessionSetMuted, setMuted(sid, true), nil)
	call(t, c, wire.MethodSessionSetNickname, setNickname(sid, "ビルド係"), nil)
	call(t, c, wire.MethodSessionSetNickname, setNickname(sid, ""), nil)
	h.Close()
	await(t, events, "lost", event(wire.EventSessionEnded, nil))

	e.register(testSession(sid))
	if !listedSession(t, c, sid).Muted {
		t.Fatal("muting lost when the session lost registered again")
	}
	e.hook(prompt(sid, "Fix the login bug"))
	if got := listedSession(t, c, sid).Nickname; got != "" {
		t.Fatalf("a removed nickname replaced by %q after the session was lost", got)
	}
}

// A daemon restart keeps a session's nickname settled: one the user
// removed is not replaced by a prompt.
func TestSettledNameOutlivesDaemonRestart(t *testing.T) {
	const removed = "00000000000000e4"
	e := startDaemon(t, fastConfig(), Options{})
	c, _ := e.client()
	e.register(testSession(removed))
	call(t, c, wire.MethodSessionSetNickname, setNickname(removed, "ビルド係"), nil)
	call(t, c, wire.MethodSessionSetNickname, setNickname(removed, ""), nil)
	e.stop()

	e.answerAsHolder(removed)
	e2 := startDaemonAt(t, fastConfig(), Options{})
	c2, _ := e2.client()
	e2.register(testSession(removed))
	e2.hook(prompt(removed, "Fix the login bug"))
	if got := listedSession(t, c2, removed).Nickname; got != "" {
		t.Fatalf("a removed nickname replaced by %q after the restart", got)
	}
}

// claudeToolLine is a Claude Code record of one tool call at at.
func claudeToolLine(id, tool, input string, at time.Time) string {
	return fmt.Sprintf(`{"type":"assistant","isSidechain":false,"timestamp":%q,"message":{"role":"assistant","content":[{"type":"tool_use","id":%q,"name":%q,"input":%s}]}}`,
		at.UTC().Format(time.RFC3339Nano), id, tool, input) + "\n"
}

// While an app watches, a working agent's newest tool call since its
// prompt is Session.last_tool; the next prompt drops it.
func TestLastToolOfWorkingAgent(t *testing.T) {
	e := startDaemon(t, fastConfig(), Options{ToolInterval: 20 * time.Millisecond})
	c, events := e.client()
	call(t, c, wire.MethodWatch, wire.WatchParams{}, nil)
	e.register(testSession(sid))
	path := filepath.Join(t.TempDir(), "conv.jsonl")
	before := claudeToolLine("toolu_0", "Bash", `{"command":"ls"}`, time.Now().Add(-time.Hour))
	if err := os.WriteFile(path, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]string{"prompt": "price table", "transcript_path": path, "session_id": "conv-1"})
	e.hook(wire.HookEventParams{Harness: wire.HarnessClaude, Event: "UserPromptSubmit", SessionID: sid, Payload: b})

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(claudeToolLine("toolu_1", "Edit", `{"file_path":"/repo/src/Pricing.svelte"}`, time.Now().Add(time.Second)))
	f.Close()
	sessionUpdate(t, events, "last tool", sid, func(s wire.Session) bool { return s.LastTool == "Edit /repo/src/Pricing.svelte" })

	e.hook(prompt(sid, "and the footer"))
	if got := listedSession(t, c, sid).LastTool; got != "" {
		t.Fatalf("last tool after a new prompt %q", got)
	}
}
