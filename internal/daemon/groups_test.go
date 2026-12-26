package daemon

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/wire"
)

func place(id string, groups ...wire.SessionGroup) wire.SessionPlace {
	return wire.SessionPlace{ID: id, Groups: groups}
}

func setGroups(places ...wire.SessionPlace) wire.SessionSetGroupsParams {
	return wire.SessionSetGroupsParams{Sessions: places}
}

// inGroups reports whether s was placed, in exactly the groups named by ids.
func inGroups(s wire.Session, ids ...string) bool {
	if s.Groups == nil {
		return false
	}
	var got []string
	for _, g := range *s.Groups {
		got = append(got, g.ID)
	}
	return slices.Equal(got, ids)
}

// session.set_groups places several sessions at once and pushes each; a
// session taken out of its groups says so, unlike one never placed; a holder
// that reconnects changes nothing.
func TestSessionGroups(t *testing.T) {
	const other, never = "00000000000000e1", "00000000000000e2"
	e := startDaemon(t, fastConfig(), Options{})
	c, events := e.client()
	call(t, c, wire.MethodWatch, wire.WatchParams{}, nil)
	h := e.register(testSession(sid))
	e.register(testSession(other))
	e.register(testSession(never))

	outer := wire.SessionGroup{ID: "g-outer", Name: "リリース"}
	inner := wire.SessionGroup{ID: "g-inner", Number: 2}
	// A session that is gone does not hold back the others.
	call(t, c, wire.MethodSessionSetGroups, setGroups(place("00000000000000ff", outer), place(sid, outer, inner), place(other, outer)), nil)
	s := sessionUpdate(t, events, "placed", sid, func(s wire.Session) bool { return inGroups(s, "g-outer", "g-inner") })
	if got := *s.Groups; got[0] != outer || got[1] != inner {
		t.Fatalf("groups %+v", got)
	}
	sessionUpdate(t, events, "the other placed", other, func(s wire.Session) bool { return inGroups(s, "g-outer") })
	if got := listedSession(t, c, never).Groups; got != nil {
		t.Fatalf("a session nobody placed has groups %+v", *got)
	}

	h.Close()
	e.register(testSession(sid))
	if !inGroups(listedSession(t, c, sid), "g-outer", "g-inner") {
		t.Fatal("groups lost when the holder reconnected")
	}

	call(t, c, wire.MethodSessionSetGroups, setGroups(place(sid)), nil)
	sessionUpdate(t, events, "taken out", sid, func(s wire.Session) bool { return inGroups(s) })

	// One invalid place refuses all of them.
	for name, groups := range map[string][]wire.SessionGroup{
		"no group id":   {{Name: "x"}},
		"long group id": {{ID: strings.Repeat("a", 65)}},
		"line break":    {{ID: "g", Name: "a\nb"}},
		"long name":     {{ID: "g", Name: strings.Repeat("あ", 101)}},
		"long color":    {{ID: "g", Color: strings.Repeat("a", 33)}},
		"inside itself": {{ID: "g"}, {ID: "h"}, {ID: "g"}},
		"too deep":      deepGroups(17),
	} {
		err := callErr(c, wire.MethodSessionSetGroups, setGroups(place(never, outer), place(sid, groups...)), nil)
		if errCode(err) != wire.ErrBadRequest {
			t.Errorf("%s: %v, want %s", name, err, wire.ErrBadRequest)
		}
	}
	if got := listedSession(t, c, never).Groups; got != nil {
		t.Fatalf("placed by a refused call: %+v", *got)
	}
}

func deepGroups(n int) []wire.SessionGroup {
	var groups []wire.SessionGroup
	for i := range n {
		groups = append(groups, wire.SessionGroup{ID: strings.Repeat("g", i+1)})
	}
	return groups
}

// An app that sends no color keeps the group's, for the sessions already in
// it and for one it puts in.
func TestGroupColorStaysWithoutOne(t *testing.T) {
	const other = "00000000000000e1"
	e := startDaemon(t, fastConfig(), Options{})
	c, _ := e.client()
	e.register(testSession(sid))
	e.register(testSession(other))
	call(t, c, wire.MethodSessionSetGroups, setGroups(place(sid, wire.SessionGroup{ID: "g", Color: "red"})), nil)
	renamed := wire.SessionGroup{ID: "g", Name: "調査"}
	call(t, c, wire.MethodSessionSetGroups, setGroups(place(sid, renamed), place(other, renamed)), nil)
	want := wire.SessionGroup{ID: "g", Name: "調査", Color: "red"}
	for _, id := range []string{sid, other} {
		if got := listedSession(t, c, id).Groups; got == nil || !slices.Equal(*got, []wire.SessionGroup{want}) {
			t.Errorf("%s: groups %+v, want %+v", id, got, want)
		}
	}
	call(t, c, wire.MethodSessionSetGroups, setGroups(place(sid, wire.SessionGroup{ID: "g", Color: "blue"})), nil)
	if got := listedSession(t, c, sid).Groups; (*got)[0].Color != "blue" {
		t.Errorf("a new color was not taken: %+v", *got)
	}
}

