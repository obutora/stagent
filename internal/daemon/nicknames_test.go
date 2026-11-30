package daemon

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/obutora/stagent/internal/ipc"
	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/wire"
)

// nextNickname returns the next holder.nickname a holder got.
func nextNickname(t *testing.T, holderMsgs chan *wire.Msg, what string) string {
	t.Helper()
	m := await(t, holderMsgs, what, func(m *wire.Msg) bool { return m.Method == wire.MethodHolderNickname })
	var p wire.SessionNicknameParams
	json.Unmarshal(m.Params, &p)
	return p.Nickname
}

func setNickname(id, nick string) wire.SessionNicknameParams {
	return wire.SessionNicknameParams{ID: id, Nickname: nick}
}

// session.set_nickname trims the nickname, pushes the session and tells
// its holder; a holder that reconnects keeps it; a line break, a control
// character or more than 40 characters is bad_request, an unknown session
// not_found; an empty nickname removes it.
func TestSessionNickname(t *testing.T) {
	e := startDaemon(t, fastConfig(), Options{})
	c, events := e.client()
	call(t, c, wire.MethodWatch, wire.WatchParams{}, nil)
	h, holderMsgs := e.client()
	call(t, h, wire.MethodHolderRegister, testSession(sid), nil)

	call(t, c, wire.MethodSessionSetNickname, setNickname(sid, "  ビルド係\t"), nil)
	sessionUpdate(t, events, "nickname set", sid, func(s wire.Session) bool { return s.Nickname == "ビルド係" })
	if got := listedSession(t, c, sid).Nickname; got != "ビルド係" {
		t.Fatalf("listed nickname %q", got)
	}
	if got := nextNickname(t, holderMsgs, "holder told"); got != "ビルド係" {
		t.Fatalf("holder.nickname %q", got)
	}

	h.Close()
	h2, holder2Msgs := e.client()
	call(t, h2, wire.MethodHolderRegister, testSession(sid), nil)
	if got := listedSession(t, c, sid).Nickname; got != "ビルド係" {
		t.Fatalf("nickname after the holder reconnected %q", got)
	}
	if got := nextNickname(t, holder2Msgs, "reconnected holder told"); got != "ビルド係" {
		t.Fatalf("holder.nickname after reconnecting %q", got)
	}

	longest := strings.Repeat("あ", nicknameMax)
	call(t, c, wire.MethodSessionSetNickname, setNickname(sid, longest), nil)
	for name, nick := range map[string]string{
		"line break":     "a\nb",
		"line separator": "a\u2028b",
		"control":        "a\x1bb",
		"too long":       longest + "a",
	} {
		if err := callErr(c, wire.MethodSessionSetNickname, setNickname(sid, nick), nil); errCode(err) != wire.ErrBadRequest {
			t.Errorf("%s: %v, want %s", name, err, wire.ErrBadRequest)
		}
	}
	if err := callErr(c, wire.MethodSessionSetNickname, setNickname("", "x"), nil); errCode(err) != wire.ErrBadRequest {
		t.Errorf("no id: %v, want %s", err, wire.ErrBadRequest)
	}
	if err := callErr(c, wire.MethodSessionSetNickname, setNickname("00000000000000ff", "x"), nil); errCode(err) != wire.ErrNotFound {
		t.Errorf("unknown session: %v, want %s", err, wire.ErrNotFound)
	}
	if got := listedSession(t, c, sid).Nickname; got != longest {
		t.Fatalf("nickname after the refused ones %q, want the 40 characters", got)
	}

	call(t, c, wire.MethodSessionSetNickname, setNickname(sid, "  "), nil)
	sessionUpdate(t, events, "nickname removed", sid, func(s wire.Session) bool { return s.Nickname == "" })
	if got := listedSession(t, c, sid).Nickname; got != "" {
		t.Fatalf("nickname after removing %q", got)
	}
}

