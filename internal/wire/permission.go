package wire

// SessionPermission is what the session's agent may do without asking the
// user, as far as stagent can tell (PROTOCOL.md "What an agent may do
// without asking"). The zero value is "cannot tell", which an app must not
// show as safe.
type SessionPermission struct {
	// Scope is PermissionRead, PermissionWrite or PermissionAll; omitted
	// when it cannot be told.
	Scope string `json:"scope,omitempty"`
	// Source is what told Mode (Permission*From*; omitted: nothing did).
	Source string `json:"source,omitempty"`
	// Mode is what Scope was read from, in the harness's own words: the
	// flag it was started with ("--yolo", "--permission-mode plan"), or
	// the mode it reported ("bypassPermissions"). Omitted for
	// PermissionFromHarness.
	Mode string `json:"mode,omitempty"`
	// StartedWith is the flag that started the agent with PermissionAll
	// when it has reported a lower Scope, or none that can be told, since
	// (omitted otherwise).
	StartedWith string `json:"started_with,omitempty"`
}

// SessionPermission.Source values. Only PermissionFromArgv and
// PermissionFromHarness are stagent's own reading; the other two are what
// the harness reported, which any command the agent runs can report too
// (ADR 0004: hook.event is served to agents' process trees).
const (
	// PermissionFromArgv: the agent's command line. A mode switched to
	// after the start is not seen.
	PermissionFromArgv = "argv"
	// PermissionFromHook: permission_mode of the agent's latest hook.
	PermissionFromHook = "hook"
	// PermissionFromTranscript: the latest turn_context of the Codex
	// conversation's record.
	PermissionFromTranscript = "transcript"
	// PermissionFromHarness: the harness has no permission system (Pi).
	PermissionFromHarness = "harness"
)
