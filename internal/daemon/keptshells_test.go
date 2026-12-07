package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/wire"
)

const (
	shellA = "00000000000000a5"
	shellB = "00000000000000b5"
	shellC = "00000000000000c5"
)

// startShells starts a daemon with cfg in the boot named boot (fresh:
// in a new STAGENT_HOME).
func startShells(t *testing.T, fresh bool, boot string, cfg wire.Config, opts Options) *testEnv {
	t.Helper()
	if !stoppedServed {
		t.Skip("kept shells are kept on Linux and macOS only")
	}
	opts.BootID = bootIs(boot)
	if opts.PrepareGrace == 0 {
		opts.PrepareGrace = time.Minute
	}
	if fresh {
		return startDaemon(t, cfg, opts)
	}
	return startDaemonAt(t, cfg, opts)
}

// keptShell registers a holder of a kept shell (the login shell) in cwd
// and returns its connection.
func (e *testEnv) keptShell(id, cwd string) *rpc.Client {
	e.t.Helper()
	s := testSession(id)
	s.Harness, s.Command, s.Cwd = "", []string{"/bin/zsh", "-l"}, cwd
	h, _ := e.client()
	call(e.t, h, wire.MethodHolderRegister, s, nil)
	return h
}

func (e *testEnv) stoppedShells() []wire.StoppedShell {
	e.t.Helper()
	c, _ := e.client()
	var w wire.WatchResult
	call(e.t, c, wire.MethodWatch, wire.WatchParams{}, &w)
	if w.StoppedShells == nil {
		e.t.Fatal("watch without stopped_shells")
	}
	return w.StoppedShells
}

// settle waits until the daemon wrote agents.json after the last change.
func settle() { time.Sleep(agentsSaveDelay + 200*time.Millisecond) }

func nvimRecord(now time.Time) *wire.ProgramRecord {
	return &wire.ProgramRecord{
		Source: wire.ProgramReported, PID: 4242, Name: "nvim", StartedAt: now.Add(-time.Minute).UnixMilli(),
		Argv: []string{"nvim", "-S", "/home/u/.local/state/nvim/sessions/w.vim"}, Launch: []string{"nvim"},
		Cwd: "/home/u/code", ReportedAt: now.UnixMilli(),
	}
}

const nvimRule = `{"resume": {"trust": {"nvim": {"command": ["nvim", "-S", {"under": "/home/u/.local/state/nvim/sessions"}]}}}}`

// realSessions makes a session directory holding a session file, which a
// restore checks with symbolic links followed: the rule trusting it
// (auto: resume.auto on too) and the file.
func realSessions(t *testing.T, auto bool) (cfg wire.Config, file string) {
	t.Helper()
	dir := t.TempDir()
	file = filepath.Join(dir, "w.vim")
	if err := os.WriteFile(file, []byte(`" session`), 0o600); err != nil {
		t.Fatal(err)
	}
	rule, _ := json.Marshal(map[string]any{"command": []any{"nvim", "-S", map[string]string{"under": dir}}})
	doc := `{"resume": {"auto": ` + strconv.FormatBool(auto) + `, "trust": {"nvim": ` + string(rule) + `}}}`
	return cfgWith(t, doc), file
}

// sessionFile is rec reporting file as its session.
func sessionFile(rec *wire.ProgramRecord, file string) *wire.ProgramRecord {
	rec.Argv = []string{"nvim", "-S", file}
	return rec
}

func cfgWith(t *testing.T, doc string) wire.Config {
	t.Helper()
	c := fastConfig()
	if err := json.Unmarshal([]byte(doc), &c); err != nil {
		t.Fatal(err)
	}
	return c
}

// After a reboot every kept shell is a stopped shell in its last
// directory, with its nickname and the program it recorded, judged by the
// rules in force; a shell the user closed, a program that is not a kept
// shell and a shell whose agent is a stopped agent are not.
func TestStoppedShellsAfterReboot(t *testing.T) {
	e := startShells(t, true, "boot-1", fastConfig(), Options{})
	c, events := e.client()
	call(t, c, wire.MethodWatch, wire.WatchParams{}, nil)
	now := time.Now()

	ha := e.keptShell(shellA, "/home/u")
	ha.Notify(wire.MethodHolderResume, wire.HolderResumeParams{ID: shellA, Cwd: "/home/u/code", Reported: nvimRecord(now)})
	call(t, c, wire.MethodSessionSetNickname, wire.SessionNicknameParams{ID: shellA, Nickname: "editor"}, nil)
	hb := e.keptShell(shellB, "/home/u/b")
	hb.Notify(wire.MethodHolderEnded, wire.ClosedParams{ID: shellB, ExitCode: 0, HungUp: true})
	await(t, events, "B closed", event(wire.EventSessionEnded, func(ev wire.Event) bool { return ev.SessionID == shellB }))
	h, _ := e.client()
	htop := testSession(shellC)
	htop.Harness, htop.Command = "", []string{"htop"}
	call(t, h, wire.MethodHolderRegister, htop, nil)
	settle()
	if l := e.stoppedShells(); len(l) != 0 {
		t.Fatalf("stopped before the reboot %+v", l)
	}
	e.stop()

	e1 := startShells(t, false, "boot-2", fastConfig(), Options{})
	got := e1.stoppedShells()
	e1.stop()
	if len(got) != 1 || got[0].ID != shellA {
		t.Fatalf("stopped shells %+v, want A", got)
	}
	a := got[0]
	if a.Shell != "/bin/zsh" || a.Cwd != "/home/u/code" || a.Nickname != "editor" || a.Reason != wire.StoppedReboot || a.FoundAt == 0 {
		t.Fatalf("stopped A %+v", a)
	}
	p := a.Program
	if p == nil || p.Program != "nvim" || p.Source != wire.ProgramReported || p.Trusted || p.UntrustedReason != "no_rule" || p.Command != nil {
		t.Fatalf("program without a rule %+v", p)
	}
	e2 := startShells(t, false, "boot-2", cfgWith(t, nvimRule), Options{})
	p = e2.stoppedShells()[0].Program
	want := []string{"nvim", "-S", "/home/u/.local/state/nvim/sessions/w.vim"}
	if p == nil || !p.Trusted || p.Rule != "nvim" || !slices.Equal(p.Command, want) || p.UntrustedReason != "" {
		t.Fatalf("program with the nvim rule %+v", p)
	}
}

