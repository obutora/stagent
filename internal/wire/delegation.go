package wire

// ---------------------------------------------------------------------------
// Delegation (委譲, ADR 0030): an agent in a stagent session asks for
// another agent (the delegation's child) to take over a piece of work. The
// request (頼み) starts nothing: the daemon records it, the app shows it
// and only a person approving it there starts the child, the way
// task.create (isolation worktree) or session.spawn (shared) would. The
// daemon keeps the requests in <root>/state/delegations.json and is the
// only writer. Linux and macOS only (CapDelegation).

const (
	// Served by the daemon to a coding agent running in a stagent session
	// only (the connection's process tree leads from an agent to a live
	// session's holder_pid): record a request (DelegationOpenParams →
	// DelegationOpenResult). Any other caller gets not_in_session.
	MethodDelegationOpen = "delegation.open"
	// Served by the daemon (the bridge forwards it), refused to coding
	// agents' process trees (ADR 0004): approve or refuse a pending
	// request (DelegationAnswerParams → DelegationAnswerResult). Only the
	// first answer counts.
	MethodDelegationAnswer = "delegation.answer"
	// Served by the daemon to anyone (read only): one request (DelegationRef
	// → Delegation) and the requests (DelegationListParams →
	// DelegationListResult).
	MethodDelegationGet  = "delegation.get"
	MethodDelegationList = "delegation.list"
	// Served by the daemon (the bridge forwards it), refused to coding
	// agents' process trees (ADR 0004): drop the notice of a closed
	// request that has not gone to its parent yet (DelegationRef →
	// DelegationDisposeResult): the user read the child's result in the
	// app instead.
	MethodDelegationDispose = "delegation.dispose"

	// NotifyDelegationChanged carries a request that was added or changed
	// (DelegationChangedParams).
	NotifyDelegationChanged = "delegation.changed"
)

// CapDelegation: the daemon takes delegation requests (watch's
// delegations, delegation.changed, delegation.answer/get/list/dispose).
const CapDelegation = "delegation"

// ReasonDelegation is the notification reason of a new request, pushed
// without its words (NotifyReasons.Delegation).
const ReasonDelegation = "delegation"

// DelegationServedOn reports whether a host of goos (runtime.GOOS) takes
// delegation requests: Linux and macOS. Windows keeps a process's parent
// pid after its parent exited, so the requesting agent's session cannot be
// told (delegation.open answers unsupported there).
func DelegationServedOn(goos string) bool { return goos == "linux" || goos == "darwin" }

// Error codes of delegation.open, delegation.answer and delegation.dispose.
const (
	// ErrNotInSession: the connection does not come from a coding agent
	// running in a live stagent session.
	ErrNotInSession = "not_in_session"
	// ErrTooMany: DelegationPendingMax requests are pending on the host.
	ErrTooMany = "too_many"
	// ErrConflict: a request of the same parent conversation with the same
	// client_request_id asked for something else.
	ErrConflict = "conflict"
	// ErrPermissionEscalation: the request asks its child for more than
	// the requesting agent may do.
	ErrPermissionEscalation = "permission_escalation"
	// ErrClosed: delegation.answer on a request that is no longer pending
	// (answered already, or expired); delegation.dispose on a request
	// whose notice is not pending (none yet: the request is open; or
	// being typed, delivered, disposed).
	ErrClosed = "closed"
)

// Limits of a request.
const (
	DelegationTaskMax            = 16 << 10 // bytes
	DelegationTitleMax           = 80       // characters
	DelegationRoleMax            = 40       // characters
	DelegationClientRequestIDMax = 64       // characters of [A-Za-z0-9._-]
	// DelegationPendingMax is how many requests may be pending on a host.
	DelegationPendingMax = 5
	// DelegationReplyMax bounds Delegation.Reply (bytes, cut on a UTF-8
	// boundary).
	DelegationReplyMax = 64 << 10
)

// Isolation of the child (Delegation.Isolation).
const (
	// IsolationWorktree (the default): a named task (ADR 0010) of the
	// parent's checkout, from the commit its HEAD was on when the request
	// came.
	IsolationWorktree = "worktree"
	// IsolationShared: a session in the parent session's directory.
	IsolationShared = "shared"
)

