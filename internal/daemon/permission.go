package daemon

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"sync"

	"github.com/obutora/stagent/internal/harness"
	"github.com/obutora/stagent/internal/schedagent"
	"github.com/obutora/stagent/internal/wire"
)

// What a session's agent may do without asking (Session.Permission,
// PROTOCOL.md "What an agent may do without asking"). Two things tell: the
// flags it was started with, read here from its command line, and the mode
// it reports later (its hooks' permission_mode, Codex's turn_context),
// which counts as it follows the switches after the start. A report is the
// harness's word: hook.event is served to agents' process trees (ADR
// 0004), and no ancestry tells a harness's hook from the same command run
// by its agent, so the source goes along for the apps to say so.

// agentPermission is what is known of the permission of one agent, a
// process of harness harness.
type agentPermission struct {
	harness string
	pid     int // 0: not known (Windows; before its first hook)
	start   wire.SessionPermission
	// reported is the latest mode the agent reported (Source "": none).
	reported wire.SessionPermission
	// bypass: claude's bypassPermissions was on or is on offer.
	bypass bool
}

// claudePlan is claude's plan mode.
const claudePlan = "plan"

func startedAgent(h string, pid int, argv []string) agentPermission {
	return agentPermission{
		harness: h, pid: pid, start: schedagent.StartPermission(h, argv),
		bypass: h == wire.HarnessClaude && schedagent.OffersBypass(argv),
	}
}

// permission is what a tells now.
func (a agentPermission) permission() wire.SessionPermission {
	if a.reported.Source == "" {
		return a.start
	}
	p := a.reported
	if a.start.Scope == wire.PermissionAll && p.Scope != wire.PermissionAll {
		p.StartedWith = a.start.Mode
	}
	return p
}

// permissionLocked brings Session.Permission up to what is known of the
// agent s runs now (nil: it runs none) and reports a change.
func (s *session) permissionLocked() bool {
	var p *wire.SessionPermission
	if harness.Known(s.s.Harness) {
		p = &wire.SessionPermission{}
		if s.agent.harness == s.s.Harness {
			*p = s.agent.permission()
		}
	}
	if old := s.s.Permission; old == p || old != nil && p != nil && *old == *p {
		return false
	}
	s.s.Permission = p
	return true
}

// modeName is what a harness calls a mode; anything else in a hook is not
// shown to the user as one.
var modeName = regexp.MustCompile(`^[A-Za-z][A-Za-z_-]{0,39}$`)

// hookPermissionLocked takes what a hook of s tells about its agent: the
// process it comes from (a new one starts anew) and the mode it reports.
// The hooks of a subagent, and of an agent s's agent runs in its shell, are
// not about it.
func (d *Daemon) hookPermissionLocked(cs *connState, s *session, h, event string, pl hookPayload, turn codexTurn) bool {
	if !harness.Known(h) || isChildHook(event) || pl.AgentID != "" {
		return false
	}
	proc, found, nested := s.hookAgent(cs, h)
	if nested {
		return false
	}
	argv := proc.Argv
	if pl.Argv != nil { // Pi's title hides its arguments (hook/pi.go)
		argv = append([]string{h}, pl.Argv...)
	}
	switch {
	case s.agent.harness != h, found && s.agent.pid != proc.PID:
		s.agent = startedAgent(h, proc.PID, argv)
	case s.agent.pid == 0 && event == hookSessionStart:
		// Perhaps another process: nothing tells it is not.
		s.agent.reported = wire.SessionPermission{}
	}
	dh := daemonHarnesses[h]
	switch {
	case turn.sandbox != "":
		s.agent.reported = turn.permission()
	case dh.modes != nil && modeName.MatchString(pl.PermissionMode):
		scope := dh.modes[pl.PermissionMode]
		if h == wire.HarnessClaude {
			s.agent.bypass = s.agent.bypass || scope == wire.PermissionAll
			if pl.PermissionMode == claudePlan && s.agent.bypass {
				scope = wire.PermissionAll
			}
		}
		s.agent.reported = wire.SessionPermission{Scope: scope, Source: wire.PermissionFromHook, Mode: pl.PermissionMode}
	}
	return s.permissionLocked()
}

