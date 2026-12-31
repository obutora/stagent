package daemon

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/obutora/stagent/internal/harness"
	"github.com/obutora/stagent/internal/ptable"
	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/wire"
)

// permEnv is a daemon whose hook connections come from process hookPID of
// a made-up process table, with a watching app.
type permEnv struct {
	*testEnv
	app *rpc.Client

	mu    sync.Mutex
	procs map[int]permProc
	peer  int
}

type permProc struct {
	parent int
	argv   []string
}

// The process every hook of the tests connects from.
const permHookPID = 900

func startPermDaemon(t *testing.T) *permEnv {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("no process ancestry on Windows")
	}
	e := &permEnv{procs: map[int]permProc{}}
	table := harness.Table{
		Process: func(pid int) (ptable.Proc, bool) {
			e.mu.Lock()
			defer e.mu.Unlock()
			p, ok := e.procs[pid]
			if !ok {
				return ptable.Proc{}, false
			}
			return ptable.Proc{PID: pid, PPID: p.parent, Name: p.argv[0]}, true
		},
		Argv: func(pid int) ([]string, error) {
			e.mu.Lock()
			defer e.mu.Unlock()
			p, ok := e.procs[pid]
			if !ok {
				return nil, errors.New("gone")
			}
			return p.argv, nil
		},
	}
	e.testEnv = startDaemon(t, fastConfig(), Options{
		Lineage: &harness.Lineage{
			PeerPID: func(net.Conn) (int, error) { return permHookPID, nil },
			Table:   table,
		},
	})
	e.app, _ = e.client()
	return e
}

// tree sets the processes from the session's holder (pid 11) down to the
// hook, each the parent of the next; the pids count from first on.
func (e *permEnv) tree(first int, argvs ...[]string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.procs = map[int]permProc{11: {parent: 1, argv: []string{"stagent"}}}
	parent := 11
	for i, argv := range argvs {
		e.procs[first+i] = permProc{parent: parent, argv: argv}
		parent = first + i
	}
	e.procs[permHookPID] = permProc{parent: parent, argv: []string{"stagent", "hook"}}
}

func (e *permEnv) register(s wire.Session) *rpc.Client {
	e.t.Helper()
	c, _ := e.client()
	call(e.t, c, wire.MethodHolderRegister, s, nil)
	return c
}

func (e *permEnv) hook(h string, payload map[string]any) {
	e.t.Helper()
	b, _ := json.Marshal(payload)
	_, reply := e.hookAsync(wire.HookEventParams{Harness: h, SessionID: sid, Payload: b})
	answered(e.t, reply, "hook")
}

// permission is the session's as an app that connects now sees it.
func (e *permEnv) permission() *wire.SessionPermission {
	e.t.Helper()
	var w wire.WatchResult
	call(e.t, e.app, wire.MethodWatch, wire.WatchParams{}, &w)
	if len(w.Sessions) != 1 {
		e.t.Fatalf("%d sessions", len(w.Sessions))
	}
	return w.Sessions[0].Permission
}

func (e *permEnv) want(when string, want wire.SessionPermission) {
	e.t.Helper()
	if got := e.permission(); got == nil || *got != want {
		e.t.Fatalf("%s: permission %+v, want %+v", when, got, want)
	}
}

func hookMode(event, mode string) map[string]any {
	return map[string]any{"hook_event_name": event, "session_id": "conv-1", "permission_mode": mode}
}

var bypassFlag = wire.SessionPermission{Scope: "all", Source: "argv", Mode: "--dangerously-skip-permissions"}

// claude's Shift+Tab into bypassPermissions and out of it shows with its
// next hook, pushed to the watching apps; hooks without a mode change
// nothing, and a session nothing tells about is one that cannot be told,
// never read.
func TestClaudePermissionFollowsHooks(t *testing.T) {
	e := startPermDaemon(t)
	e.tree(20, []string{"claude"})
	e.register(testSession(sid))
	e.want("registered without a flag", wire.SessionPermission{})

	watcher, events := e.client()
	call(t, watcher, wire.MethodWatch, wire.WatchParams{}, nil)
	pushed := func(scope string) func(*wire.Msg) bool {
		return func(m *wire.Msg) bool {
			var s wire.Session
			json.Unmarshal(m.Params, &s)
			return m.Method == wire.NotifySessionUpdated && s.Permission != nil && s.Permission.Scope == scope
		}
	}
	e.hook(wire.HarnessClaude, hookMode("UserPromptSubmit", "bypassPermissions"))
	await(t, events, "bypass pushed", pushed("all"))
	e.want("entered", wire.SessionPermission{Scope: "all", Source: "hook", Mode: "bypassPermissions"})
	e.hook(wire.HarnessClaude, map[string]any{"hook_event_name": "Notification", "session_id": "conv-1", "notification_type": "idle_prompt"})
	e.want("a hook without a mode", wire.SessionPermission{Scope: "all", Source: "hook", Mode: "bypassPermissions"})
	e.hook(wire.HarnessClaude, hookMode("Stop", "default"))
	await(t, events, "default pushed", pushed("read"))
	e.want("left", wire.SessionPermission{Scope: "read", Source: "hook", Mode: "default"})
	e.hook(wire.HarnessClaude, hookMode("Stop", "acceptEdits"))
	e.want("acceptEdits", wire.SessionPermission{Scope: "write", Source: "hook", Mode: "acceptEdits"})
	// Its classifier decides what runs: nothing stagent can tell.
	e.hook(wire.HarnessClaude, hookMode("Stop", "auto"))
	e.want("auto", wire.SessionPermission{Source: "hook", Mode: "auto"})
	// Planning runs commands without asking once bypass was on.
	e.hook(wire.HarnessClaude, hookMode("Stop", "plan"))
	e.want("plan after bypass", wire.SessionPermission{Scope: "all", Source: "hook", Mode: "plan"})
	// Not a mode's name: any command can send a hook.
	e.hook(wire.HarnessClaude, hookMode("Stop", "safe\u202e\n✅"))
	e.want("not a mode", wire.SessionPermission{Scope: "all", Source: "hook", Mode: "plan"})
}

