//go:build !windows

package daemon

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/harness"
	"github.com/obutora/stagent/internal/ptable"
	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/wire"
)

// The process tree the delegation tests see (pid: name, parent):
//
//	100 stagent (the parent session's holder), 1
//	200 claude (the parent agent, argv per test), 100
//	300 zsh, 200
//	400 stagent delegate, 300 — an agent in a session
//	500 zsh, 100
//	600 stagent delegate, 500 — a session's shell, no agent
//	700 claude, 1
//	800 stagent delegate, 700 — an agent outside sessions
//	900 stagent bridge, 1 — the app
//	1000 stagent (a delegated child session's holder), 1
//	1100 claude (the child agent), 1000
//	1200 stagent delegate, 1100 — the child asking in turn
const (
	pidAgentCLI   = 400
	pidShellCLI   = 600
	pidOutsideCLI = 800
	pidApp        = 900
	parentHolder  = 100
)

func delegationTable(claudeArgv []string) harness.Table {
	procs := map[int]ptable.Proc{
		100:  {PID: 100, PPID: 1, Name: "stagent"},
		200:  {PID: 200, PPID: 100, Name: "claude"},
		300:  {PID: 300, PPID: 200, Name: "zsh"},
		400:  {PID: 400, PPID: 300, Name: "stagent"},
		500:  {PID: 500, PPID: 100, Name: "zsh"},
		600:  {PID: 600, PPID: 500, Name: "stagent"},
		700:  {PID: 700, PPID: 1, Name: "claude"},
		800:  {PID: 800, PPID: 700, Name: "stagent"},
		900:  {PID: 900, PPID: 1, Name: "stagent"},
		1000: {PID: 1000, PPID: 1, Name: "stagent"},
		1100: {PID: 1100, PPID: 1000, Name: "claude"},
		1200: {PID: 1200, PPID: 1100, Name: "stagent"},
	}
	return harness.Table{
		Process: func(pid int) (ptable.Proc, bool) { p, ok := procs[pid]; return p, ok },
		Argv: func(pid int) ([]string, error) {
			switch pid {
			case 200:
				return claudeArgv, nil
			case 700:
				return []string{"claude"}, nil
			}
			return []string{procs[pid].Name}, nil
		},
	}
}

type delegEnv struct {
	*testEnv
	clock  *fakeClock
	timers *fakeTimers
	peer   *atomic.Int64
	spawns chan spawned
	app    *rpc.Client
	events chan *wire.Msg
	cwd    string
	parent *rpc.Client // the parent session's holder
}

// startDelegationDaemon runs a daemon whose connections come from the
// processes of delegationTable (the parent agent started with claudeArgv),
// whose timers run on its fake clock (timers.advance) and whose holders
// are only recorded, with the parent session (held by pid 100,
// conversation conv-1, its directory cwd) and a watching app.
func startDelegationDaemon(t *testing.T, cfg wire.Config, claudeArgv []string) *delegEnv {
	t.Helper()
	peer := &atomic.Int64{}
	peer.Store(pidApp)
	peerPID := func(net.Conn) (int, error) { return int(peer.Load()), nil }
	table := delegationTable(claudeArgv)
	clock := &fakeClock{t: time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)}
	timers := &fakeTimers{clock: clock}
	spawns := make(chan spawned, 8)
	e := startDaemon(t, cfg, Options{
		Now:       clock.Now,
		AfterFunc: timers.AfterFunc,
		Guard:     &harness.Guard{Lineage: harness.Lineage{PeerPID: peerPID, Table: table}},
		Lineage:   &harness.Lineage{PeerPID: peerPID, Table: table},
		LoginEnv:  func() ([]string, error) { return nil, nil },
		SpawnHolder: func(exe string, args []string, dir string, env []string, logPath string) (int, bool, error) {
			spawns <- spawned{exe, args, dir, env}
			return 0, false, nil
		},
	})
	de := &delegEnv{testEnv: e, clock: clock, timers: timers, peer: peer, spawns: spawns, cwd: t.TempDir()}
	ps := testSession(sid)
	ps.HolderPID, ps.Cwd, ps.ConversationID = parentHolder, de.cwd, "conv-1"
	de.parent = de.register(ps)
	de.app, de.events = de.clientAs(pidApp)
	call(t, de.app, wire.MethodWatch, wire.WatchParams{}, nil)
	return de
}

