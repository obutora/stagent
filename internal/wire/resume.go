package wire

// ---------------------------------------------------------------------------
// Resume at reset (リセットで続ける, #2102): an agent whose turn stopped on a
// limit window (Session.limit_stop) can be booked to get a short "continue"
// prompt once the window resets. The daemon keeps the booking
// (Session.resume) and types the prompt itself at its time, only while the
// agent is idle with no menu on its screen and nobody went on meanwhile
// (the send gate, shared with the daemon's other messages to an agent).
// Only the user books: both methods are refused to coding agents' process
// trees (ADR 0004). See PROTOCOL.md "Resume at reset".

const (
	// MethodSessionResumeAt books (or re-books) the resume of a limit
	// stopped session (ResumeAtParams → ResumeBooking).
	MethodSessionResumeAt = "session.resume_at"
	// MethodSessionResumeCancel drops a session's booking, or the result
	// of the last one (SessionRef → {}).
	MethodSessionResumeCancel = "session.resume_cancel"
)

// ReasonResume is the NotificationData.Reason of a booked resume that could
// not be sent.
const ReasonResume = "resume"

// LimitStop is a limit stop (上限で止まった): the agent's last turn was
// refused by a limit window of its account, and only that window's reset
// lets it go on.
type LimitStop struct {
	// Window is the window to wait for (UsageWindow*; of several that ran
	// out, the one that resets last); "" while it is not known yet (omp and
	// Antigravity CLI tell it only through the account's windows, which the
	// daemon measures again).
	Window string `json:"window,omitempty"`
	// Label names the quota group of a scoped window (Antigravity's
	// "Claude and GPT models"), as UsageLimitWindow.Label.
	Label string `json:"label,omitempty"`
	// ResetsAt is when Window resets (unix ms); 0 while not known.
	ResetsAt int64 `json:"resets_at,omitempty"`
	// At is when the daemon found the stop (unix ms).
	At int64 `json:"at"`
}

// States of a ResumeBooking.
const (
	ResumeBooked = "booked" // waiting for At
	ResumeSent   = "sent"   // the prompt was typed into the agent
	ResumeFailed = "failed" // not sent; Reason says why
)

// Why a message the daemon types into an agent on its own was not sent
// (ResumeBooking.Reason; the send gate's reasons).
const (
	// SendBusy: the agent was not idle (working, or waiting on an
	// approval or a question).
	SendBusy = "busy"
	// SendMenuOpen: a menu was on the agent's screen (claude's limit menu
	// /rate-limit-options included).
	SendMenuOpen = "menu_open"
	// SendNewerInput: someone went on first — a prompt was submitted after
	// the stop (claude continuing by itself included), or input was typed
	// into the session after the booking.
	SendNewerInput = "newer_input"
	// SendEnded: the session ended before the message could be sent.
	SendEnded = "ended"
	// SendFailed: the session's holder could not be reached or failed,
	// or the daemon stopped while sending (it never sends twice).
	SendFailed = "send_failed"
)

// ResumeBooking is a session's booked resume, or how the last one went.
type ResumeBooking struct {
	State string `json:"state"` // Resume*
	// At is when the prompt is (was to be) sent (unix ms).
	At int64 `json:"at"`
	// BookedAt is when it was booked (unix ms).
	BookedAt int64 `json:"booked_at"`
	// DoneAt is when it was sent or failed (unix ms).
	DoneAt int64 `json:"done_at,omitempty"`
	// Reason is why it failed (Send*).
	Reason string `json:"reason,omitempty"`
}

// ResumeAtParams books session ID's resume at At (unix ms; 0 or absent:
// the reset of its limit stop and a margin).
type ResumeAtParams struct {
	ID string `json:"id"`
	At int64  `json:"at,omitempty"`
}
