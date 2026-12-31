package daemon

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/rewind"
	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/scrollback"
	"github.com/obutora/stagent/internal/wire"
)

// agentIn is a claude session whose cwd is a git work tree and whose holder
// keeps its output.
type agentIn struct {
	*testEnv
	holder *rpc.Client
	app    *rpc.Client
	out    *scrollback.Store
	dir    string
}

func startAgentIn(t *testing.T, opts Options) *agentIn {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("XDG_CONFIG_HOME", "")
	a := &agentIn{testEnv: startDaemon(t, fastConfig(), opts), dir: t.TempDir()}
	a.git("init", "-q", "-b", "main")
	a.app, _ = a.client()
	a.register(sid)
	out, err := scrollback.Open(a.layout.SessionDataDir(sid), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { out.Close() })
	a.out = out
	return a
}

func (a *agentIn) register(id string) {
	a.t.Helper()
	a.holder, _ = a.client()
	s := testSession(id)
	s.Cwd = a.dir
	call(a.t, a.holder, wire.MethodHolderRegister, s, nil)
}

func (a *agentIn) git(args ...string) string {
	a.t.Helper()
	c := exec.Command("git", args...)
	c.Dir = a.dir
	b, err := c.CombinedOutput()
	if err != nil {
		a.t.Fatalf("git %v: %v\n%s", args, err, b)
	}
	return strings.TrimSpace(string(b))
}

func (a *agentIn) write(name, content string) {
	a.t.Helper()
	if err := os.WriteFile(filepath.Join(a.dir, name), []byte(content), 0o644); err != nil {
		a.t.Fatal(err)
	}
}

func (a *agentIn) read(name string) string {
	b, err := os.ReadFile(filepath.Join(a.dir, name))
	if err != nil {
		return "(none)"
	}
	return string(b)
}

func (a *agentIn) print(s string) {
	a.t.Helper()
	if _, err := a.out.Write([]byte(s)); err != nil {
		a.t.Fatal(err)
	}
}

func (a *agentIn) hook(event, more string) {
	a.t.Helper()
	_, reply := a.hookAsync(wire.HookEventParams{Harness: wire.HarnessClaude, SessionID: sid,
		Payload: json.RawMessage(`{"hook_event_name":"` + event + `","session_id":"conv-1"` + more + `}`)})
	answered(a.t, reply, event)
}

// report sends the holder's reading of the output, and returns once the
// daemon has it.
func (a *agentIn) report(state string, lastInput int64) {
	a.t.Helper()
	a.holder.Notify(wire.MethodHolderUpdate, wire.SessionPatch{ID: sid, State: &state,
		StateSource: ptr(wire.SourceActivity), LastInputAt: &lastInput})
	call(a.t, a.holder, wire.MethodPing, nil, nil)
}

func (a *agentIn) timeline() wire.TimelineResult {
	a.t.Helper()
	var res wire.TimelineResult
	call(a.t, a.app, wire.MethodSessionTimeline, wire.SessionRef{ID: sid}, &res)
	return res
}

type span struct {
	turn       int
	start, end int64 // end -1: it goes on
}

func spans(res wire.TimelineResult) []span {
	var out []span
	for _, t := range res.Turns {
		s := span{t.Turn, t.StartOffset, -1}
		if t.EndOffset != nil {
			s.end = *t.EndOffset
		}
		out = append(out, s)
	}
	return out
}

func (a *agentIn) wantTurns(want ...span) {
	a.t.Helper()
	if got := spans(a.timeline()); !reflect.DeepEqual(got, want) {
		a.t.Fatalf("turns %v, want %v", got, want)
	}
}

