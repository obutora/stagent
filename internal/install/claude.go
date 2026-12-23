package install

import (
	"encoding/json"
	"os"

	"github.com/obutora/stagent/internal/wire"
)

// Claude Code: stagent's hooks in ~/.claude/settings.json.

// PreToolUse and PostToolUse run only for its question tool
// (questionMatchers). SubagentStop tells that a background agent is done
// (since #2097). StopFailure ends a turn an API error stopped, which sends
// no Stop: a usage limit's among them (a limit stop, #2102). MessageDisplay
// brings the reply as it streams (package draft).
var claudeEvents = []string{"SessionStart", "SessionEnd", "UserPromptSubmit", "Stop", "StopFailure", "Notification", "PermissionRequest", "PreToolUse", "PostToolUse", "SubagentStop", "MessageDisplay"}

// claudeApprovalTimeoutSec (7 days) is the timeout of claude's
// PermissionRequest hook: the daemon holds that hook until the prompt is
// answered, with no time limit of its own.
const claudeApprovalTimeoutSec = 7 * 24 * 60 * 60

// claudeHooks: Claude Code runs the hook command through Git Bash or cmd on
// Windows, where the quoted path works.
var claudeHooks = hookFile{
	harness:  wire.HarnessClaude,
	events:   claudeEvents,
	timeouts: map[string]int{"PermissionRequest": claudeApprovalTimeoutSec},
	matchers: questionMatchers(wire.HarnessClaude),
}

type claudeIntegration struct{}

func (claudeIntegration) plan(e *env) ([]*Change, error) {
	c, err := e.addChange(e.claudeTarget())
	if c != nil {
		e.note(noteClaudeRestart, "Claude Code reads hooks when a session starts; restart running Claude sessions to activate them.")
		if e.goos == "windows" {
			e.note(noteClaudeWindowsHooks, "On Windows the hooks run stagent.exe directly (valid in Git Bash and cmd). If the binary is deleted without `stagent uninstall --level unhook`, Claude reports a non-blocking hook error until the entries are removed; `stagent doctor` lists them as orphans.")
		}
	}
	out := []*Change{c}
	if err != nil || !e.mcpServed() {
		return out, err
	}
	m, err := e.addChange(e.claudeMCPTarget())
	if m != nil {
		out = append(out, m)
	}
	return out, err
}

func (claudeIntegration) targets(e *env) []*target {
	return []*target{e.claudeTarget(), e.claudeMCPTarget()}
}

// report adds the user's Remote Control setting to the claude item. Only
// ~/.claude/settings.json is read: managed and project settings are not
// guessed, and stagent never changes the setting.
func (claudeIntegration) report(e *env) HarnessReport {
	t := e.claudeTarget()
	h, cur := e.harnessReport(wire.HarnessClaude, t)
	if cur != nil {
		if _, err := parseJSONDoc(cur); err != nil {
			h.Notes = append(h.Notes, t.path+" is not valid JSON")
		}
	}
	h.RemoteControlAtStartup = json.RawMessage("null")
	var s struct {
		RemoteControlAtStartup json.RawMessage `json:"remoteControlAtStartup"`
	}
	if b, err := os.ReadFile(e.claudeSettings()); err == nil && json.Unmarshal(b, &s) == nil {
		if v := string(s.RemoteControlAtStartup); v == "true" || v == "false" {
			h.RemoteControlAtStartup = json.RawMessage(v)
		}
	}
	return h
}

func (e *env) claudeSettings() string { return e.home(".claude", "settings.json") }

func (e *env) claudeTarget() *target {
	return e.hooksTarget(wire.HarnessClaude, e.claudeSettings(), claudeHooks)
}