// hookAgent is the process of the session's agent, of harness h, that the
// hook on cs comes from: the agent nearest to s's holder on the way up from
// the hook. found is false when the ancestry does not tell (Windows, a hook
// whose parents are gone). nested: the hook is of another agent, further
// down (one the session's agent runs in its shell). Agents of one harness
// right under each other are one: a launcher and its binary, OpenCode's
// terminal UI and its server.
func (s *session) hookAgent(cs *connState, h string) (agent harness.Ancestor, found, nested bool) {
	holder := slices.IndexFunc(cs.lineage, func(a harness.Ancestor) bool { return a.PID == s.s.HolderPID })
	if holder < 0 {
		return harness.Ancestor{}, false, false
	}
	below := cs.lineage[:holder]
	top := len(below) - 1
	for top >= 0 && below[top].Harness == "" {
		top--
	}
	if top < 0 {
		return harness.Ancestor{}, false, false
	}
	bottom := top
	for bottom > 0 && below[bottom-1].Harness == below[top].Harness {
		bottom--
	}
	nested = below[top].Harness != h ||
		slices.ContainsFunc(below[:bottom], func(a harness.Ancestor) bool { return a.Harness != "" })
	return below[top], true, nested
}

// codexTurn is the policy a Codex turn ran under, from the turn_context of
// its rollout (sandbox "": none was read).
type codexTurn struct {
	sandbox, approval, reviewer string
}

// permission is what a turn under t does without asking: commands run in
// its sandbox, or without one, and only leaving the sandbox is asked for —
// except under untrusted, which asks for every command it does not know.
// When a model answers instead of the user (approvals_reviewer), or the
// sandbox is not Codex's, nothing tells.
func (t codexTurn) permission() wire.SessionPermission {
	p := wire.SessionPermission{
		Source: wire.PermissionFromTranscript,
		Mode:   "sandbox_mode=" + t.sandbox + " approval_policy=" + t.approval,
	}
	if t.reviewer != "" && t.reviewer != "user" && t.approval != "never" {
		p.Mode += " approvals_reviewer=" + t.reviewer
		if t.sandbox != "danger-full-access" {
			return p
		}
	}
	switch t.sandbox {
	case "read-only":
		p.Scope = wire.PermissionRead
	case "workspace-write":
		p.Scope = wire.PermissionWrite
	case "danger-full-access":
		p.Scope = wire.PermissionAll
	}
	if t.approval == "untrusted" && p.Scope != "" {
		p.Scope = wire.PermissionRead
	}
	return p
}

// codexTurnScan is how far a Codex session's rollout was read for its
// turn_context. Read on a hook before Daemon.mu is taken
// (readCodexTurn), under its own lock.
type codexTurnScan struct {
	mu  sync.Mutex
	cur rolloutCursor
}

// readCodexTurn reads the policy of the latest turn the rollout of a Codex
// hook's session gained since its last hook.
func (d *Daemon) readCodexTurn(p wire.HookEventParams, pl hookPayload) codexTurn {
	if p.Harness != wire.HarnessCodex || pl.AgentID != "" {
		return codexTurn{}
	}
	d.mu.Lock()
	var sc *codexTurnScan
	var recorded string
	if s := d.hookSessionLocked(p, pl); s != nil {
		sc, recorded = &s.turnScan, s.s.TranscriptPath
	}
	d.mu.Unlock()
	if sc == nil {
		return codexTurn{}
	}
	path, _ := d.sessionTranscript(wire.HarnessCodex, firstNonBlank(pl.TranscriptPath, recorded))
	if path == "" {
		return codexTurn{}
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	b, _ := sc.cur.grow(path, codexScanMax, codexScanMax)
	return lastCodexTurn(b)
}

// lastCodexTurn is the policy of the last turn_context among the rollout
// lines b.
func lastCodexTurn(b []byte) codexTurn {
	for len(b) > 0 {
		b = bytes.TrimRight(b, "\n")
		start := bytes.LastIndexByte(b, '\n') + 1
		line := b[start:]
		b = b[:start]
		if !bytes.Contains(line, []byte(`"turn_context"`)) {
			continue
		}
		var r struct {
			Type    string `json:"type"`
			Payload struct {
				// A granular policy is an object.
				Approval json.RawMessage `json:"approval_policy"`
				Reviewer string          `json:"approvals_reviewer"`
				Sandbox  struct {
					Type string `json:"type"`
				} `json:"sandbox_policy"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &r) != nil || r.Type != "turn_context" || !modeName.MatchString(r.Payload.Sandbox.Type) {
			continue
		}
		t := codexTurn{sandbox: r.Payload.Sandbox.Type, approval: "granular"}
		if a := rawString(r.Payload.Approval); modeName.MatchString(a) {
			t.approval = a
		}
		if modeName.MatchString(r.Payload.Reviewer) {
			t.reviewer = r.Payload.Reviewer
		}
		return t
	}
	return codexTurn{}
}