func TestTurnsFollowWorkingAndIdle(t *testing.T) {
	a := startAgentIn(t, Options{})
	a.out.Resize(80, 24)
	a.print("hello")
	a.wantTurns()

	before := time.Now().UnixMilli()
	a.hook("UserPromptSubmit", `,"prompt":"one"`)
	a.wantTurns(span{1, 5, -1})
	a.print("12345")
	// Waiting for an answer is part of the turn, whatever output says.
	a.hook("PreToolUse", `,"tool_name":"AskUserQuestion","tool_input":{"questions":[{"question":"q?","options":[{"label":"a"}]}]}`)
	a.wantTurns(span{1, 5, -1})
	a.print("12345")
	a.hook("PostToolUse", `,"tool_name":"AskUserQuestion"`)
	a.hook("Stop", "")
	a.wantTurns(span{1, 5, 15})
	a.print("rest")
	a.hook("Notification", `,"notification_type":"idle_prompt"`)
	a.wantTurns(span{1, 5, 15})

	a.hook("UserPromptSubmit", `,"prompt":"two"`)
	a.print("x")
	a.hook("Stop", "")
	a.wantTurns(span{1, 5, 15}, span{2, 19, 20})

	res := a.timeline()
	if res.First != 0 || res.End != 20 || len(res.Points) == 0 || len(res.Sizes) != 1 || res.Sizes[0] != (wire.TimelineSize{Offset: 0, Cols: 80, Rows: 24}) {
		t.Fatalf("timeline %+v", res)
	}
	one, two := res.Turns[0], res.Turns[1]
	if one.StartedAt < before || one.EndedAt == nil || *one.EndedAt < one.StartedAt || two.StartedAt < *one.EndedAt {
		t.Fatalf("times of %+v and %+v", one, two)
	}
}

// Without hooks the output tells, once something was typed: neither the
// start-up screen nor a redraw is a turn.
func TestTurnsFromOutput(t *testing.T) {
	a := startAgentIn(t, Options{})
	a.report(wire.StateWorking, 0)
	a.report(wire.StateIdle, 0)
	a.wantTurns()
	input := time.Now().UnixMilli()
	a.report(wire.StateWorking, input+1000)
	a.print("abc")
	a.report(wire.StateIdle, input+1000)
	a.wantTurns(span{1, 0, 3})
	a.report(wire.StateWorking, input-1000)
	a.report(wire.StateIdle, input-1000)
	a.wantTurns(span{1, 0, 3})
}

// An agent that tells of its prompts starts no turn while one is typed.
func TestTypingIsNoTurn(t *testing.T) {
	a := startAgentIn(t, Options{})
	a.hook("UserPromptSubmit", `,"prompt":"one"`)
	a.hook("Stop", "")
	time.Sleep(overrideGraceMs*time.Millisecond + 50*time.Millisecond)
	a.report(wire.StateWorking, time.Now().UnixMilli())
	a.wantTurns(span{1, 0, 0})
}

func TestTurnsSurviveADaemonRestart(t *testing.T) {
	a := startAgentIn(t, Options{})
	a.print("abc")
	a.hook("UserPromptSubmit", `,"prompt":"one"`)
	a.stop()
	a.testEnv = startDaemonAt(t, fastConfig(), Options{})
	a.app, _ = a.client()
	a.register(sid) // it rests by now
	a.wantTurns(span{1, 3, 3})
	a.hook("UserPromptSubmit", `,"prompt":"two"`)
	a.wantTurns(span{1, 3, 3}, span{2, 3, -1})
}

// slowGit makes git take delay for every file it records.
func (a *agentIn) slowGit(delay string) {
	a.t.Helper()
	if runtime.GOOS == "windows" {
		a.t.Skip("the filter is a shell command")
	}
	a.git("config", "filter.slow.clean", "sleep "+delay+"; cat")
	a.write(".gitattributes", "slow filter=slow\n")
}

// Until an agent told of its first prompt, typing it starts the turn, and
// the state is being recorded when the hook of the prompt comes: the agent
// must not change a file before that is done either.
func TestTheFirstPromptWaitsForTheStateBeforeIt(t *testing.T) {
	a := startAgentIn(t, Options{})
	a.slowGit("0.5")
	a.write("slow", "before")
	a.report(wire.StateWorking, time.Now().UnixMilli()+1000)
	a.wantTurns(span{1, 0, -1})
	a.hook("UserPromptSubmit", `,"prompt":"one"`)
	if tl := a.timeline(); len(tl.Turns) != 1 || !tl.Turns[0].Restorable {
		t.Fatalf("the hook returned before the state was recorded: %+v", tl.Turns)
	}
	a.write("slow", "after")
	a.hook("Stop", "")
	p := wire.RestoreParams{Turn: 1}
	p.Token = a.preview(p).Token
	if _, err := a.tryRestore(p); err != nil || a.read("slow") != "before" {
		t.Fatalf("restored %q, %v", a.read("slow"), err)
	}
}