// A program that exited a while before the host went down is not brought
// back; one that exited just before is (it went down with the host).
func TestStoppedShellProgramThatExited(t *testing.T) {
	e := startShells(t, true, "boot-1", fastConfig(), Options{})
	now := time.Now()
	quit := nvimRecord(now)
	quit.EndedAt = now.Add(-time.Minute).UnixMilli()
	e.keptShell(shellA, "/home/u").Notify(wire.MethodHolderResume, wire.HolderResumeParams{ID: shellA, Reported: quit})
	down := nvimRecord(now)
	down.EndedAt = now.UnixMilli()
	e.keptShell(shellB, "/home/u").Notify(wire.MethodHolderResume, wire.HolderResumeParams{ID: shellB, Reported: down})
	settle()
	e.stop()
	got := startShells(t, false, "boot-2", fastConfig(), Options{}).stoppedShells()
	byID := map[string]wire.StoppedShell{}
	for _, s := range got {
		byID[s.ID] = s
	}
	if s, ok := byID[shellA]; !ok || s.Program != nil {
		t.Fatalf("shell whose program the user quit %+v", s)
	}
	if s, ok := byID[shellB]; !ok || s.Program == nil {
		t.Fatalf("shell whose program went down with the host %+v", s)
	}
}

// A restore claims the stopped shell; its program is handed out once: the
// record is marked tried before anything starts, and a second claim — after
// the first failed, or after a crash — gets the shell alone.
func TestStoppedShellProgramTriedOnce(t *testing.T) {
	cfg, file := realSessions(t, false)
	e := startShells(t, true, "boot-1", cfg, Options{})
	e.keptShell(shellA, "/home/u").Notify(wire.MethodHolderResume, wire.HolderResumeParams{ID: shellA, Cwd: t.TempDir(), Reported: sessionFile(nvimRecord(time.Now()), file)})
	settle()
	e.stop()

	e2 := startShells(t, false, "boot-2", cfg, Options{})
	c, _ := e2.client()
	const s1, s2 = "00000000000000f1", "00000000000000f2"
	var res wire.StoppedClaimResult
	call(t, c, wire.MethodStoppedClaim, wire.StoppedClaimParams{ID: shellA, SessionID: s1}, &res)
	if res.Shell == nil || res.Shell.Program == nil || len(res.Shell.Program.Command) == 0 || res.Agent != nil {
		t.Fatalf("first claim %+v", res)
	}
	call(t, c, wire.MethodStoppedUnclaim, wire.StoppedClaimParams{ID: shellA, SessionID: s1}, nil)
	if p := e2.stoppedShells()[0].Program; p == nil || !p.Tried {
		t.Fatalf("listed after the first claim %+v", p)
	}
	e2.stop()

	e3 := startShells(t, false, "boot-2", cfg, Options{})
	c, _ = e3.client()
	res = wire.StoppedClaimResult{}
	call(t, c, wire.MethodStoppedClaim, wire.StoppedClaimParams{ID: shellA, SessionID: s2}, &res)
	if res.Shell == nil || res.Shell.Program == nil || res.Shell.Program.Command != nil || !res.Shell.Program.Tried {
		t.Fatalf("claim after a try %+v", res)
	}
}