// clientAs connects as process pid.
func (e *delegEnv) clientAs(pid int) (*rpc.Client, chan *wire.Msg) {
	e.t.Helper()
	e.peer.Store(int64(pid))
	c, ch := e.client()
	call(e.t, c, wire.MethodPing, struct{}{}, nil) // accepted: traced as pid
	e.peer.Store(pidApp)
	return c, ch
}

func (e *delegEnv) open(pid int, p wire.DelegationOpenParams) (wire.DelegationOpenResult, error) {
	e.t.Helper()
	c, _ := e.clientAs(pid)
	var res wire.DelegationOpenResult
	err := do(c, wire.MethodDelegationOpen, p, &res)
	return res, err
}

func (e *delegEnv) mustOpen(p wire.DelegationOpenParams) wire.DelegationOpenResult {
	e.t.Helper()
	res, err := e.open(pidAgentCLI, p)
	if err != nil {
		e.t.Fatalf("delegation.open: %v", err)
	}
	return res
}

func (e *delegEnv) get(id string) (wire.Delegation, error) {
	var res wire.Delegation
	err := do(e.app, wire.MethodDelegationGet, wire.DelegationRef{ID: id}, &res)
	return res, err
}

func (e *delegEnv) answer(id string, approve bool) (wire.DelegationAnswerResult, error) {
	var res wire.DelegationAnswerResult
	err := do(e.app, wire.MethodDelegationAnswer, wire.DelegationAnswerParams{ID: id, Approve: approve, Lang: wire.LangJa}, &res)
	return res, err
}