// Delegation states. pending → approved (the child is starting) → running
// → completed | failed | interrupted; or pending → refused | expired. An
// approval whose child cannot start ends failed.
const (
	DelegationPending     = "pending"
	DelegationApproved    = "approved"
	DelegationRunning     = "running"
	DelegationCompleted   = "completed"
	DelegationFailed      = "failed"
	DelegationInterrupted = "interrupted"
	DelegationRefused     = "refused"
	DelegationExpired     = "expired"
)

// DelegationClosed reports whether state is final.
func DelegationClosed(state string) bool {
	switch state {
	case DelegationCompleted, DelegationFailed, DelegationInterrupted, DelegationRefused, DelegationExpired:
		return true
	}
	return false
}

// DelegationOpenParams is a request. Only Task is required; Harness
// defaults to the requesting agent's (required when that is not one of
// ScheduleHarnesses), Isolation to worktree, Permission to read. Title
// defaults to Task's first line, cut to DelegationTitleMax.
type DelegationOpenParams struct {
	Task            string `json:"task"`
	Title           string `json:"title,omitempty"`
	Role            string `json:"role,omitempty"`
	Harness         string `json:"harness,omitempty"`
	Model           string `json:"model,omitempty"`
	Isolation       string `json:"isolation,omitempty"`
	Permission      string `json:"permission,omitempty"`
	ClientRequestID string `json:"client_request_id,omitempty"`
}

// DelegationOpenResult: Existed, a request of the same parent conversation
// with the same client_request_id was there already; State is its state now.
type DelegationOpenResult struct {
	DelegationID string `json:"delegation_id"`
	State        string `json:"state"`
	Existed      bool   `json:"existed"`
}

// DelegationAnswerParams approves (Approve) or refuses a pending request.
// Lang (en | ja | ko | zh; "": the host's notify.lang) is the answering
// app's language, which the delegation's notice to the parent is written
// in.
type DelegationAnswerParams struct {
	ID      string `json:"id"`
	Approve bool   `json:"approve"`
	Lang    string `json:"lang,omitempty"`
}

// DelegationAnswerResult is the request as the answer left it.
type DelegationAnswerResult struct {
	Delegation Delegation `json:"delegation"`
}

// DelegationDisposeResult is the request with its notice disposed.
type DelegationDisposeResult struct {
	Delegation Delegation `json:"delegation"`
}

// DelegationRef names a request.
type DelegationRef struct {
	ID string `json:"id"`
}

// DelegationListParams: Mine keeps the requests of the caller's own parent
// conversation (the agent's session the connection comes from; nothing for
// a caller outside sessions).
type DelegationListParams struct {
	Mine bool `json:"mine,omitempty"`
}

type DelegationListResult struct {
	Delegations []Delegation `json:"delegations"`
}

// DelegationChangedParams is the delegation.changed notification.
type DelegationChangedParams struct {
	Delegation Delegation `json:"delegation"`
}

// ConversationRef names the conversation of an agent that asked: its
// session at the time, its conversation when hooks named the session's
// agent as that harness's (else the agent is known by the session only),
// and its harness. Same tells two apart.
type ConversationRef struct {
	SessionID      string `json:"session_id"`
	ConversationID string `json:"conversation_id,omitempty"`
	Harness        string `json:"harness"`
}

// Same reports whether r and o name the same conversation: of the same
// harness, the same conversation id, else (both known by their session
// only) the same session.
func (r ConversationRef) Same(o ConversationRef) bool {
	if r.Harness != o.Harness || r.ConversationID != o.ConversationID {
		return false
	}
	return r.ConversationID != "" || r.SessionID == o.SessionID
}

