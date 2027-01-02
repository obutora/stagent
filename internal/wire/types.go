package wire

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
)

// ---------------------------------------------------------------------------
// Sessions

// Session states.
const (
	StateWorking       = "working"
	StateIdle          = "idle"
	StateWaitingInput  = "waiting_input"
	StateNeedsApproval = "needs_approval"
	StateExited        = "exited"
)

// Where a state came from, highest priority first (a process exit beats
// them all).
const (
	SourceProgram  = "program"  // the program's own report (OSC 7501)
	SourceHook     = "hook"     // harness hook (structured)
	SourceTerminal = "terminal" // OSC 9/99/777 notification, BEL
	SourceActivity = "activity" // output activity / quiescence
	SourceProcess  = "process"  // child process exit
)

// Harness ids. The harnesses stagent knows are listed by the harness
// registry (internal/harness); HarnessOther is any other program.
const (
	HarnessClaude      = "claude"
	HarnessCodex       = "codex"
	HarnessOmp         = "omp"
	HarnessPi          = "pi"
	HarnessCopilot     = "copilot"
	HarnessQwen        = "qwen"
	HarnessOpenCode    = "opencode"
	HarnessGrok        = "grok"
	HarnessAntigravity = "antigravity"
	HarnessOther       = "other"
)

// Session modes.
const (
	ModePassthrough = "passthrough" // runs in a local terminal; that terminal owns the size
	ModeDetached    = "detached"    // no local terminal; the app owns the size
)