// awaitState waits for request id to reach state.
func (e *delegEnv) awaitState(id, state string) wire.Delegation {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		dl, err := e.get(id)
		if err == nil && dl.State == state {
			return dl
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("delegation %s: %+v (%v), want %s", id, dl, err, state)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func do(c *rpc.Client, method string, params, result any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return c.Call(ctx, method, params, result)
}

func shared(task string) wire.DelegationOpenParams {
	return wire.DelegationOpenParams{Task: task, Isolation: wire.IsolationShared}
}

// Only a coding agent running in a stagent session may ask: not a shell of
// a session, not an agent outside sessions, not the app. The request is
// recorded pending with its parent (session, conversation, harness,
// permission read: no flag), pushed to watchers, and the reply comes at
// once.
func TestDelegationOpenOnlyFromAgentInSession(t *testing.T) {
	e := startDelegationDaemon(t, fastConfig(), []string{"claude"})
	for _, pid := range []int{pidShellCLI, pidOutsideCLI, pidApp} {
		if _, err := e.open(pid, shared("look")); errCode(err) != wire.ErrNotInSession {
			t.Errorf("delegation.open from pid %d: %v, want %s", pid, err, wire.ErrNotInSession)
		}
	}
	res := e.mustOpen(shared("Investigate the flaky test\nin pkg/foo"))
	if res.State != wire.DelegationPending || res.Existed || !strings.HasPrefix(res.DelegationID, "dlg_") {
		t.Fatalf("open: %+v", res)
	}
	m := await(t, e.events, "delegation.changed", func(m *wire.Msg) bool { return m.Method == wire.NotifyDelegationChanged })
	var ch wire.DelegationChangedParams
	json.Unmarshal(m.Params, &ch)
	dl := ch.Delegation
	want := wire.DelegationParent{ConversationRef: wire.ConversationRef{SessionID: sid, ConversationID: "conv-1", Harness: wire.HarnessClaude},
		Permission: wire.PermissionRead, Cwd: e.cwd, Live: true}
	if dl.ID != res.DelegationID || dl.Parent != want || dl.Title != "Investigate the flaky test" ||
		dl.Harness != wire.HarnessClaude || dl.Permission != wire.PermissionRead ||
		dl.ExpiresAt-dl.CreatedAt != (24*time.Hour).Milliseconds() {
		t.Fatalf("recorded %+v", dl)
	}
	var w wire.WatchResult
	call(t, e.app, wire.MethodWatch, wire.WatchParams{}, &w)
	if len(w.Delegations) != 1 || w.Delegations[0].ID != dl.ID {
		t.Fatalf("watch delegations: %+v", w.Delegations)
	}
}

// delegation.answer is refused to agents' process trees; the app's first
// answer counts, a second one is closed.
func TestDelegationAnswerFirstOnlyAndNotFromAgents(t *testing.T) {
	e := startDelegationDaemon(t, fastConfig(), []string{"claude"})
	id := e.mustOpen(shared("look")).DelegationID
	agent, _ := e.clientAs(pidAgentCLI)
	if err := do(agent, wire.MethodDelegationAnswer, wire.DelegationAnswerParams{ID: id, Approve: true}, nil); errCode(err) != wire.ErrAgentRefused {
		t.Fatalf("answer from an agent: %v, want %s", err, wire.ErrAgentRefused)
	}
	res, err := e.answer(id, false)
	if err != nil || res.Delegation.State != wire.DelegationRefused || res.Delegation.Lang != wire.LangJa || res.Delegation.EndedAt == 0 {
		t.Fatalf("refuse: %+v %v", res, err)
	}
	if _, err := e.answer(id, true); errCode(err) != wire.ErrClosed {
		t.Fatalf("second answer: %v, want %s", err, wire.ErrClosed)
	}
	if _, err := e.answer("dlg_0000000000000000", true); errCode(err) != wire.ErrNotFound {
		t.Fatalf("unknown request: %v", err)
	}
	select {
	case s := <-e.spawns:
		t.Fatalf("a refused request started %v", s.args)
	default:
	}
}

// The content is checked against ADR 0030's table.
func TestDelegationOpenChecksContent(t *testing.T) {
	e := startDelegationDaemon(t, fastConfig(), []string{"claude", "--permission-mode", "acceptEdits"})
	for name, p := range map[string]wire.DelegationOpenParams{
		"no task":         shared("  "),
		"task too long":   shared(strings.Repeat("x", wire.DelegationTaskMax+1)),
		"task NUL":        shared("a\x00b"),
		"task escape":     shared("a\x1b[2Jb"),
		"title two lines": {Task: "t", Title: "a\nb", Isolation: wire.IsolationShared},
		"title too long":  {Task: "t", Title: strings.Repeat("題", 81), Isolation: wire.IsolationShared},
		"role too long":   {Task: "t", Role: strings.Repeat("r", 41), Isolation: wire.IsolationShared},
		"harness":         {Task: "t", Harness: "gemini", Isolation: wire.IsolationShared},
		"model":           {Task: "t", Model: "-rm", Isolation: wire.IsolationShared},
		"isolation":       {Task: "t", Isolation: "vm"},
		"permission":      {Task: "t", Permission: "admin", Isolation: wire.IsolationShared},
		"request id":      {Task: "t", ClientRequestID: "a b", Isolation: wire.IsolationShared},
		"request id long": {Task: "t", ClientRequestID: strings.Repeat("a", 65), Isolation: wire.IsolationShared},
	} {
		if _, err := e.open(pidAgentCLI, p); errCode(err) != wire.ErrBadRequest {
			t.Errorf("%s: %v, want %s", name, err, wire.ErrBadRequest)
		}
	}
	ok := wire.DelegationOpenParams{
		Task: "tab\tand\nnewline", Title: strings.Repeat("題", 80), Role: strings.Repeat("r", 40),
		Harness: wire.HarnessCodex, Model: "gpt-5.1-codex:high", Isolation: wire.IsolationShared,
		Permission: wire.PermissionWrite, ClientRequestID: strings.Repeat("a", 64),
	}
	if _, err := e.open(pidAgentCLI, ok); err != nil {
		t.Fatalf("at the limits: %v", err)
	}
}

// A child gets no more than its parent's command line gave it: without a
// flag the parent reads only; all is never asked for.
func TestDelegationPermissionEscalation(t *testing.T) {
	e := startDelegationDaemon(t, fastConfig(), []string{"claude"})
	p := shared("fix it")
	p.Permission = wire.PermissionWrite
	if _, err := e.open(pidAgentCLI, p); errCode(err) != wire.ErrPermissionEscalation {
		t.Fatalf("write from a reading parent: %v", err)
	}
	p.Permission = wire.PermissionAll
	if _, err := e.open(pidAgentCLI, p); errCode(err) != wire.ErrPermissionEscalation {
		t.Fatalf("all: %v", err)
	}

	e = startDelegationDaemon(t, fastConfig(), []string{"claude", "--dangerously-skip-permissions"})
	p.Permission = wire.PermissionWrite
	if _, err := e.open(pidAgentCLI, p); err != nil {
		t.Fatalf("write from an all parent: %v", err)
	}
	p.Permission = wire.PermissionAll
	if _, err := e.open(pidAgentCLI, p); errCode(err) != wire.ErrPermissionEscalation {
		t.Fatalf("all from an all parent: %v", err)
	}
}

// The same client_request_id of the same parent conversation answers the
// first request as it is now; asking for something else with it is a
// conflict.
func TestDelegationClientRequestID(t *testing.T) {
	e := startDelegationDaemon(t, fastConfig(), []string{"claude"})
	p := shared("look")
	p.ClientRequestID = "req-1"
	first := e.mustOpen(p)
	if _, err := e.answer(first.DelegationID, false); err != nil {
		t.Fatal(err)
	}
	again := e.mustOpen(p)
	if again.DelegationID != first.DelegationID || !again.Existed || again.State != wire.DelegationRefused {
		t.Fatalf("again: %+v, want %s existed refused", again, first.DelegationID)
	}
	p.Task = "look elsewhere"
	if _, err := e.open(pidAgentCLI, p); errCode(err) != wire.ErrConflict {
		t.Fatalf("other content: %v, want %s", err, wire.ErrConflict)
	}
}

// Five requests may wait on a host; the sixth is too_many at once.
// Expired and answered ones make room.
func TestDelegationPendingLimitAndLifetime(t *testing.T) {
	e := startDelegationDaemon(t, fastConfig(), []string{"claude"})
	var ids []string
	for range wire.DelegationPendingMax {
		ids = append(ids, e.mustOpen(shared("look")).DelegationID)
	}
	if _, err := e.open(pidAgentCLI, shared("one more")); errCode(err) != wire.ErrTooMany {
		t.Fatalf("sixth: %v, want %s", err, wire.ErrTooMany)
	}
	if _, err := e.answer(ids[0], false); err != nil {
		t.Fatal(err)
	}
	e.mustOpen(shared("now there is room"))

	start := e.clock.Now()
	e.clock.Set(start.Add(24 * time.Hour))
	if dl, _ := e.get(ids[1]); dl.State != wire.DelegationExpired || dl.EndedAt != start.Add(24*time.Hour).UnixMilli() {
		t.Fatalf("after 24 h: %+v", dl)
	}
	if _, err := e.answer(ids[1], true); errCode(err) != wire.ErrClosed {
		t.Fatalf("answer after expiry: %v", err)
	}
	e.clock.Set(start.Add(24*time.Hour + 7*24*time.Hour))
	if _, err := e.get(ids[1]); errCode(err) != wire.ErrNotFound {
		t.Fatalf("7 days after it closed: %v, want %s", err, wire.ErrNotFound)
	}
	var list wire.DelegationListResult
	call(t, e.app, wire.MethodDelegationList, wire.DelegationListParams{}, &list)
	if len(list.Delegations) != 0 {
		t.Fatalf("list: %+v", list.Delegations)
	}
}

// A request survives the daemon's restart.
func TestDelegationsKeptAcrossRestart(t *testing.T) {
	e := startDelegationDaemon(t, fastConfig(), []string{"claude"})
	id := e.mustOpen(shared("look")).DelegationID
	e.stop()
	e2 := startDaemonAt(t, fastConfig(), Options{Now: e.clock.Now})
	c, _ := e2.client()
	var dl wire.Delegation
	call(t, c, wire.MethodDelegationGet, wire.DelegationRef{ID: id}, &dl)
	if dl.State != wire.DelegationPending || dl.Task != "look" {
		t.Fatalf("after restart: %+v", dl)
	}
}

// A running child whose session does not come back after the daemon's
// restart (the host restarted under it) is interrupted.
func TestDelegationChildLostAcrossRestart(t *testing.T) {
	e := startDelegationDaemon(t, fastConfig(), []string{"claude"})
	id := e.mustOpen(shared("look")).DelegationID
	res, _ := e.answer(id, true)
	<-e.spawns
	cs := testSession(res.Delegation.Child.SessionID)
	cs.HolderPID = 0
	e.register(cs)
	e.awaitState(id, wire.DelegationRunning)
	e.stop()
	e2 := startDaemonAt(t, fastConfig(), Options{Now: e.clock.Now, RunStartGrace: time.Second})
	c, _ := e2.client()
	var dl wire.Delegation
	call(t, c, wire.MethodDelegationGet, wire.DelegationRef{ID: id}, &dl)
	if dl.State != wire.DelegationRunning {
		t.Fatalf("right after the restart: %+v", dl)
	}
	e.clock.Set(e.clock.Now().Add(2 * time.Second))
	call(t, c, wire.MethodDelegationGet, wire.DelegationRef{ID: id}, &dl)
	if dl.State != wire.DelegationInterrupted {
		t.Fatalf("2 s later: %+v", dl)
	}
}

// Approving a shared request starts the child in the parent's directory
// with the harness, model, permission flags and the task as its first
// prompt. Its registering makes the request running; its first turn's end
// completes it with its last reply; later turns change nothing.
func TestDelegationSharedChildCompletes(t *testing.T) {
	e := startDelegationDaemon(t, fastConfig(), []string{"claude", "--permission-mode", "acceptEdits"})
	p := shared("Write the tests")
	p.Model, p.Permission = "opus", wire.PermissionWrite
	id := e.mustOpen(p).DelegationID
	res, err := e.answer(id, true)
	if err != nil || res.Delegation.State != wire.DelegationApproved || res.Delegation.Child.SessionID == "" {
		t.Fatalf("approve: %+v %v", res, err)
	}
	sp := <-e.spawns
	child := res.Delegation.Child.SessionID
	if sp.flag("id") != child || sp.flag("cwd") != e.cwd {
		t.Fatalf("holder args %v", sp.args)
	}
	if want := []string{"claude", "--model", "opus", "--permission-mode", "acceptEdits", "--", "Write the tests"}; !slices.Equal(sp.command(), want) {
		t.Fatalf("command %q, want %q", sp.command(), want)
	}
	cs := testSession(child)
	cs.Cwd, cs.HolderPID = e.cwd, 0
	e.register(cs)
	e.awaitState(id, wire.DelegationRunning)
	e.hook(wire.HookEventParams{Harness: wire.HarnessClaude, Event: "UserPromptSubmit", SessionID: child,
		Payload: json.RawMessage(`{"session_id":"conv-2","prompt":"Write the tests"}`)})
	e.hook(wire.HookEventParams{Harness: wire.HarnessClaude, Event: "Stop", SessionID: child,
		Payload: json.RawMessage(`{"session_id":"conv-2","last_assistant_message":"Done.\nAll 12 tests pass."}`)})
	dl := e.awaitState(id, wire.DelegationCompleted)
	if dl.Reply != "Done.\nAll 12 tests pass." || dl.EndedAt == 0 {
		t.Fatalf("completed: %+v", dl)
	}
	e.hook(wire.HookEventParams{Harness: wire.HarnessClaude, Event: "UserPromptSubmit", SessionID: child,
		Payload: json.RawMessage(`{"session_id":"conv-2","prompt":"more"}`)})
	e.hook(wire.HookEventParams{Harness: wire.HarnessClaude, Event: "Stop", SessionID: child,
		Payload: json.RawMessage(`{"session_id":"conv-2","last_assistant_message":"later"}`)})
	if dl, _ := e.get(id); dl.Reply != "Done.\nAll 12 tests pass." || dl.State != wire.DelegationCompleted {
		t.Fatalf("a later turn changed it: %+v", dl)
	}
}

// The child's session is called by the request's title (its first 40
// characters), so the list tells which request it came from.
func TestDelegationChildNamedByTitle(t *testing.T) {
	e := startDelegationDaemon(t, fastConfig(), []string{"claude"})
	p := shared("Fix it")
	p.Title = "パーサーのテストが時々落ちる原因を調べて直す。CIで3回に1回落ちていて、ローカルでは再現しない"
	child := e.approveShared(e.mustOpen(p).DelegationID, 0)
	if got, want := e.session(child).Nickname, string([]rune(p.Title)[:nicknameMax]); got != want {
		t.Fatalf("child nickname %q, want %q", got, want)
	}
}

// A child whose session ends before its first turn did: exit 0 completed,
// another code failed, hung up from the app interrupted.
func TestDelegationChildEndsEarly(t *testing.T) {
	for _, tc := range []struct {
		name   string
		end    wire.ClosedParams
		state  string
		errMsg string
	}{
		{"exit 0", wire.ClosedParams{ExitCode: 0}, wire.DelegationCompleted, ""},
		{"exit 2", wire.ClosedParams{ExitCode: 2}, wire.DelegationFailed, "exited with code 2"},
		{"hung up", wire.ClosedParams{ExitCode: 129, HungUp: true}, wire.DelegationInterrupted, "ended from the app"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := startDelegationDaemon(t, fastConfig(), []string{"claude"})
			id := e.mustOpen(shared("look")).DelegationID
			res, _ := e.answer(id, true)
			<-e.spawns
			child := res.Delegation.Child.SessionID
			cs := testSession(child)
			cs.HolderPID = 0
			h := e.register(cs)
			e.awaitState(id, wire.DelegationRunning)
			tc.end.ID = child
			h.Notify(wire.MethodHolderEnded, tc.end)
			dl := e.awaitState(id, tc.state)
			if dl.Error != tc.errMsg {
				t.Fatalf("error %q, want %q", dl.Error, tc.errMsg)
			}
		})
	}
}

// A worktree request needs the worktree folder and a git checkout; once
// approved its child is a named task from the commit the parent's HEAD was
// on when it asked, started as `stagent task run`.
func TestDelegationWorktreeChild(t *testing.T) {
	cfg := fastConfig()
	e := startDelegationDaemon(t, cfg, []string{"claude"})
	if _, err := e.open(pidAgentCLI, wire.DelegationOpenParams{Task: "t"}); errCode(err) != wire.ErrBadRequest {
		t.Fatalf("without a worktree folder: %v", err)
	}

	folder := t.TempDir()
	cfg.WorktreeFolder = folder
	e = startDelegationDaemon(t, cfg, []string{"claude"})
	if _, err := e.open(pidAgentCLI, wire.DelegationOpenParams{Task: "t"}); errCode(err) != wire.ErrBadRequest {
		t.Fatalf("outside git: %v", err)
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = e.cwd
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	git("commit", "-q", "--allow-empty", "-m", "one")
	head := git("rev-parse", "HEAD")
	id := e.mustOpen(wire.DelegationOpenParams{Task: "Fix the parser", Title: "Fix: the parser!"}).DelegationID
	git("commit", "-q", "--allow-empty", "-m", "two") // after the request
	res, err := e.answer(id, true)
	if err != nil {
		t.Fatal(err)
	}
	dl := res.Delegation
	repo, _ := filepath.EvalSymlinks(e.cwd)
	name := "fix-the-parser-" + strings.TrimPrefix(id, "dlg_")[:8]
	if dl.BaseCommit != head || dl.Repo != repo || dl.Child.Branch != name || dl.Child.Worktree != filepath.Join(folder, filepath.Base(repo), name) {
		t.Fatalf("approved %+v", dl)
	}
	sp := <-e.spawns
	var tl wire.TaskListResult
	call(t, e.app, wire.MethodTaskList, struct{}{}, &tl)
	if len(tl.Tasks) != 1 {
		t.Fatalf("tasks %+v", tl.Tasks)
	}
	tk := tl.Tasks[0]
	if tk.Kind != wire.TaskKindName || tk.Name != name || tk.Branch != name || tk.Base != "main" || tk.BaseCommit != head ||
		tk.Worktree != dl.Child.Worktree || tk.SessionID != dl.Child.SessionID ||
		tk.DelegatedBy == nil || tk.DelegatedBy.DelegationID != id || tk.DelegatedBy.SessionID != sid {
		t.Fatalf("task %+v", tk)
	}
	cmd := sp.command()
	if sp.flag("cwd") != dl.Child.Worktree || !slices.Contains(sp.args, "--task="+tk.ID) ||
		!slices.Equal(cmd[1:5], []string{"task", "run", tk.ID, "--"}) ||
		!slices.Equal(cmd[5:], []string{"claude", "--permission-mode", "manual", "--", "Fix the parser"}) {
		t.Fatalf("holder args %v", sp.args)
	}
	if got, _ := e.get(id); got.Child.TaskID != tk.ID {
		t.Fatalf("child task %q, want %s", got.Child.TaskID, tk.ID)
	}
}

// delegation.list with mine keeps the caller's own conversation's.
func TestDelegationListMine(t *testing.T) {
	e := startDelegationDaemon(t, fastConfig(), []string{"claude"})
	id := e.mustOpen(shared("look")).DelegationID
	agent, _ := e.clientAs(pidAgentCLI)
	var mine wire.DelegationListResult
	call(t, agent, wire.MethodDelegationList, wire.DelegationListParams{Mine: true}, &mine)
	if len(mine.Delegations) != 1 || mine.Delegations[0].ID != id {
		t.Fatalf("mine: %+v", mine)
	}
	other, _ := e.clientAs(pidOutsideCLI)
	call(t, other, wire.MethodDelegationList, wire.DelegationListParams{Mine: true}, &mine)
	if len(mine.Delegations) != 0 {
		t.Fatalf("mine outside sessions: %+v", mine)
	}
}

// The push of a request carries none of its words and links to it.
func TestDelegationPushHasNoContent(t *testing.T) {
	type req struct{ title, body, click string }
	reqs := make(chan req, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		title, _ := new(mime.WordDecoder).DecodeHeader(r.Header.Get("Title"))
		reqs <- req{title, string(b), r.Header.Get("Click")}
		json.NewEncoder(w).Encode(map[string]string{"id": "m1"})
	}))
	t.Cleanup(srv.Close)
	cfg := fastConfig()
	cfg.Notify.HostLabel, cfg.Notify.Lang, cfg.Notify.ClickBase = "box", wire.LangJa, "sshtermx://open"
	cfg.Notify.Ntfy = wire.NtfyConfig{Enabled: true, Server: srv.URL, Topic: "t"}
	e := startDelegationDaemon(t, cfg, []string{"claude"})
	id := e.mustOpen(wire.DelegationOpenParams{Task: "secret plan", Title: "secret title", Role: "secret role", Isolation: wire.IsolationShared}).DelegationID
	select {
	case r := <-reqs:
		if r.title != "box · agent からの頼みが届いています" || strings.Contains(r.body+r.title, "secret") || !strings.Contains(r.click, "dl="+id) {
			t.Fatalf("push %+v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no push")
	}
}