// A state that is not recorded because a preview or a restore has the work
// tree says nothing of how long git takes there: the next turn's is.
func TestWaitingForAPreviewDoesNotStopTheRecording(t *testing.T) {
	a := startAgentIn(t, Options{})
	a.write("a", "before")
	tree, err := rewind.Open(t.Context(), a.dir)
	if err != nil {
		t.Fatal(err)
	}
	unlock, _, err := a.d.lockTree(t.Context(), tree)
	if err != nil {
		t.Fatal(err)
	}
	a.turn(func() { a.write("a", "one") })
	unlock()
	a.turn(func() { a.write("a", "two") })
	if tl := a.timeline(); len(tl.Turns) != 2 || tl.Turns[0].Restorable || !tl.Turns[1].Restorable {
		t.Fatalf("turns %+v, want the second alone restorable", tl.Turns)
	}
}

// turn runs one turn of the agent, changing files with work.
func (a *agentIn) turn(work func()) {
	a.t.Helper()
	a.hook("UserPromptSubmit", `,"prompt":"p"`)
	work()
	a.print("work")
	a.hook("Stop", "")
}

func (a *agentIn) preview(p wire.RestoreParams) wire.RestorePreview {
	a.t.Helper()
	p.ID = sid
	var res wire.RestorePreview
	call(a.t, a.app, wire.MethodSessionRestorePreview, p, &res)
	return res
}

func (a *agentIn) tryRestore(p wire.RestoreParams) (wire.RestoreResult, error) {
	p.ID = sid
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var res wire.RestoreResult
	err := a.app.Call(ctx, wire.MethodSessionRestore, p, &res)
	return res, err
}

func TestRestoreBeforeATurnAndTakeItBack(t *testing.T) {
	a := startAgentIn(t, Options{})
	a.write("a", "before")
	a.turn(func() { a.write("a", "after"); a.write("b", "made") })
	a.turn(func() { a.write("a", "last") })
	tl := a.timeline()
	if len(tl.Turns) != 2 || !tl.Turns[0].Restorable || !tl.Turns[1].Restorable || len(tl.Restores) != 0 {
		t.Fatalf("timeline %+v", tl)
	}

	pre := a.preview(wire.RestoreParams{Turn: 1})
	want := []wire.RestoreFile{{Path: "a", Change: "modify"}, {Path: "b", Change: "delete"}}
	if !reflect.DeepEqual(pre.Files, want) || pre.Total != 2 || len(pre.Blocked) != 0 || a.read("a") != "last" {
		t.Fatalf("preview %+v, want %v", pre, want)
	}
	res, err := a.tryRestore(wire.RestoreParams{Turn: 1, Token: pre.Token})
	if err != nil || res != (wire.RestoreResult{Restore: 1, Total: 2}) {
		t.Fatalf("restore: %+v, %v", res, err)
	}
	if a.read("a") != "before" || a.read("b") != "(none)" {
		t.Fatalf("a %q, b %q", a.read("a"), a.read("b"))
	}
	if rs := a.timeline().Restores; len(rs) != 1 || rs[0].Restore != 1 || rs[0].Turn != 1 || rs[0].Undoes != 0 {
		t.Fatalf("restores %+v", rs)
	}

	back := wire.RestoreParams{Restore: 1}
	back.Token = a.preview(back).Token
	if res, err = a.tryRestore(back); err != nil || res.Restore != 2 {
		t.Fatalf("taking it back: %+v, %v", res, err)
	}
	if a.read("a") != "last" || a.read("b") != "made" {
		t.Fatalf("a %q, b %q", a.read("a"), a.read("b"))
	}
	if rs := a.timeline().Restores; len(rs) != 2 || rs[1].Undoes != 1 {
		t.Fatalf("restores %+v", rs)
	}
}

