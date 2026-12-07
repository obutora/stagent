package wire

// ---------------------------------------------------------------------------
// Closing with undo (閉じたものを戻す, #2167): an app that closes a kept
// shell's tab or pane and ends the shell books the end after a grace
// instead of hanging the shell up at once. Until then the session runs on,
// listed with Session.ends_at, and the app can take the close back
// (session.end_cancel) and attach to it again where it was. At ends_at the
// daemon hangs the session up as session.signal hangup would (through its
// holder, else as session.end). A booking lives in the daemon's memory
// only: a daemon that restarts meanwhile forgets it, and the session stays.
// Both methods are refused to coding agents' process trees (ADR 0004).
// See PROTOCOL.md "Closing with undo".

const (
	// MethodSessionEndLater books (or re-books) the end of a live session
	// (EndLaterParams → EndLaterResult).
	MethodSessionEndLater = "session.end_later"
	// MethodSessionEndCancel drops a live session's booked end, if any
	// (SessionRef → {}).
	MethodSessionEndCancel = "session.end_cancel"
)

// EndLaterMaxMs is the longest grace session.end_later takes: an hour.
const EndLaterMaxMs = 60 * 60 * 1000

// EndLaterParams books session ID's end AfterMs (1 to EndLaterMaxMs) from
// now, by the host's clock.
type EndLaterParams struct {
	ID      string `json:"id"`
	AfterMs int64  `json:"after_ms"`
}

// EndLaterResult is when the session is to end (unix ms, host clock), as
// Session.ends_at says.
type EndLaterResult struct {
	EndsAt int64 `json:"ends_at"`
}