// Session is one PTY session held by a `stagent run` process.
type Session struct {
	ID      string `json:"id"`
	Harness string `json:"harness"`
	// CommandHarness is the harness the session's command runs by itself
	// (harness.Command: for `stagent task run … -- <command>` the command
	// after "--"), HarnessOther for any other program. It differs from
	// Harness when hooks reassigned the session, e.g. an agent started
	// inside a kept shell.
	CommandHarness string   `json:"command_harness"`
	Command        []string `json:"command"`
	Cwd            string   `json:"cwd"`
	PID            int      `json:"pid"` // child (agent) pid
	HolderPID      int      `json:"holder_pid"`
	Mode           string   `json:"mode"`
	Attached       bool     `json:"attached"` // a session.attach client is attached (not passthrough's own terminal)
	State          string   `json:"state"`
	StateSource    string   `json:"state_source"`
	// StateSince is when the session entered its state (unix ms, host
	// clock), set by the daemon; omitted by daemons before it.
	StateSince int64  `json:"state_since,omitempty"`
	Title      string `json:"title,omitempty"` // OSC 0/2 window title
	// Foreground is the program in the session's foreground — what the
	// user is interacting with in its terminal: the shell at its prompt, or
	// the program the shell runs (nvim, vite, claude) — and ForegroundCwd
	// that program's working directory, absolute (both omitted: unknown,
	// and always on Windows). The holder follows them while the session
	// runs; Cwd stays the directory the session started in. Not Program,
	// which is what programs report about themselves (OSC 7501).
	Foreground     string `json:"foreground,omitempty"`
	ForegroundCwd  string `json:"foreground_cwd,omitempty"`
	ConversationID string `json:"conversation_id,omitempty"`
	TranscriptPath string `json:"transcript_path,omitempty"`
	LastMessage    string `json:"last_message,omitempty"` // short, single line
	// Question is the choice question the agent waits on (omitted: none),
	// set with state waiting_input by the agent's question hook (claude's
	// AskUserQuestion, Codex's request_user_input, omp's ask) and dropped with that state: answered, the turn
	// moved on, or output activity took over.
	Question *Question `json:"question,omitempty"`
	// ChildrenWorking is how many children of the agent (its background
	// subagents) still work after its turn ended (omitted: none). While
	// any does, the agent's turn is not over: state stays working
	// (state_source hook) and no turn_complete notification comes; it
	// comes when the last child is done and the agent took no turn of
	// its own for it. With state_source program it is how many child
	// records (Program.Children) work. Non-zero only with state working.
	ChildrenWorking int `json:"children_working,omitempty"`
	// Program is the records the session's programs reported (OSC 7501;
	// omitted: none). A session with one is listed among the host's agents
	// even when it runs no harness.
	Program        *ProgramStatus `json:"program,omitempty"`
	Cols           int            `json:"cols"`
	Rows           int            `json:"rows"`
	StartedAt      int64          `json:"started_at"`       // unix ms
	LastActivityAt int64          `json:"last_activity_at"` // unix ms, last PTY output
	// LastLocalInputAt is when a terminal on the host last typed anything
	// into the session, unix ms: the passthrough session's own terminal or
	// a `stagent attach` (session.input with local); 0 (omitted) until one
	// has. Terminal replies, focus and mouse reports do not count, nor does
	// the app's session.input.
	LastLocalInputAt int64 `json:"last_local_input_at,omitempty"`
	// LastInputAt is when input was last written to the program, unix ms:
	// any client's session.input or a terminal on the host; 0 (omitted)
	// until any was. Terminal replies, focus and mouse reports do not
	// count. Output activity ends a hook-derived needs_approval or
	// waiting_input only after it.
	LastInputAt int64 `json:"last_input_at,omitempty"`
	// Focused: one of those terminals last reported focus in (ESC [ I,
	// sent once the program enabled focus reporting) and not focus out
	// since. Terminals that report no focus leave it false.
	Focused bool `json:"focused,omitempty"`
	// PresenceFile is the holder's $CLAUDE_CLIENT_PRESENCE_FILE (omitted
	// when unset): while that file exists, someone is at the session.
	PresenceFile string `json:"presence_file,omitempty"`
	ExitCode     *int   `json:"exit_code,omitempty"`
	// TaskID is the task the session belongs to (omitted: none). The
	// daemon decides it: a worktree task's sessions are those whose cwd is
	// in its worktree; an in_place task's are its prepared session and the
	// ones session.spawn started with its task_id. A holder registers with
	// the task_id it was started with (`stagent run --task`).
	TaskID string `json:"task_id,omitempty"`
	// ScheduleID and RunID name the schedule run the session is (omitted:
	// none): the daemon started it (`stagent run --schedule --run`). The
	// app lists it under the schedule only, not among the kept shells or
	// the host's agents, and it belongs to no task.
	ScheduleID string `json:"schedule_id,omitempty"`
	RunID      string `json:"run_id,omitempty"`
	// Relay is the relay trace of the session's conversation (omitted:
	// none; CapRelay).
	Relay *RelayLinks `json:"relay,omitempty"`
	// Nickname is the name the user gave the session (呼び名; omitted:
	// none), set with session.set_nickname. The daemon keeps it while the
	// session lives, across its own restarts; apps show it in place of
	// any title.
	Nickname string `json:"nickname,omitempty"`
	// NicknameAuto: the daemon gave Nickname from the session's first
	// prompt (naming.auto; omitted: the user gave it, or none). Any
	// session.set_nickname clears it.
	NicknameAuto bool `json:"nickname_auto,omitempty"`
	// Muted: the user muted the session (session.set_muted; omitted: not
	// muted). The daemon raises no notification about it, neither in-app
	// nor pushed, and keeps it while the session lives, across its own
	// restarts.
	Muted bool `json:"muted,omitempty"`
	// Groups are the groups the user put the session into in an app,
	// outermost first (session.set_groups; omitted: the user never placed
	// it; empty: taken out of its groups). The daemon keeps them like the
	// nickname.
	Groups *[]SessionGroup `json:"groups,omitempty"`
	// LastTool is the newest tool call of the agent's transcript as one
	// line, the tool and its summary ("Edit src/Pricing.svelte"; omitted:
	// none yet this turn), which the daemon reads while an app watches
	// and the agent works or waits on the user. A new prompt drops it.
	LastTool string `json:"last_tool,omitempty"`
	// LimitStop is the limit stop the agent's last turn ended on (omitted:
	// none): set when the daemon finds it, dropped by the
	// next prompt. Resume is the session's booked resume at reset, or how
	// the last one went (omitted: none). See PROTOCOL.md "Resume at reset".
	LimitStop *LimitStop     `json:"limit_stop,omitempty"`
	Resume    *ResumeBooking `json:"resume,omitempty"`
	// DelegatedBy is the agent that asked for this session through a
	// delegation (ADR 0030; omitted: none). The daemon sets it on the
	// delegation's child session only; what a holder sends is ignored.
	DelegatedBy *DelegatedBy `json:"delegated_by,omitempty"`
	// EndsAt is when the session's booked end comes (unix ms, host clock;
	// omitted: none), set by session.end_later and dropped by
	// session.end_cancel: the app closed it and can still take that back.
	// Apps list it as closed until then. See PROTOCOL.md "Closing with
	// undo".
	EndsAt int64 `json:"ends_at,omitempty"`
	// Ports are the TCP ports the session's program and its descendants
	// listen on (omitted: none), which the daemon finds while an app
	// watches (PROTOCOL.md "Listening ports").
	Ports []Port `json:"ports,omitempty"`
	// Permission is what the session's agent may do without asking the
	// user. The daemon sets it on every session of a harness, empty when it
	// cannot tell; what a holder sends is ignored. Omitted for other
	// programs, and by daemons before it.
	Permission *SessionPermission `json:"permission,omitempty"`
}

// Port is a TCP port a session's process tree listens on: Host is the
// address an SSH direct-tcpip channel reaches it at — "127.0.0.1" when it
// listens on the IPv4 loopback or every IPv4 address, else "::1" when on
// the IPv6 loopback or every IPv6 address, else the one address it
// listens on.
type Port struct {
	Port int    `json:"port"`
	Host string `json:"host"`
}

// Question is a choice question an agent asked through its question tool
// (claude's AskUserQuestion, Codex's request_user_input, omp's ask), read
// from the tool's input in the hook.
type Question struct {
	// Tool is the harness's question tool, e.g. "AskUserQuestion".
	Tool      string         `json:"tool"`
	Questions []QuestionItem `json:"questions"`
}