// Once a session is no longer listed the app cannot take its restores back.
// Until retention deletes the state the user can, by the command the app
// shows (PROTOCOL.md "Timeline").
func TestARestoreIsTakenBackByHandOnceTheSessionIsGone(t *testing.T) {
	a := startAgentIn(t, Options{EndedLinger: time.Millisecond})
	a.write("a", "before")
	a.git("add", "a")
	a.turn(func() { a.write("a", "after"); a.write("b", "made") })
	p := wire.RestoreParams{Turn: 1}
	p.Token = a.preview(p).Token
	if _, err := a.tryRestore(p); err != nil {
		t.Fatal(err)
	}
	rs := a.timeline().Restores
	if len(rs) != 1 || rs[0].Worktree == "" {
		t.Fatalf("restores %+v", rs)
	}
	a.end()
	if _, err := a.tryRestore(wire.RestoreParams{Restore: 1, Token: "t"}); errCode(err) != wire.ErrNotFound {
		t.Fatalf("restore of a session that is gone: %v", err)
	}
	a.git("-C", rs[0].Worktree, "restore", "--source=refs/stagent/restores/"+sid+"/1", "--worktree", "--", ".")
	if a.read("a") != "after" || a.read("b") != "made" {
		t.Fatalf("a %q, b %q", a.read("a"), a.read("b"))
	}
}

func TestThePreviewNamesWhatComesBackInexact(t *testing.T) {
	a := startAgentIn(t, Options{})
	a.git("config", "core.autocrlf", "input")
	a.write("dos", "a\r\n")
	a.write("unix", "a\n")
	a.turn(func() { a.write("dos", "b\r\n"); a.write("unix", "b\n") })
	if pre := a.preview(wire.RestoreParams{Turn: 1}); pre.Total != 2 || !reflect.DeepEqual(pre.Inexact, []string{"dos"}) {
		t.Fatalf("preview %+v, want dos alone inexact", pre)
	}
}

func TestRestoreOnlyWhatThePreviewShowed(t *testing.T) {
	a := startAgentIn(t, Options{})
	a.write("a", "before")
	a.turn(func() { a.write("a", "after") })
	pre := a.preview(wire.RestoreParams{Turn: 1})
	a.write("mine", "typed since")
	if _, err := a.tryRestore(wire.RestoreParams{Turn: 1, Token: pre.Token}); errCode(err) != wire.ErrChanged {
		t.Fatalf("restore: %v, want %s", err, wire.ErrChanged)
	}
	if a.read("a") != "after" || a.read("mine") != "typed since" || len(a.timeline().Restores) != 0 {
		t.Fatal("something was restored")
	}
}

func TestNoRestoreWhileAnAgentWorks(t *testing.T) {
	a := startAgentIn(t, Options{})
	a.write("a", "before")
	a.turn(func() { a.write("a", "after") })
	p := wire.RestoreParams{Turn: 1}
	p.Token = a.preview(p).Token

	refused := func(what string) {
		t.Helper()
		if _, err := a.tryRestore(p); errCode(err) != wire.ErrBusy {
			t.Fatalf("restore while %s: %v, want %s", what, err, wire.ErrBusy)
		}
		if a.read("a") != "after" {
			t.Fatal("something was restored")
		}
	}
	a.hook("UserPromptSubmit", `,"prompt":"p"`)
	refused("it works")
	a.hook("Stop", "")

	// Another session's agent in the same work tree, below its root.
	sub := filepath.Join(a.dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	h, _ := a.client()
	other := testSession("fedcba9876543210")
	other.Cwd, other.State = sub, wire.StateWorking
	call(t, h, wire.MethodHolderRegister, other, nil)
	refused("another works there")
}

// An agent that starts while the files are being put back finds them as it
// left them.
func TestATurnStartingEndsTheRestore(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the filter is a shell command")
	}
	a := startAgentIn(t, Options{})
	started := filepath.Join(t.TempDir(), "started")
	a.git("config", "filter.slow.clean", "cat")
	a.git("config", "filter.slow.smudge", "touch '"+started+"'; sleep 1; cat")
	a.write(".gitattributes", "a filter=slow\n")
	a.write("a", "before")
	a.write("b", "before")
	a.turn(func() { a.write("a", "after"); a.write("b", "after") })
	p := wire.RestoreParams{Turn: 1}
	p.Token = a.preview(p).Token
	os.Remove(started)

	done := make(chan error, 1)
	go func() {
		_, err := a.tryRestore(p)
		done <- err
	}()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the restore never wrote a file")
		}
	}
	a.hook("UserPromptSubmit", `,"prompt":"p"`)
	if a.read("a") != "after" || a.read("b") != "after" {
		t.Fatalf("the agent goes on with a %q, b %q", a.read("a"), a.read("b"))
	}
	if err := <-done; errCode(err) != wire.ErrBusy {
		t.Fatalf("restore: %v, want %s", err, wire.ErrBusy)
	}
	if tl := a.timeline(); len(tl.Restores) != 0 {
		t.Fatalf("restores %+v", tl.Restores)
	}
}