// A nickname outlives a daemon restart while its session lives: the holder
// registering again gets it back. One of a session that ended, or whose
// holder no longer answers when the daemon starts, is gone.
func TestNicknameOutlivesDaemonRestart(t *testing.T) {
	const live, ended, gone = "00000000000000d1", "00000000000000d2", "00000000000000d3"
	e := startDaemon(t, fastConfig(), Options{})
	c, events := e.client()
	call(t, c, wire.MethodWatch, wire.WatchParams{}, nil)
	holders := map[string]*rpc.Client{}
	for _, id := range []string{live, ended, gone} {
		holders[id] = e.register(testSession(id))
		call(t, c, wire.MethodSessionSetNickname, setNickname(id, "n-"+id), nil)
	}
	holders[ended].Notify(wire.MethodHolderEnded, wire.ClosedParams{ID: ended, ExitCode: 0})
	await(t, events, "ended", event(wire.EventSessionEnded, func(ev wire.Event) bool { return ev.SessionID == ended }))
	e.stop()

	for _, id := range []string{live, ended} {
		ln, err := ipc.Listen(e.layout.HolderAddr(id))
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
	}
	e2 := startDaemonAt(t, fastConfig(), Options{})
	c2, _ := e2.client()
	h, holderMsgs := e2.client()
	call(t, h, wire.MethodHolderRegister, testSession(live), nil)
	if got := listedSession(t, c2, live).Nickname; got != "n-"+live {
		t.Fatalf("nickname after the restart %q", got)
	}
	if got := nextNickname(t, holderMsgs, "holder told after the restart"); got != "n-"+live {
		t.Fatalf("holder.nickname after the restart %q", got)
	}
	for _, id := range []string{ended, gone} {
		e2.register(testSession(id))
		if got := listedSession(t, c2, id).Nickname; got != "" {
			t.Errorf("%s: nickname %q after the restart, want none", id, got)
		}
	}
}

// A stopped agent keeps its session's nickname, and the session
// stopped.resume starts for it has it from its registration on.
func TestStoppedAgentKeepsNickname(t *testing.T) {
	e := startStopped(t, true, "boot-1", Options{})
	c, _ := e.client()
	e.runAgent(agentSession(agentA, wire.HarnessClaude, t.TempDir(), 1000), "conv-a")
	call(t, c, wire.MethodSessionSetNickname, setNickname(agentA, "調査"), nil)
	e.stop()

	e2 := startStopped(t, false, "boot-2", Options{})
	if l := e2.stoppedList(); len(l) != 1 || l[0].ID != agentA || l[0].Nickname != "調査" {
		t.Fatalf("stopped %+v", l)
	}
	c2, events := e2.client()
	call(t, c2, wire.MethodWatch, wire.WatchParams{}, nil)
	const s1 = "00000000000000f1"
	var res wire.StoppedClaimResult
	call(t, c2, wire.MethodStoppedClaim, wire.StoppedClaimParams{ID: agentA, SessionID: s1}, &res)
	if res.Agent == nil || res.Agent.Nickname != "調査" {
		t.Fatalf("claim %+v", res)
	}
	h, holderMsgs := e2.client()
	resumed := testSession(s1)
	resumed.Harness, resumed.Command = "", []string{"/bin/sh", "-c", "trap : INT; claude --resume conv-a; exec '/bin/zsh' -l"}
	call(t, h, wire.MethodHolderRegister, resumed, nil)
	if s := sessionUpdate(t, events, "resumed session", s1, func(wire.Session) bool { return true }); s.Nickname != "調査" {
		t.Fatalf("resumed session's first update has nickname %q", s.Nickname)
	}
	if got := nextNickname(t, holderMsgs, "resumed holder told"); got != "調査" {
		t.Fatalf("holder.nickname %q", got)
	}
}

// A push names a session that has a nickname by it alone, in place of its
// harness and folder.
func TestPushNamesSessionByNickname(t *testing.T) {
	e, reqs := pushEnv(t, nil, Options{})
	c, _ := e.client()
	e.register(testSession(sid))
	call(t, c, wire.MethodSessionSetNickname, setNickname(sid, "ビルド係"), nil)
	e.hook(stop(sid))
	if r := wantPush(t, reqs, "turn_complete", sid, "Turn complete"); r.title != "box · ビルド係" {
		t.Fatalf("push titled %q", r.title)
	}
}