// QuestionItem is one question of an agent's question tool call: of a
// Question (the live question, from the hook's tool input) and of an Ask
// (the transcript's question and answer rows, which add the answers).
type QuestionItem struct {
	ID       string `json:"id,omitempty"` // the agent's id for it (omp, Codex)
	Header   string `json:"header,omitempty"`
	Question string `json:"question"`        // empty on a Codex answer (by id only)
	Multi    bool   `json:"multi,omitempty"` // several options may be chosen
	// Options are the option labels, as asked (Question, and an Ask's
	// question row where the transcript records them).
	Options []string `json:"options,omitempty"`
	// Answers: the options chosen and the text typed, in order (an Ask's
	// answer row only).
	Answers []string `json:"answers,omitempty"`
}

// NewSessionID returns a random 16-hex-char id (paths.sessionIDLen).
func NewSessionID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

// ValidSessionID accepts the 16 lowercase hex chars of NewSessionID, which
// also keeps ids from escaping the directories, sockets and refs named after
// them.
func ValidSessionID(id string) bool {
	return len(id) == 16 && strings.Trim(id, "0123456789abcdef") == ""
}

// AgentArgv is the program a command runs in the end: for `stagent task
// run [flags] <id> -- <command…>` (a task's prepared session) the command
// after "--", which that one becomes, and for `stagent schedule agent
// [flags] -- <command…>` (an agent schedule's run) the agent it runs;
// argv itself otherwise.
func AgentArgv(argv []string) []string {
	if len(argv) < 4 || ProgramName(argv[0]) != "stagent" ||
		!(argv[1] == "task" && argv[2] == "run" || argv[1] == "schedule" && argv[2] == "agent") {
		return argv
	}
	for i := 3; i < len(argv); i++ {
		if argv[i] == "--" {
			return argv[i+1:]
		}
	}
	return argv
}