func TestRestoreParamsAreChecked(t *testing.T) {
	a := startAgentIn(t, Options{})
	a.turn(func() {})
	for _, c := range []struct {
		p    wire.RestoreParams
		code string
	}{
		{wire.RestoreParams{}, wire.ErrBadRequest},
		{wire.RestoreParams{Turn: 1, Restore: 1}, wire.ErrBadRequest},
		{wire.RestoreParams{Turn: 9}, wire.ErrNotFound},
		{wire.RestoreParams{Restore: 1}, wire.ErrNotFound},
	} {
		if _, err := a.tryRestore(c.p); errCode(err) != c.code {
			t.Errorf("%+v: %v, want %s", c.p, err, c.code)
		}
	}
}

// The recorded states go after scrollback_days, and with the session's
// output. What another installation recorded in the same repository, for
// longer perhaps, stays.
func TestRetentionDeletesRecordedStates(t *testing.T) {
	const days = 24 * time.Hour // fastConfig keeps the output for 3
	clock := &fakeClock{t: time.Now()}
	a := startAgentIn(t, Options{Now: clock.Now, EndedLinger: time.Millisecond})
	a.write("a", "1")
	a.turn(func() { a.write("a", "2") })
	theirs, ours := "refs/stagent/turns/00000000000000ff/1", "refs/stagent/turns/"+sid
	a.git("update-ref", theirs, ours+"/1")
	refs := func(want ...string) {
		t.Helper()
		if got := a.git("for-each-ref", "--format=%(refname)"); got != strings.Join(want, "\n") {
			t.Fatalf("refs %q, want %q", got, want)
		}
	}
	a.d.sweepNow()
	refs(theirs, ours+"/1")
	clock.Set(time.Now().Add(4 * days))
	if a.timeline().Turns[0].Restorable {
		t.Error("a state of four days ago can be restored")
	}
	a.d.sweepNow() // the session is live: its output stays
	refs(theirs)

	clock.Set(time.Now())
	a.turn(func() { a.write("a", "3") })
	refs(theirs, ours+"/2")
	a.end()
	// Its output goes for its size, before its age: the state with it.
	big := filepath.Join(a.d.layout.SessionDataDir(sid), "big.seg")
	if err := os.WriteFile(big, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(big, 513<<20); err != nil { // sparse
		t.Fatal(err)
	}
	a.d.sweepNow()
	refs(theirs)
	if _, err := os.Stat(a.d.layout.SessionDataDir(sid)); err == nil {
		t.Fatal("its data directory stayed")
	}
}

// end ends the session and returns once the daemon does not list it.
func (a *agentIn) end() {
	a.t.Helper()
	a.out.Close()
	a.holder.Close()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		var res wire.SessionsListResult
		call(a.t, a.app, wire.MethodSessionsList, struct{}{}, &res)
		if len(res.Sessions) == 0 {
			return
		}
		if time.Now().After(deadline) {
			a.t.Fatalf("the session stays listed: %+v", res.Sessions)
		}
	}
}

// While something of a session is left in a repository, the notes that say
// where outlive its output: an uninstall finds it by them.
func TestTheNotesStayWithWhatIsLeft(t *testing.T) {
	a := startAgentIn(t, Options{EndedLinger: time.Millisecond})
	a.write("a", "1")
	a.turn(func() { a.write("a", "2") })
	data := a.d.layout.SessionDataDir(sid)
	left := filepath.Join(a.dir, ".git", "stagent", "restore-x")
	if err := os.MkdirAll(filepath.Join(left, "moved"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(left, "moved", "1"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.d.dropSession(sid); err != nil {
		t.Fatal(err)
	}
	if f, err := os.ReadDir(data); err != nil || len(f) != 1 || f[0].Name() != "turns.json" {
		t.Fatalf("%s holds %v (%v), want turns.json alone", data, f, err)
	}
	if err := os.RemoveAll(left); err != nil {
		t.Fatal(err)
	}
	if err := a.d.dropSession(sid); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(data); err == nil {
		t.Fatal("the notes stayed with nothing left")
	}
}