// Planning alone is no more than unknown: stagent cannot tell whether a
// setting put bypass on offer.
func TestClaudePlanWithoutBypassIsNotTold(t *testing.T) {
	e := startPermDaemon(t)
	e.tree(20, []string{"claude"})
	e.register(testSession(sid))
	e.hook(wire.HarnessClaude, hookMode("Stop", "plan"))
	e.want("plan", wire.SessionPermission{Source: "hook", Mode: "plan"})
}

// An agent started with everything shows so from the start. When its hooks
// report less the mark goes, but how it started stays: a hook can come
// from any command the agent runs.
func TestStartFlagStaysKnownWhenHooksReportLess(t *testing.T) {
	e := startPermDaemon(t)
	argv := []string{"claude", "--dangerously-skip-permissions"}
	e.tree(20, argv)
	s := testSession(sid)
	s.Command = argv
	// What a holder claims is not taken.
	s.Permission = &wire.SessionPermission{Scope: "read"}
	e.register(s)
	e.want("registered", bypassFlag)
	e.hook(wire.HarnessClaude, map[string]any{"hook_event_name": "SessionStart", "session_id": "conv-1", "source": "startup"})
	e.want("SessionStart has no mode", bypassFlag)
	left := wire.SessionPermission{Scope: "read", Source: "hook", Mode: "default", StartedWith: "--dangerously-skip-permissions"}
	e.hook(wire.HarnessClaude, hookMode("UserPromptSubmit", "default"))
	e.want("left", left)
	e.register(s)
	e.want("the holder came back", left)
}

// In a kept shell the agent's command line is read from the process its
// hooks come from; the next agent there starts anew, and the shell itself
// has no permission.
func TestPermissionOfAgentInKeptShell(t *testing.T) {
	e := startPermDaemon(t)
	s := testSession(sid)
	s.Harness, s.Command = wire.HarnessOther, []string{"zsh"}
	e.register(s)
	if p := e.permission(); p != nil {
		t.Fatalf("a shell has permission %+v", p)
	}
	start := map[string]any{"hook_event_name": "SessionStart", "session_id": "conv-1"}
	e.tree(20, []string{"zsh"}, []string{"claude", "--dangerously-skip-permissions"}, []string{"sh"})
	e.hook(wire.HarnessClaude, start)
	e.want("first claude", bypassFlag)
	e.hook(wire.HarnessClaude, hookMode("Stop", "bypassPermissions"))

	e.tree(30, []string{"zsh"}, []string{"claude"}, []string{"sh"})
	e.hook(wire.HarnessClaude, start)
	e.want("second claude", wire.SessionPermission{})
}

// The agents the session's agent runs — `claude -p` in its shell, its
// subagents — do not speak for it.
func TestNestedAgentsDoNotSetPermission(t *testing.T) {
	e := startPermDaemon(t)
	e.tree(20, []string{"claude"})
	e.register(testSession(sid))
	def := wire.SessionPermission{Scope: "read", Source: "hook", Mode: "default"}
	e.hook(wire.HarnessClaude, hookMode("UserPromptSubmit", "default"))
	e.want("the agent", def)

	sub := hookMode("PreToolUse", "bypassPermissions")
	sub["agent_id"] = "a1"
	e.hook(wire.HarnessClaude, sub)
	e.want("a subagent's hook", def)

	e.tree(20, []string{"claude"}, []string{"zsh"}, []string{"claude", "-p", "--dangerously-skip-permissions"})
	e.hook(wire.HarnessClaude, hookMode("UserPromptSubmit", "bypassPermissions"))
	e.want("a nested claude's hook", def)
}