// shell_only leaves the program out without spending its try; the shell
// comes back in its directory, or the home directory when that is gone.
func TestStoppedShellClaimShellOnly(t *testing.T) {
	e := startShells(t, true, "boot-1", cfgWith(t, nvimRule), Options{})
	e.keptShell(shellA, "/home/u").Notify(wire.MethodHolderResume, wire.HolderResumeParams{ID: shellA, Cwd: filepath.Join(t.TempDir(), "gone"), Reported: nvimRecord(time.Now())})
	c1, _ := e.client()
	call(t, c1, wire.MethodSessionSetMuted, wire.SessionMutedParams{ID: shellA, Muted: true}, nil)
	settle()
	e.stop()
	e2 := startShells(t, false, "boot-2", cfgWith(t, nvimRule), Options{})
	c, events := e2.client()
	call(t, c, wire.MethodWatch, wire.WatchParams{}, nil)
	var res wire.StoppedClaimResult
	call(t, c, wire.MethodStoppedClaim, wire.StoppedClaimParams{ID: shellA, SessionID: "00000000000000f1", ShellOnly: true}, &res)
	if res.Shell == nil || res.Shell.Program == nil || res.Shell.Program.Command != nil || res.Shell.Program.Tried {
		t.Fatalf("shell-only claim %+v", res)
	}
	if res.Shell.Cwd != e2.layout.Home {
		t.Fatalf("cwd %q, want the home directory %q", res.Shell.Cwd, e2.layout.Home)
	}
	// The restored shell registering takes the stopped shell off the list.
	h, _ := e2.client()
	s := testSession("00000000000000f1")
	s.Harness, s.Command = "", []string{"/bin/zsh", "-l"}
	call(t, h, wire.MethodHolderRegister, s, nil)
	await(t, events, "A restored", func(m *wire.Msg) bool {
		var p wire.StoppedUpdatedParams
		return m.Method == wire.NotifyStoppedUpdated && json.Unmarshal(m.Params, &p) == nil && len(p.Shells) == 0
	})
	// It stays muted, as it was before the reboot.
	if !listedSession(t, c, "00000000000000f1").Muted {
		t.Fatal("restored shell not muted")
	}
}

// With resume.auto on, the daemon restores the kept shells by itself after
// a reboot — the program the rules trust in its directory, once — and
// leaves the stopped agents to the user.
func TestAutoRestoreAfterReboot(t *testing.T) {
	cfg, file := realSessions(t, true)
	e := startShells(t, true, "boot-1", cfg, Options{})
	dir := t.TempDir()
	rec := sessionFile(nvimRecord(time.Now()), file)
	rec.Cwd = dir
	e.keptShell(shellA, "/home/u").Notify(wire.MethodHolderResume, wire.HolderResumeParams{ID: shellA, Cwd: dir, Reported: rec})
	e.runAgent(agentSession(agentA, wire.HarnessClaude, "/home/u/web", 1000), "conv-a")
	settle()
	e.stop()

	var mu sync.Mutex
	var spawned [][]string
	var dirs []string
	opts := Options{
		LoginEnv: func() ([]string, error) { return []string{"SHELL=/bin/zsh", "PATH=/usr/bin:/bin"}, nil },
		SpawnHolder: func(exe string, args []string, d string, env []string, logPath string) (int, bool, error) {
			mu.Lock()
			defer mu.Unlock()
			spawned = append(spawned, args)
			dirs = append(dirs, d)
			return 0, false, nil
		},
	}
	e2 := startShells(t, false, "boot-2", cfg, opts)
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := len(spawned)
		mu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(spawned) != 1 {
		t.Fatalf("spawned %q, want the kept shell only", spawned)
	}
	args := spawned[0]
	i := slices.Index(args, "--")
	if i < 0 || !slices.Contains(args, "--cwd") || args[slices.Index(args, "--cwd")+1] != dir {
		t.Fatalf("holder args %q", args)
	}
	want := wire.KeptShellCommand("/bin/zsh", []string{"nvim", "-S", file})
	if !slices.Equal(args[i+1:], want) {
		t.Fatalf("command %q, want %q", args[i+1:], want)
	}
	if l := e2.stoppedList(); len(l) != 1 || l[0].ID != agentA {
		t.Fatalf("stopped agents %+v", l)
	}
	if l := e2.stoppedShells(); len(l) != 1 || l[0].Program == nil || !l[0].Program.Tried {
		t.Fatalf("stopped shells while restoring %+v", l)
	}
}

// A rule with a mistake is refused by config.set, naming the rule; the
// rules in force stay.
func TestConfigSetRefusesBadRule(t *testing.T) {
	e := startShells(t, true, "boot-1", fastConfig(), Options{})
	c, _ := e.client()
	err := callErr(c, wire.MethodConfigSet, wire.ConfigSetParams{Config: json.RawMessage(`{"resume": {"trust": {"x": {"cmd": ["x"]}}}}`)}, nil)
	if errCode(err) != wire.ErrBadRequest || !strings.Contains(err.Error(), "resume.trust.x") {
		t.Fatalf("bad rule: %v", err)
	}
	var res wire.ConfigResult
	call(t, c, wire.MethodConfigSet, wire.ConfigSetParams{Config: json.RawMessage(`{"resume": {"auto": true}}`)}, &res)
	if !res.Config.Resume.Auto || len(res.Config.Resume.Trust) != 0 {
		t.Fatalf("resume after the refused rule %+v", res.Config.Resume)
	}
}