// ProgramName is the lower-case base name of argv0 without a Windows
// program extension.
func ProgramName(argv0 string) string {
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(argv0, `\`, "/")))
	for _, ext := range []string{".exe", ".cmd", ".bat", ".ps1"} {
		base = strings.TrimSuffix(base, ext)
	}
	return base
}

// EnvSessionID is exported to the agent process so hooks can name the PTY
// session they belong to.
const EnvSessionID = "STAGENT_SESSION_ID"

// Environment variables claude sets (stagent only reads them): the
// session's Remote Control connection, seen by its hooks, and a file whose
// existence says that a client is at the session.
const (
	EnvClaudeBridgeSessionID = "CLAUDE_CODE_BRIDGE_SESSION_ID"
	EnvClaudePresenceFile    = "CLAUDE_CLIENT_PRESENCE_FILE"
)

// ---------------------------------------------------------------------------
// Events (persisted in the event log, replayed with `since`)

// Event kinds.
const (
	EventSessionStarted    = "session_started"
	EventSessionEnded      = "session_ended"
	EventStateChanged      = "state_changed"
	EventNotification      = "notification"
	EventApprovalRequested = "approval_requested"
	EventApprovalResolved  = "approval_resolved"
)

// Event is one entry of the daemon's event log.
type Event struct {
	Seq       int64           `json:"seq"`
	Time      int64           `json:"time"` // unix ms
	SessionID string          `json:"session_id,omitempty"`
	Kind      string          `json:"kind"`
	Data      json.RawMessage `json:"data,omitempty"`
}

// SessionStartedData is Event.Data for session_started.
type SessionStartedData struct {
	Harness string   `json:"harness"`
	Command []string `json:"command"`
	Cwd     string   `json:"cwd"`
	Mode    string   `json:"mode"`
}

// SessionEndedData is Event.Data for session_ended.
type SessionEndedData struct {
	ExitCode int `json:"exit_code"`
	// HungUp: the program ended after a client's session.signal hangup
	// (the app ending a kept shell) or, on Windows, after the console of a
	// passthrough session closed; not an abnormal exit.
	HungUp bool `json:"hung_up,omitempty"`
}

// StateChangedData is Event.Data for state_changed.
type StateChangedData struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Source string `json:"source"`
}

// Notification levels.
const (
	LevelInfo = "info"
	LevelWarn = "warn"
	// LevelError: a limit window (上限の枠) used up (since 0.19.0).
	LevelError = "error"
)

// NotificationData is Event.Data for notification — what the app shows and
// what offline push channels send. Body never contains terminal output.
type NotificationData struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	Level string `json:"level"`
	// Reason: "waiting_input" | "needs_approval" | "turn_complete" |
	// "exited" | "terminal" (OSC/BEL from the program) | "test" | "digest" |
	// "schedule" (a run of a schedule: ScheduleID, RunID) | "usage_limit"
	// (a limit window: Harness, Window, ResetsAt) | "suggestion"
	// (ReasonSuggestion) | "ask" (a host question: AskID; pushed only,
	// never an event).
	Reason string `json:"reason"`
	// Count > 1 for a digest folding several notifications together.
	Count int `json:"count,omitempty"`
	// Question: a waiting_input notification about a question the agent
	// asked (Session.Question); Body is its first question, with the
	// number of questions when there are several.
	Question bool `json:"question,omitempty"`
	// SessionID is the session the notification is about; absent for a
	// digest, notify.test and approvals of no session. ntfy's sequence ID
	// and the s= of the Click link are both made from it.
	SessionID string `json:"session_id,omitempty"`
	// TaskLabel names the session's task: "#N", or a named task's name
	// ("": none). Not part of the event: pushes title the notification
	// "<label> <title>" (see notify's labelled), a digest of several never.
	TaskLabel string `json:"-"`
	// ProjectTitle is the title at notify.content project, for a
	// notification whose Title may hold more than project names (a
	// session's, a schedule's). Not part of the event.
	ProjectTitle string `json:"-"`
	// ScheduleID and RunID: a notification of reason "schedule" is about
	// that run of that schedule (RunID absent when about the schedule:
	// stopped after failures). It has no SessionID; ntfy's sequence ID
	// and the chat message it replaces are the schedule's, and the links
	// carry sc=<schedule id> and r=<run id>.
	ScheduleID string `json:"schedule_id,omitempty"`
	RunID      string `json:"run_id,omitempty"`
	// Schedules: a digest folding some schedule's notification; its links
	// carry an empty sc= (the host's schedules). Not part of the event.
	Schedules bool `json:"-"`
	// Harness, Window and ResetsAt: a notification of reason
	// "usage_limit" is about that limit window (上限の枠, a UsageWindow*
	// id or "<minutes>m") of that agent's account (ConfigDir, not part of
	// the event), the window ending at ResetsAt (unix ms). It has no
	// SessionID; ntfy's sequence ID and the chat message it replaces are
	// the window's with its reset time, and the links carry u=<harness>.
	Harness   string `json:"harness,omitempty"`
	Window    string `json:"window,omitempty"`
	ResetsAt  int64  `json:"resets_at,omitempty"`
	ConfigDir string `json:"-"`
	// ReplaceKey stands for the window of a pushed usage_limit
	// notification that does not name it (notify.content minimal): what it
	// replaces and is replaced by. Not part of the event.
	ReplaceKey string `json:"-"`
	// Usage: a digest folding some usage_limit notification; its links
	// carry an empty u= (the host's usage screen). Not part of the event.
	Usage bool `json:"-"`
	// DelegationID: a notification of reason "delegation" is about that
	// request (Delegation). It carries none of the request's words; ntfy's
	// sequence ID and the chat message it replaces are the request's, and
	// the links carry dl=<id>.
	DelegationID string `json:"delegation_id,omitempty"`
	// AskID: a push of reason "ask" says that host question AskID came
	// (fixed title and body, nothing of the question); its links carry
	// ask=<id>, and ntfy's sequence ID and the chat message are the
	// question's. Never an event.
	AskID string `json:"ask_id,omitempty"`
}

// Approval is a pending permission request reported by a harness hook. It
// is answered on the program's own screen; stagent only tracks it.
type Approval struct {
	RequestID string `json:"request_id"`
	SessionID string `json:"session_id,omitempty"`
	Harness   string `json:"harness"`
	ToolName  string `json:"tool_name,omitempty"`
	Summary   string `json:"summary"` // human readable, e.g. the command line
	CreatedAt int64  `json:"created_at"`
	// Facts are what the tool call runs or changes, and where. They may
	// hold secrets: they go to connected clients only, never into the
	// event log (Missed), a push or a log. Omitted by daemons before them.
	Facts *ApprovalFacts `json:"facts,omitempty"`
}

// ApprovalFacts are the facts of the tool call an approval is about, from
// the harness's hook and the host: none of the agent's own words about it.
// What could not be told is omitted.
type ApprovalFacts struct {
	// Cwd is the directory the call runs in, Branch the one checked out
	// there. Without a branch, NoBranch is why (NoBranch*; omitted: it
	// cannot be told).
	Cwd      string `json:"cwd,omitempty"`
	Branch   string `json:"branch,omitempty"`
	NoBranch string `json:"no_branch,omitempty"`
	// Command is the command line the call runs, as it is: line breaks,
	// control characters and all. CommandCut is how many bytes at its end
	// were left out.
	Command    string `json:"command,omitempty"`
	CommandCut int    `json:"command_cut,omitempty"`
	// Files are the files the call changes; FilesCut is how many more
	// there are. Outside: one of them is outside Cwd, past symlinks
	// (omitted: it cannot be told; never told of a command).
	Files    []ApprovalFile `json:"files,omitempty"`
	FilesCut int            `json:"files_cut,omitempty"`
	Outside  *bool          `json:"outside,omitempty"`
}

// ApprovalFile is a file a tool call changes: its absolute path as the
// call names it, and where that leads past symlinks when it is elsewhere
// (those Cwd itself is under not counted).
type ApprovalFile struct {
	Path string `json:"path"`
	Real string `json:"real,omitempty"`
}

// ApprovalFacts.NoBranch values.
const (
	NoBranchDetached = "detached" // HEAD is a commit
	NoBranchNoGit    = "no_git"   // Cwd is in no git checkout
)

// ApprovalResolvedData is Event.Data for approval_resolved.
type ApprovalResolvedData struct {
	RequestID string `json:"request_id"`
	By        string `json:"by"` // always "cancelled": answered on screen or the turn moved on
}

// UnwrappedLaunch is an agent started interactively on this host without
// a stagent session (GLOSSARY: このホストの agent に出ない起動), seen
// through its hooks. The daemon keeps these in memory only, one per
// conversation.
type UnwrappedLaunch struct {
	ConversationID string `json:"conversation_id"`
	Harness        string `json:"harness"`
	Cwd            string `json:"cwd"`
	Reason         string `json:"reason"`           // Unwrapped* below
	FirstSeenAt    int64  `json:"first_seen_at"`    // unix ms, the first hook
	LastActivityAt int64  `json:"last_activity_at"` // unix ms, the latest hook
}

// Why a launch has no stagent session (UnwrappedLaunch.Reason).
const (
	// UnwrappedOldTerminal: the shell lacks the wrapper's marker, i.e. a
	// terminal opened before the wrapper was installed (or one that does
	// not read the shell's rc files).
	UnwrappedOldTerminal = "old_terminal"
	// UnwrappedBypassed: the shell has the wrapper but it was bypassed
	// (`command claude`, a full path).
	UnwrappedBypassed = "bypassed"
	// UnwrappedIDE: an IDE extension or a desktop app (Claude Code's
	// CLAUDE_CODE_ENTRYPOINT is neither cli nor sdk-*; a Codex originator
	// other than its terminal UI and its batch runs).
	UnwrappedIDE = "ide"
	// UnwrappedSSH (Windows): started in an SSH session, where the
	// PowerShell wrapper does not wrap (not UserInteractive) and the agent
	// ends with the connection.
	UnwrappedSSH = "ssh"
	// UnwrappedNoTerminal (Windows): no wrapper's marker and no shell above
	// the harness, i.e. a program started it without a terminal.
	UnwrappedNoTerminal = "no_terminal"
)

// EnvShellWrapper is the marker the shell wrapper's rc block exports.
const EnvShellWrapper = "STAGENT_SHELL_WRAPPER"

// ---------------------------------------------------------------------------
// Transcripts

// Message is one normalized conversation entry.
type Message struct {
	Role     string `json:"role"` // user | assistant | tool | system
	Text     string `json:"text"`
	ToolName string `json:"tool_name,omitempty"`
	Time     int64  `json:"time,omitempty"` // unix ms
	// Ask is set on the rows of an agent's question to the user (Claude
	// Code's AskUserQuestion, omp's ask, Codex's request_user_input).
	Ask *Ask `json:"ask,omitempty"`
	// CallID is a tool row's tool call id, when the harness records one
	// (what `stagent follow`'s detail op is asked with).
	CallID string `json:"call_id,omitempty"`
	// Changes are the files a file-changing tool row changes, as its input
	// tells.
	Changes []FileChange `json:"changes,omitempty"`
	// Subagents are the subagents a subagent-starting tool row (Claude
	// Code's Task / Agent, Codex's spawn_agent, omp's task) started, as
	// `stagent follow` links them; absent elsewhere.
	Subagents []Subagent `json:"subagents,omitempty"`
}

// FileChange is what a file-changing tool call does to one file: the lines
// it adds and removes, as counted from the call's input.
type FileChange struct {
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
}

// States of a Subagent.
const (
	SubagentRunning   = "running"
	SubagentCompleted = "completed"
	SubagentFailed    = "failed"
)

// Subagent is one subagent a tool call started: what `stagent follow`'s
// chat view shows of it on the call's row. Its conversation is fetched
// with the detail op.
type Subagent struct {
	ID     string `json:"id"` // the harness's id of the subagent
	Name   string `json:"name,omitempty"`
	Status string `json:"status"` // SubagentRunning | SubagentCompleted | SubagentFailed
	// Started and Ended (unix ms) are when it started and when it ended
	// (completed or failed), when known.
	Started int64 `json:"started,omitempty"`
	Ended   int64 `json:"ended,omitempty"`
	// Last is the newest row of its conversation as one line.
	Last string `json:"last,omitempty"`
}

// Kinds of Ask.
const (
	// AskQuestion: the question row, a tool row whose text is the
	// questions.
	AskQuestion = "question"
	// AskAnswer: the answer row, a user row whose text is the answers, or a
	// system row when the question was closed without one (Declined).
	AskAnswer = "answer"
)

// Ask links the question row of an agent's question and its answer row.
// A question row no answer row follows is waiting for the user, as long as
// nothing else follows it either.
type Ask struct {
	ID   string `json:"id"`   // the tool call's id, shared by both rows
	Kind string `json:"kind"` // AskQuestion | AskAnswer
	// Questions in the order asked; an answer row's carry the answers.
	// Codex records the answers by question id only.
	Questions []QuestionItem `json:"questions,omitempty"`
	// Declined: the answer row of a question closed without an answer.
	// Codex's interrupted calls name no tool, so any of its function calls
	// the user interrupted gets one: a reader shows it only under the
	// question row of its ID.
	Declined bool `json:"declined,omitempty"`
}

// Conversation is one stored conversation of a harness (conversations.list).
type Conversation struct {
	Harness       string `json:"harness"`
	ID            string `json:"id"`
	Cwd           string `json:"cwd"`
	Title         string `json:"title"`
	UpdatedAt     int64  `json:"updated_at"` // unix ms (file mtime)
	Path          string `json:"path"`
	LiveSessionID string `json:"live_session_id,omitempty"`
	// Relay is the conversation's relay trace (omitted: none; CapRelay).
	Relay *RelayLinks `json:"relay,omitempty"`
}

// ---------------------------------------------------------------------------
// Configuration (config.json, config.get / config.set)

// Config is the daemon configuration. Zero values mean "default".
type Config struct {
	Notify    NotifyConfig    `json:"notify"`
	Retention RetentionConfig `json:"retention"`
	// IdleAfterMs: quiet time after which output activity counts as idle.
	IdleAfterMs int `json:"idle_after_ms"`
	// DisableHandoff makes `stagent run --handoff=auto` (the shell
	// wrappers) end the program with its terminal unless STAGENT_HANDOFF
	// says otherwise.
	DisableHandoff bool `json:"disable_handoff"`
	// DisableShellBrowser leaves BROWSER of new kept shells as it is,
	// instead of pointing it at `stagent open` (since 0.32.0).
	DisableShellBrowser bool `json:"disable_shell_browser"`
	// Repos holds settings per source checkout (元のチェックアウト), keyed
	// by its canonical path (task.Canonical).
	Repos map[string]RepoConfig `json:"repos,omitempty"`
	// WorktreeFolder is the worktree folder (worktree の置き場): an
	// absolute, clean path under which task worktrees go,
	// <folder>/<checkout name>/<name or number-slug>. Unset: issue and PR
	// tasks go next to their checkout, named tasks cannot be made.
	WorktreeFolder string `json:"worktree_folder,omitempty"`
	// WorktreeWatch are the watch folders (見るフォルダ): absolute, clean
	// paths (config.set expands a leading ~) whose direct subdirectories
	// that are worktrees lead worktree.list to their repositories.
	WorktreeWatch []string `json:"worktree_watch,omitempty"`
	// WorktreeRepos are the source checkouts worktree.list found
	// (canonical, sorted); the bridge rewrites them when that changes, a
	// checkout that is gone dropped.
	WorktreeRepos []string `json:"worktree_repos,omitempty"`
	// Usage configures how the limit windows (上限の枠) are measured.
	Usage UsageConfig `json:"usage"`
	// AskBlocked: the host questions (`stagent ask`) are turned off for
	// this host; ask.open is refused. The app sets it (このホストからの
	// 質問を止める); coding agents cannot (config.set is refused to them).
	AskBlocked bool `json:"ask_blocked"`
	// Resume decides how kept shells come back after the host restarts
	// (再開の規則; ResumeConfig).
	Resume ResumeConfig `json:"resume"`
	// Naming decides whether sessions get a nickname from their first
	// prompt (NamingConfig).
	Naming NamingConfig `json:"naming"`
}

// NamingConfig is config.json's naming: Auto (default true) gives a
// session with no nickname one from its agent's first prompt, its first
// line clipped to 40 characters (Session.nickname_auto). A nickname the
// user gave is never replaced.
type NamingConfig struct {
	Auto *bool `json:"auto,omitempty"`
}

// UsageConfig configures the measuring of the limit windows.
type UsageConfig struct {
	// PrivateAPI: also call the harness's undocumented usage API (非公開
	// API) for its limit windows (default off for both).
	PrivateAPI UsagePrivateAPI `json:"private_api"`
}

// UsagePrivateAPI says which harnesses' private API is called.
type UsagePrivateAPI struct {
	Claude bool `json:"claude"`
	Codex  bool `json:"codex"`
}

// On reports whether the private API is on for harness h.
func (p UsagePrivateAPI) On(h string) bool {
	switch h {
	case HarnessClaude:
		return p.Claude
	case HarnessCodex:
		return p.Codex
	}
	return false
}

// RepoConfig is one source checkout's settings.
type RepoConfig struct {
	// WorktreeInclude: git pathspec globs (`:(glob)`, from the checkout's
	// root) of gitignored files a new task worktree gets a copy of, on top
	// of the checkout's .worktreeinclude (コピーするファイル).
	WorktreeInclude []string `json:"worktree_include,omitempty"`
}

// NotifyConfig configures offline push channels.
type NotifyConfig struct {
	Ntfy    NtfyConfig    `json:"ntfy"`
	Webhook WebhookConfig `json:"webhook"`
	Chat    ChatConfig    `json:"chat"`
	// DebounceMs: minimum stable time of a state before it notifies.
	DebounceMs int `json:"debounce_ms"`
	// DigestWindowMs: notifications within this window fold into one digest.
	DigestWindowMs int `json:"digest_window_ms"`
	// CommandAfterS: a shell command (OSC 133 C … D) that ran this many
	// seconds or longer notifies when it ends, like a program's done or
	// error (since 0.32.0). 0 means the default, 60; negative never.
	CommandAfterS int `json:"command_after_s"`
	// HostLabel prefixes the title of every push so the user can tell the
	// hosts apart; empty means the host name (no default is filled in).
	HostLabel string `json:"host_label"`
	// ClickBase is the link an ntfy push opens when tapped (ntfy's Click),
	// with h=<host_id> and, for one session, s=<session id> added to its
	// query; empty means no link. The app sets it; stagent knows no app
	// scheme.
	ClickBase string `json:"click_base"`
	// ClickPage is the open page (開くページ) the chat destination and the
	// generic webhook link to: an https URL, h=<host_id> and, for one
	// session, s=<session id> go into its fragment; empty means no link.
	ClickPage string `json:"click_page"`
	// Reasons selects what is pushed; in-app notification events are not
	// affected. Missing keys take the defaults (WithDefaults).
	Reasons NotifyReasons `json:"reasons"`
	// Lang is the language of the fixed phrases and digest titles that
	// stagent writes: en | ja | ko | zh (default en). Reasons stay as they
	// are.
	Lang string `json:"lang"`
	// SkipWhenClaudeAppNotifies: no pushes for a session whose latest hook
	// ran with CLAUDE_CODE_BRIDGE_SESSION_ID (the claude is connected to
	// Remote Control, so the Claude app notifies too).
	SkipWhenClaudeAppNotifies bool `json:"skip_when_claude_app_notifies"`
	// Content is how much of a notification a push carries: Content*
	// (default full). In-app notification events are not affected.
	Content string `json:"content"`
}

// Values of notify.content.
const (
	// ContentMinimal: the title "SSH Term" and a fixed phrase.
	ContentMinimal = "minimal"
	// ContentProject: the title names the host, the agent and the project's
	// folder; a fixed phrase. No nickname, task or schedule name, tool name
	// or question.
	ContentProject = "project"
	// ContentFull: all of it, a nickname taken from the first prompt
	// included.
	ContentFull = "full"
)

// ValidContent reports whether v is a notify.content value ("" =
// default).
func ValidContent(v string) bool {
	switch v {
	case "", ContentMinimal, ContentProject, ContentFull:
		return true
	}
	return false
}

// NotifyReasons selects the notification reasons that are pushed. A nil
// bool or an empty Exited means the default.
type NotifyReasons struct {
	NeedsApproval *bool `json:"needs_approval,omitempty"` // default true
	WaitingInput  *bool `json:"waiting_input,omitempty"`  // default true
	TurnComplete  *bool `json:"turn_complete,omitempty"`  // default true
	// Exited: off | error (only abnormal exits: a code other than 0 or a
	// lost session; default) | all.
	Exited   string `json:"exited,omitempty"`
	Terminal *bool  `json:"terminal,omitempty"` // default false
	// Schedule: the runs of schedules (default true), each as its
	// Schedule.Notify says.
	Schedule *bool `json:"schedule,omitempty"`
	// UsageLimit: a limit window (上限の枠) passing 80% and 100%, and
	// resetting after 100% (default true).
	UsageLimit *bool `json:"usage_limit,omitempty"`
	// Delegation: a coding agent's delegation request arriving (default
	// true; ReasonDelegation).
	Delegation *bool `json:"delegation,omitempty"`
	// Failed: a turn_complete at level warn, a program that reported an
	// error (default: as TurnComplete).
	Failed *bool `json:"failed,omitempty"`
	// Ask: the push that a host question came (default true). The app
	// turns it off while the phone takes no questions (ホストからの質問を受ける).
	Ask *bool `json:"ask,omitempty"`
}

// NotifyReasons.Exited values.
const (
	ExitedOff   = "off"
	ExitedError = "error"
	ExitedAll   = "all"
)

// Languages of notify.lang.
const (
	LangEn = "en"
	LangJa = "ja"
	LangKo = "ko"
	LangZh = "zh"
)

// ValidLang reports whether lang is a notify.lang value ("" = default).
func ValidLang(lang string) bool {
	switch lang {
	case "", LangEn, LangJa, LangKo, LangZh:
		return true
	}
	return false
}

// ValidExited reports whether v is a notify.reasons.exited value ("" =
// default).
func ValidExited(v string) bool {
	switch v {
	case "", ExitedOff, ExitedError, ExitedAll:
		return true
	}
	return false
}

// NtfyConfig is an ntfy.sh (or self-hosted ntfy) topic.
type NtfyConfig struct {
	Enabled bool   `json:"enabled"`
	Server  string `json:"server"` // default https://ntfy.sh
	Topic   string `json:"topic"`
	Token   string `json:"token,omitempty"`
}

// WebhookConfig posts NotificationData JSON to a URL.
type WebhookConfig struct {
	Enabled bool              `json:"enabled"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
}

// ChatConfig sends to a chat service in its own message format (chat
// destination). URL names the service and is a secret: Discord
// (https://discord.com/api/webhooks/<id>/<token>, also discordapp.com, or
// discord://<id>/<token>), Slack Incoming Webhooks
// (https://hooks.slack.com/services/<a>/<b>/<c> or slack://<a>/<b>/<c>) or
// Telegram (tgram://<bot token>/<chat id>).
type ChatConfig struct {
	Enabled bool   `json:"enabled"`
	URL     string `json:"url"`
}

// Push channel names (keys of NotifyStatus.LastError, notify.test's
// channels).
const (
	ChannelNtfy    = "ntfy"
	ChannelWebhook = "webhook"
	ChannelChat    = "chat"
)

// NotifyFailure is the last failed push to one channel. Error never
// contains the ntfy topic, the webhook URL or the chat URL; for the chat
// destination it is the status line followed by the service's short
// reason (`404 Not Found: Unknown Webhook (10015)`).
type NotifyFailure struct {
	At     int64  `json:"at"`               // unix ms
	Status int    `json:"status,omitempty"` // HTTP status; 0 for a transport error
	Error  string `json:"error"`
	Kind   string `json:"kind,omitempty"` // Failure*, the chat destination only
}

// Kinds of a failed push to the chat destination (NotifyFailure.Kind). A
// client shows Error for a kind it does not know.
const (
	FailureRevoked     = "revoked"      // the service disabled the destination (webhook deleted, bot token revoked)
	FailureUnreachable = "unreachable"  // the destination cannot be reached (bot blocked, channel gone or archived)
	FailureRateLimited = "rate_limited" // 429
	FailureRejected    = "rejected"     // any other 4xx: the message stagent built was refused
	FailureServer      = "server"       // 5xx
	FailureNetwork     = "network"      // no status line: the request did not get an answer
)

// RetentionConfig bounds on-disk data.
type RetentionConfig struct {
	EventsDays         int `json:"events_days"`
	EventsMax          int `json:"events_max"`
	ScrollbackDays     int `json:"scrollback_days"`
	ScrollbackTotalMiB int `json:"scrollback_total_mib"`
	// ScrollbackSessionMiB caps one session (segments of 1 MiB).
	ScrollbackSessionMiB int `json:"scrollback_session_mib"`
}

// WithDefaults fills zero fields with the documented defaults.
func (c Config) WithDefaults() Config {
	if c.IdleAfterMs <= 0 {
		c.IdleAfterMs = 3000
	}
	if c.Notify.Ntfy.Server == "" {
		c.Notify.Ntfy.Server = "https://ntfy.sh"
	}
	if c.Notify.DebounceMs <= 0 {
		c.Notify.DebounceMs = 2000
	}
	if c.Notify.DigestWindowMs <= 0 {
		c.Notify.DigestWindowMs = 5000
	}
	if c.Notify.CommandAfterS == 0 {
		c.Notify.CommandAfterS = 60
	}
	if c.Notify.Lang == "" {
		c.Notify.Lang = LangEn
	}
	if c.Notify.Content == "" {
		c.Notify.Content = ContentFull
	}
	nr := &c.Notify.Reasons
	for _, f := range []struct {
		p   **bool
		def bool
	}{{&nr.NeedsApproval, true}, {&nr.WaitingInput, true}, {&nr.TurnComplete, true}, {&nr.Terminal, false}} {
		if *f.p == nil {
			v := f.def
			*f.p = &v
		}
	}
	if nr.Schedule == nil {
		nr.Schedule = new(true)
	}
	if nr.UsageLimit == nil {
		nr.UsageLimit = new(true)
	}
	if nr.Delegation == nil {
		nr.Delegation = new(true)
	}
	if nr.Ask == nil {
		nr.Ask = new(true)
	}
	if nr.Exited == "" {
		nr.Exited = ExitedError
	}
	if nr.Failed == nil {
		nr.Failed = new(*nr.TurnComplete)
	}
	if c.Naming.Auto == nil {
		c.Naming.Auto = new(true)
	}
	r := &c.Retention
	if r.EventsDays <= 0 {
		r.EventsDays = 7
	}
	if r.EventsMax <= 0 {
		r.EventsMax = 10000
	}
	if r.ScrollbackDays <= 0 {
		r.ScrollbackDays = 3
	}
	if r.ScrollbackTotalMiB <= 0 {
		r.ScrollbackTotalMiB = 512
	}
	if r.ScrollbackSessionMiB <= 0 {
		r.ScrollbackSessionMiB = 8
	}
	return c
}

// SessionGroup is one group around a session: its id, the same on every
// host the group has sessions on, the name the user gave it (omitted: none),
// the number an app calls it by when it has no name and its color, a word
// the apps agree on ("red"; omitted in session.set_groups: the one the
// daemon has for the group stays).
type SessionGroup struct {
	ID     string `json:"id"`
	Name   string `json:"name,omitempty"`
	Number uint32 `json:"number,omitempty"`
	Color  string `json:"color,omitempty"`
}