// A launcher that runs its binary under the same name is one agent.
func TestPermissionOfLaunchedAgent(t *testing.T) {
	e := startPermDaemon(t)
	e.tree(20, []string{"codex", "--yolo"}, []string{"codex", "--yolo"}, []string{"sh"})
	s := testSession(sid)
	s.Harness, s.Command = wire.HarnessOther, []string{"zsh"}
	e.register(s)
	e.hook(wire.HarnessCodex, map[string]any{"hook_event_name": "SessionStart", "session_id": "conv-1"})
	e.want("codex", wire.SessionPermission{Scope: "all", Source: "argv", Mode: "--yolo"})
}

// Codex's hooks call never asking bypassPermissions, whatever the sandbox:
// they tell nothing. The turn_context of its rollout does.
func TestCodexPermissionFromTurnContext(t *testing.T) {
	e := startPermDaemon(t)
	e.tree(20, []string{"codex"})
	s := testSession(sid)
	s.Harness, s.Command = wire.HarnessCodex, []string{"codex"}
	e.register(s)
	e.hook(wire.HarnessCodex, hookMode("UserPromptSubmit", "bypassPermissions"))
	e.want("hook only", wire.SessionPermission{})

	dir := filepath.Join(e.layout.Home, ".codex", "sessions", "2026", "12", "30")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	rollout := filepath.Join(dir, "rollout-2026-12-30T00-00-00-conv-1.jsonl")
	turn := func(sandbox, approval, reviewer string) {
		f, err := os.OpenFile(rollout, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		b, _ := json.Marshal(map[string]any{"type": "turn_context", "payload": map[string]any{
			"approval_policy": approval, "approvals_reviewer": reviewer, "sandbox_policy": map[string]any{"type": sandbox},
		}})
		f.Write(append(b, '\n'))
		p := hookMode("Stop", "bypassPermissions")
		p["transcript_path"] = rollout
		e.hook(wire.HarnessCodex, p)
	}
	for _, c := range []struct{ sandbox, approval, reviewer, scope string }{
		{"workspace-write", "never", "user", "write"},
		{"danger-full-access", "on-request", "user", "all"},
		{"danger-full-access", "untrusted", "user", "read"},
		{"read-only", "on-request", "user", "read"},
		// A model answers its requests to leave the sandbox.
		{"workspace-write", "on-request", "auto_review", ""},
		{"external-sandbox", "never", "user", ""},
	} {
		turn(c.sandbox, c.approval, c.reviewer)
		got := e.permission()
		if got == nil || got.Scope != c.scope || got.Source != "transcript" ||
			!strings.Contains(got.Mode, "sandbox_mode="+c.sandbox) || !strings.Contains(got.Mode, "approval_policy="+c.approval) {
			t.Errorf("%+v: %+v", c, got)
		}
	}
}

// The other harnesses' hooks: each one's own names of its modes.
func TestPermissionModesByHarness(t *testing.T) {
	for _, c := range []struct{ harness, mode, scope string }{
		{wire.HarnessOmp, "yolo", "all"},
		{wire.HarnessOmp, "write", "write"},
		{wire.HarnessOmp, "always-ask-cached", "read"},
		{wire.HarnessQwen, "yolo", "all"},
		{wire.HarnessQwen, "auto_edit", "write"},
		{wire.HarnessQwen, "default", "read"},
		{wire.HarnessGrok, "bypassPermissions", "all"},
		{wire.HarnessGrok, "auto", ""},
	} {
		t.Run(c.harness+" "+c.mode, func(t *testing.T) {
			e := startPermDaemon(t)
			e.tree(20, []string{c.harness})
			s := testSession(sid)
			s.Harness, s.Command = c.harness, []string{c.harness}
			e.register(s)
			e.hook(c.harness, hookMode("UserPromptSubmit", c.mode))
			e.want("hook", wire.SessionPermission{Scope: c.scope, Source: "hook", Mode: c.mode})
		})
	}
	// A harness whose hooks tell no mode.
	e := startPermDaemon(t)
	e.tree(20, []string{"copilot"})
	s := testSession(sid)
	s.Harness, s.Command = wire.HarnessCopilot, []string{"copilot"}
	e.register(s)
	e.hook(wire.HarnessCopilot, hookMode("UserPromptSubmit", "default"))
	e.want("copilot", wire.SessionPermission{})
}

// Pi asks nothing. Its process title hides its arguments, so its
// extension's are read.
func TestPiPermission(t *testing.T) {
	e := startPermDaemon(t)
	e.tree(20, []string{"zsh"}, []string{"pi"})
	s := testSession(sid)
	s.Harness, s.Command = wire.HarnessOther, []string{"zsh"}
	e.register(s)
	start := map[string]any{"hook_event_name": "SessionStart", "session_id": "conv-1", "argv": []string{}}
	e.hook(wire.HarnessPi, start)
	e.want("pi", wire.SessionPermission{Scope: "all", Source: "harness"})
	e.tree(30, []string{"zsh"}, []string{"pi"})
	start["argv"] = []string{"--tools", "read"}
	e.hook(wire.HarnessPi, start)
	e.want("pi --tools", wire.SessionPermission{Source: "argv", Mode: "--tools"})
}
