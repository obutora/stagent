package wire

// Timeline (巻き戻し, #1971): when a session's output was written, the
// turns of its agent, and putting the work tree back to the state it had
// before a turn. See PROTOCOL.md "Timeline". Every OS (CapTimeline).

const (
	// session.timeline (since 0.41.0) tells the times, sizes and turns of
	// a session's retained output (SessionRef → TimelineResult).
	MethodSessionTimeline = "session.timeline"
	// session.restore_preview and session.restore (since 0.41.0;
	// RestoreParams → RestorePreview, RestoreResult): the dry run of
	// putting a recorded state of the session's work tree back, and doing
	// it; refused to coding agents' process trees.
	MethodSessionRestorePreview = "session.restore_preview"
	MethodSessionRestore        = "session.restore"
)

// CapTimeline: the daemon serves session.timeline, session.restore_preview
// and session.restore.
const CapTimeline = "timeline"

// ErrChanged: session.restore: the work tree is no longer as its preview
// showed it.
const ErrChanged = "changed"

type TimelineResult struct {
	// First and End bound the retained output, as ScrollbackResult's.
	First int64 `json:"first"`
	End   int64 `json:"end"`
	// Points and Sizes are empty for a session of a holder before 0.41.0.
	Points   []TimelinePoint   `json:"points"`
	Sizes    []TimelineSize    `json:"sizes"`
	Turns    []TimelineTurn    `json:"turns"`
	Restores []TimelineRestore `json:"restores"`
}

// TimelinePoint says the output from Offset on was written At (unix ms).
type TimelinePoint struct {
	Offset int64 `json:"offset"`
	At     int64 `json:"at"`
}

// TimelineSize is the terminal's size from Offset on.
type TimelineSize struct {
	Offset int64 `json:"offset"`
	Cols   int   `json:"cols"`
	Rows   int   `json:"rows"`
}

// TimelineTurn is a turn of the session's agent: from working to idle.
// StartOffset may lie before TimelineResult.First.
type TimelineTurn struct {
	// Turn numbers the session's turns from 1.
	Turn        int    `json:"turn"`
	StartOffset int64  `json:"start_offset"`
	EndOffset   *int64 `json:"end_offset,omitempty"` // omitted: it goes on
	StartedAt   int64  `json:"started_at"`
	EndedAt     *int64 `json:"ended_at,omitempty"`
	// Restorable: the work tree's state before the turn is recorded.
	Restorable bool `json:"restorable,omitempty"`
}

// TimelineRestore is a restore done in the session, which can be taken
// back (RestoreParams.Restore).
type TimelineRestore struct {
	Restore int   `json:"restore"` // numbers the session's restores from 1
	At      int64 `json:"at"`
	// Turn is the turn whose start was restored, Undoes the restore taken
	// back: one of them.
	Turn   int `json:"turn,omitempty"`
	Undoes int `json:"undoes,omitempty"`
	// Worktree is the root of the work tree it was done in.
	Worktree string `json:"worktree"`
}

// RestoreParams names a recorded state: the one before Turn, or the one
// Restore replaced.
type RestoreParams struct {
	ID      string `json:"id"`
	Turn    int    `json:"turn,omitempty"`
	Restore int    `json:"restore,omitempty"`
	// Token is the preview's (session.restore only).
	Token string `json:"token,omitempty"`
}

// RestoreListMax bounds each list of a RestorePreview.
const RestoreListMax = 1000

type RestorePreview struct {
	// Worktree is the root of the work tree; the paths are below it.
	Worktree string        `json:"worktree"`
	Files    []RestoreFile `json:"files"`
	Total    int           `json:"total"` // files, past RestoreListMax too
	// Inexact are those of the files that come back with other bytes than
	// they had: git converts line endings and runs filters.
	Inexact []string `json:"inexact"`
	// Left are the files that differ and stay as they are.
	Left []RestoreSkip `json:"left"`
	// Blocked are the files that keep the restore from being done.
	Blocked []RestoreSkip `json:"blocked"`
	// Token goes with session.restore, which does what this preview shows
	// or nothing.
	Token string `json:"token"`
}

type RestoreFile struct {
	Path   string `json:"path"`
	Change string `json:"change"` // modify | create | delete
}

type RestoreSkip struct {
	Path string `json:"path"`
	Why  string `json:"why"` // submodule | ignored | hidden | in_the_way | other_repository
}

type RestoreResult struct {
	// Restore takes this restore back (RestoreParams.Restore); 0 when
	// nothing differed and nothing was done.
	Restore int `json:"restore"`
	Total   int `json:"total"` // files changed
}