// DelegationParent is the agent that asked: its session and conversation
// (which the notice follows when the session changes), harness, the
// permission its command line gave it (Permission*; read without a flag)
// and the session's directory. Live tells whether the notice can reach
// the asking agent: a live session runs its harness and carries the
// conversation, or is the parent's session still running that harness;
// it is followed while the request is open or its notice waits. Title
// and Nickname are the session's when it asked.
type DelegationParent struct {
	ConversationRef
	Permission string `json:"permission"`
	Cwd        string `json:"cwd"`
	Title      string `json:"title,omitempty"`
	Nickname   string `json:"nickname,omitempty"`
	TaskID     string `json:"task_id,omitempty"`
	Live       bool   `json:"live"`
}

// DelegationChild is the agent an approval started: its session, and for
// isolation worktree its task, branch and worktree.
type DelegationChild struct {
	SessionID string `json:"session_id,omitempty"`
	TaskID    string `json:"task_id,omitempty"`
	Branch    string `json:"branch,omitempty"`
	Worktree  string `json:"worktree,omitempty"`
}

// Delegation is one request as the daemon keeps it. Task, Title and Role
// are the requesting agent's words: apps show them as text only (never as
// links). Repo and BaseCommit (isolation worktree) are the parent's
// checkout and the commit its HEAD was on when the request came; the
// child's worktree starts there. Times are unix ms. Error says why a
// request failed (one line); ExitCode is the child's when its session
// ended before its first turn did. Reply is the child's last reply
// (DelegationReplyMax at most) once its turn ended.
type Delegation struct {
	ID              string           `json:"id"`
	State           string           `json:"state"`
	Task            string           `json:"task"`
	Title           string           `json:"title"`
	Role            string           `json:"role,omitempty"`
	Harness         string           `json:"harness"`
	Model           string           `json:"model,omitempty"`
	Isolation       string           `json:"isolation"`
	Permission      string           `json:"permission"`
	ClientRequestID string           `json:"client_request_id,omitempty"`
	Repo            string           `json:"repo,omitempty"`
	BaseCommit      string           `json:"base_commit,omitempty"`
	Parent          DelegationParent `json:"parent"`
	Child           DelegationChild  `json:"child"`
	CreatedAt       int64            `json:"created_at"`
	ExpiresAt       int64            `json:"expires_at"`
	AnsweredAt      int64            `json:"answered_at,omitempty"`
	EndedAt         int64            `json:"ended_at,omitempty"`
	Lang            string           `json:"lang,omitempty"`
	Error           string           `json:"error,omitempty"`
	ExitCode        *int             `json:"exit_code,omitempty"`
	Reply           string           `json:"reply,omitempty"`

	// Notice is how the delegation's notice of the request's end went
	// (from its closing on).
	Notice *DelegationNotice `json:"notice,omitempty"`
}

// DelegationNotice is how the delegation's notice (委譲の知らせ) of a
// closed request went: the one fixed message about its end the daemon
// types into the session that carries the parent's conversation then,
// through the send gate. State is one of DelegationNotice*, At when it
// entered it (unix ms), SessionID the session it was typed into (claimed
// on).
type DelegationNotice struct {
	State     string `json:"state"`
	At        int64  `json:"at"`
	SessionID string `json:"session_id,omitempty"`
}

// Notice states. pending (waiting for the parent: idle, no menu, left
// alone; or for its conversation to be live again) → claimed (being
// typed) → delivered (session.input went through) → acknowledged (the
// parent worked after it). A claimed notice that could not be typed is
// pending again. disposed: the user dropped a pending one
// (delegation.dispose). A delivered one is never typed again.
const (
	DelegationNoticePending      = "pending"
	DelegationNoticeClaimed      = "claimed"
	DelegationNoticeDelivered    = "delivered"
	DelegationNoticeAcknowledged = "acknowledged"
	DelegationNoticeDisposed     = "disposed"
)

// DelegatedBy names the agent that asked for a session or task through
// delegation DelegationID: the parent's conversation (as
// DelegationParent's) — its session at the time of the request, and its
// conversation to find the agent again once it continues in another
// session (resumed, relayed). A delegated child that delegates in turn is
// the parent of its own children, so following session_id (or harness +
// conversation_id) back through Session.DelegatedBy walks the chain to the
// first agent.
type DelegatedBy struct {
	DelegationID string `json:"delegation_id"`
	ConversationRef
}
