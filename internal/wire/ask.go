package wire

import (
	"crypto/rand"
	"encoding/hex"
)

// ---------------------------------------------------------------------------
// Host questions (ホストからの質問): `stagent ask` asks the phone a choice
// question for a script on the host. The question goes from the caller to
// the daemon over local IPC and from the daemon to the app over the
// bridge only, never into the terminal's output, the event log or a push:
// a push says that a question came, nothing of it. Only the choices the
// caller gave come back. Linux and macOS only (CapAsk).

const (
	// MethodAskOpen (`stagent ask` → daemon, local IPC only) asks a
	// question (AskOpenParams) and is answered once it closes
	// (AskOpenResult); refused to coding agents' process trees.
	MethodAskOpen = "ask.open"
	// MethodAskList (app → daemon) returns the question open now
	// (AskListResult).
	MethodAskList = "ask.list"
	// MethodAskAnswer (app → daemon) answers the open question
	// (AskAnswerParams → {}).
	MethodAskAnswer = "ask.answer"

	// NotifyAskOpened (daemon → app) carries a question now open (Ask), to
	// the watches that take questions (WatchParams.Ask).
	NotifyAskOpened = "ask.opened"
	// NotifyAskClosed (daemon → app) says a question closed (AskClosed).
	NotifyAskClosed = "ask.closed"
)

// CapAsk: the bridge serves the host questions (ask.list, ask.answer,
// ask.opened, ask.closed); an app takes them with WatchParams.Ask.
const CapAsk = "ask"

// AsksServedOn reports whether a host of goos (runtime.GOOS) serves host
// questions: Linux and macOS, where the daemon can tell a coding agent's
// process tree (ADR 0004).
func AsksServedOn(goos string) bool { return goos == "linux" || goos == "darwin" }

// ErrNoAnswerer: ask.open found nobody who would see the question — no
// app watching for questions in the foreground, questions not pushed.
const ErrNoAnswerer = "no_answerer"

// ReasonAsk is the reason of a host question's push (NotificationData.AskID).
const ReasonAsk = "ask"

// The limits of a question; ask.open refuses one past them (bad_request).
const (
	AskPromptMax  = 500 // characters (code points) of the prompt
	AskChoiceMax  = 40  // characters of one choice
	AskChoicesMin = 2
	AskChoicesMax = 6
	AskTimeoutMax = 24 * 60 * 60 * 1000 // ms
	AskTimeoutDef = 10 * 60 * 1000      // ms, `stagent ask`'s default
	AskCommandMax = 200                 // characters of AskFrom.Command (cut, not refused)
	AskCwdMax     = 300                 // characters of AskFrom.Cwd (cut, not refused)
	AskWaitingMax = 8                   // questions waiting behind the open one
)

// Why a question closed (AskOpenResult.Reason, AskClosed.Reason).
const (
	AskReasonAnswered  = "answered"  // an app picked a choice
	AskReasonDismissed = "dismissed" // an app closed it without a choice
	AskReasonExpired   = "expired"   // its timeout passed
	AskReasonGone      = "gone"      // the caller went away (Ctrl-C, its script ended)
	AskReasonRefused   = "refused"   // this host's questions were turned off meanwhile
)

// AskFrom is who asks: the command that ran `stagent ask` and its working
// directory, as the caller reports them (shown, never trusted), and the
// stagent session it runs in ($STAGENT_SESSION_ID), which the daemon keeps
// only while that session is live on it: the app shows the question over
// that session's terminal, and over no other.
type AskFrom struct {
	Command   string `json:"command"`
	Cwd       string `json:"cwd"`
	SessionID string `json:"session_id,omitempty"`
}

// AskOpenParams is ask.open.
type AskOpenParams struct {
	Prompt    string   `json:"prompt"`
	Choices   []string `json:"choices"`
	TimeoutMs int64    `json:"timeout_ms"`
	From      AskFrom  `json:"from"`
}

// AskOpenResult is how a question ended: Choice (one of the choices) when
// an app picked it, else Reason (dismissed, expired or gone).
type AskOpenResult struct {
	Choice string `json:"choice,omitempty"`
	Reason string `json:"reason"`
}

// HostAsk is an open host question as the app gets it.
type HostAsk struct {
	ID        string   `json:"id"`
	Prompt    string   `json:"prompt"`
	Choices   []string `json:"choices"`
	From      AskFrom  `json:"from"`
	OpenedAt  int64    `json:"opened_at"`
	ExpiresAt int64    `json:"expires_at"`
}

// AskListResult is ask.list: the open question (at most one).
type AskListResult struct {
	Asks []HostAsk `json:"asks"`
}

// AskAnswerParams is ask.answer: Choice, or Dismissed.
type AskAnswerParams struct {
	ID        string `json:"id"`
	Choice    string `json:"choice,omitempty"`
	Dismissed bool   `json:"dismissed,omitempty"`
}

// AskClosed is ask.closed.
type AskClosed struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// AskRef names a question.
type AskRef struct {
	ID string `json:"id"`
}

// NewAskID returns a question id: 32 lowercase hex characters (128 random
// bits), so an id cannot be guessed to answer a question it was not shown.
func NewAskID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

// ValidAskID reports whether id has NewAskID's form.
func ValidAskID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for i := range len(id) {
		c := id[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