// The session stopped.resume starts for a stopped agent is in its groups
// from its registration on.
func TestResumedAgentKeepsGroups(t *testing.T) {
	e := startStopped(t, true, "boot-1", Options{})
	c, _ := e.client()
	e.runAgent(agentSession(agentA, wire.HarnessClaude, t.TempDir(), 1000), "conv-a")
	call(t, c, wire.MethodSessionSetGroups, setGroups(place(agentA, wire.SessionGroup{ID: "g1", Color: "red"})), nil)
	e.stop()

	e2 := startStopped(t, false, "boot-2", Options{})
	c2, events := e2.client()
	call(t, c2, wire.MethodWatch, wire.WatchParams{}, nil)
	const s1 = "00000000000000f1"
	call(t, c2, wire.MethodStoppedClaim, wire.StoppedClaimParams{ID: agentA, SessionID: s1}, nil)
	resumed := testSession(s1)
	resumed.Harness, resumed.Command = "", []string{"/bin/sh", "-c", "trap : INT; claude --resume conv-a; exec '/bin/zsh' -l"}
	e2.register(resumed)
	if s := sessionUpdate(t, events, "resumed session", s1, func(wire.Session) bool { return true }); !inGroups(s, "g1") {
		t.Fatalf("resumed session's first update has groups %+v", s.Groups)
	}
}

// While an agent is stopped, its group is renamed over the live sessions
// and it is itself taken out of another one: the resumed session has both.
func TestStoppedAgentFollowsItsGroups(t *testing.T) {
	const s1, member = "00000000000000f1", "00000000000000e1"
	outer, inner := wire.SessionGroup{ID: "o", Name: "old"}, wire.SessionGroup{ID: "i"}
	e := startStopped(t, true, "boot-1", Options{})
	c, _ := e.client()
	e.runAgent(agentSession(agentA, wire.HarnessClaude, t.TempDir(), 1000), "conv-a")
	call(t, c, wire.MethodSessionSetGroups, setGroups(place(agentA, outer, inner)), nil)
	e.stop()

	e2 := startStopped(t, false, "boot-2", Options{})
	c2, _ := e2.client()
	e2.register(testSession(member))
	call(t, c2, wire.MethodSessionSetGroups, setGroups(place(agentA, outer), place(member, wire.SessionGroup{ID: "o", Name: "new"})), nil)
	call(t, c2, wire.MethodStoppedClaim, wire.StoppedClaimParams{ID: agentA, SessionID: s1}, nil)
	resumed := testSession(s1)
	resumed.Harness, resumed.Command = "", []string{"/bin/sh", "-c", "trap : INT; claude --resume conv-a; exec '/bin/zsh' -l"}
	e2.register(resumed)
	got := listedSession(t, c2, s1)
	if !inGroups(got, "o") || (*got.Groups)[0].Name != "new" {
		t.Fatalf("resumed session has groups %+v", got.Groups)
	}
}

// A kept shell restored after a reboot is in its groups again.
func TestRestoredShellKeepsGroups(t *testing.T) {
	e := startShells(t, true, "boot-1", fastConfig(), Options{})
	c, _ := e.client()
	e.keptShell(shellA, "/home/u")
	call(t, c, wire.MethodSessionSetGroups, setGroups(place(shellA, wire.SessionGroup{ID: "g1"})), nil)
	settle()
	e.stop()

	e2 := startShells(t, false, "boot-2", fastConfig(), Options{})
	if l := e2.stoppedShells(); len(l) != 1 {
		t.Fatalf("stopped shells %+v", l)
	}
	c2, _ := e2.client()
	e2.keptShell(shellA, "/home/u")
	if !inGroups(listedSession(t, c2, shellA), "g1") {
		t.Fatal("groups lost when the shell was restored")
	}
}

// Groups outlive a daemon restart while their session lives, those of a
// session taken out of its groups included; one that ended loses them.
func TestGroupsOutliveDaemonRestart(t *testing.T) {
	const live, out, ended = "00000000000000d1", "00000000000000d2", "00000000000000d3"
	e := startDaemon(t, fastConfig(), Options{})
	c, events := e.client()
	call(t, c, wire.MethodWatch, wire.WatchParams{}, nil)
	g := wire.SessionGroup{ID: "g1", Name: "調査"}
	e.register(testSession(live))
	e.register(testSession(out))
	h := e.register(testSession(ended))
	call(t, c, wire.MethodSessionSetGroups, setGroups(place(live, g), place(out), place(ended, g)), nil)
	h.Notify(wire.MethodHolderEnded, wire.ClosedParams{ID: ended, ExitCode: 0})
	await(t, events, "ended", event(wire.EventSessionEnded, func(ev wire.Event) bool { return ev.SessionID == ended }))
	e.stop()

	for _, id := range []string{live, out, ended} {
		e.answerAsHolder(id)
	}
	e2 := startDaemonAt(t, fastConfig(), Options{})
	c2, _ := e2.client()
	for _, id := range []string{live, out, ended} {
		e2.register(testSession(id))
	}
	if !inGroups(listedSession(t, c2, live), "g1") {
		t.Error("groups lost over the restart")
	}
	if !inGroups(listedSession(t, c2, out)) {
		t.Error("a session taken out of its groups is one never placed after the restart")
	}
	if got := listedSession(t, c2, ended).Groups; got != nil {
		t.Errorf("the ended session kept groups %+v", *got)
	}
}

// A session taken for lost that registers again keeps its groups.
func TestLostSessionKeepsGroups(t *testing.T) {
	e := startDaemon(t, fastConfig(), Options{GoneGrace: 100 * time.Millisecond})
	c, events := e.client()
	call(t, c, wire.MethodWatch, wire.WatchParams{}, nil)
	h := e.register(testSession(sid))
	call(t, c, wire.MethodSessionSetGroups, setGroups(place(sid, wire.SessionGroup{ID: "g1"})), nil)
	h.Close()
	await(t, events, "lost", event(wire.EventSessionEnded, nil))
	e.register(testSession(sid))
	if !inGroups(listedSession(t, c, sid), "g1") {
		t.Fatal("groups lost when the session lost registered again")
	}
}
