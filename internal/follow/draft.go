package follow

import (
	"os"
	"slices"
	"strings"
	"time"

	"github.com/obutora/stagent/internal/draft"
	"github.com/obutora/stagent/internal/transcript"
	"github.com/obutora/stagent/internal/wire"
)

const (
	// draftInterval is how often the reply being written is looked at.
	draftInterval = 100 * time.Millisecond
	// draftStall: a draft not written to for this long was left behind (the
	// turn was cut short); it shows again if it goes on.
	draftStall = time.Minute
	// draftSettle is how long a complete draft waits for its record
	// (OpenCode's is read with a command of its own).
	draftSettle = 10 * time.Second
	// draftCarry: a record read this long before its draft was first seen
	// can still be that draft's.
	draftCarry = 2 * time.Second
	// maxDraftRows bounds the rows kept while no new draft comes (a harness
	// that streams none).
	maxDraftRows = 64
)

// draftFrame is the reply being written: with reset, text replaces it
// ("" when there is none), otherwise text is appended.
type draftFrame struct {
	T     string `json:"t"`
	Key   string `json:"key"`
	Reset bool   `json:"reset"`
	Text  string `json:"text"`
}

// draftRow is an assistant row of the transcript and when it was read.
type draftRow struct {
	text string
	at   time.Time
}

// drafting is the reply being written in the followed conversation.
type drafting struct {
	path string // "" when there is none to look at
	mod  time.Time
	size int64
	d    draft.Draft
	rows []draftRow // those that may hold d's text
	sent string     // what the app shows
}

// changed looks at the file and reads it when it was written since.
func (dr *drafting) changed(now time.Time) bool {
	if dr.path == "" {
		return false
	}
	info, err := os.Stat(dr.path)
	if err != nil {
		gone := dr.d.ID != ""
		dr.d, dr.mod, dr.size = draft.Draft{}, time.Time{}, 0
		return gone
	}
	if info.ModTime().Equal(dr.mod) && info.Size() == dr.size {
		return false
	}
	d, err := draft.Read(dr.path)
	if err != nil {
		return false // replaced meanwhile: the next look reads it
	}
	if d.ID != dr.d.ID {
		// The rows of the messages before it are not its own.
		kept := dr.rows[:0]
		for _, r := range dr.rows {
			if now.Sub(r.at) <= draftCarry {
				kept = append(kept, r)
			}
		}
		dr.rows = kept
	}
	dr.d, dr.mod, dr.size = d, info.ModTime(), info.Size()
	return true
}

// recorded takes the assistant rows of msgs: what they hold is no longer
// being written. A user row ends nothing: the answer to the agent's
// question, or a prompt queued amid a turn, comes while the draft of the
// reply before it is still there.
func (dr *drafting) recorded(msgs []wire.Message, now time.Time) {
	for _, m := range msgs {
		if m.Role == transcript.RoleAssistant {
			dr.rows = append(dr.rows, draftRow{strings.TrimSpace(m.Text), now})
		}
	}
	if n := len(dr.rows) - maxDraftRows; n > 0 {
		dr.rows = slices.Delete(dr.rows, 0, n)
	}
}

// sincePrompt is the part of msgs after the last prompt: the rows a draft
// found at the start may already be in.
func sincePrompt(msgs []wire.Message) []wire.Message {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == transcript.RoleUser && msgs[i].Ask == nil {
			return msgs[i+1:]
		}
	}
	return msgs
}

// text is the part of the draft no row holds yet.
func (dr *drafting) text(now time.Time) string {
	limit := draftStall
	if dr.d.Final {
		limit = draftSettle
	}
	if now.Sub(dr.mod) > limit {
		return ""
	}
	rest := strings.TrimSpace(dr.d.Text)
	for _, r := range dr.rows {
		if strings.HasPrefix(r.text, rest) {
			return "" // the draft lags behind its record
		}
		if after, ok := strings.CutPrefix(rest, r.text); ok {
			rest = strings.TrimSpace(after)
		} else if cut, ok := strings.CutSuffix(r.text, "…"); ok && strings.HasPrefix(rest, cut) {
			return "" // a row clipped to the longest text shown
		}
	}
	return rest
}

// lookDraft sends the reply being written when its file changed, after the
// records written before it: a message's record can only be read together
// with or after its draft.
func (f *follower) lookDraft() error {
	if f.cur.subs == nil || !f.cur.draft.changed(time.Now()) {
		return nil
	}
	return f.tail()
}

// sendDraft brings the app's draft up to date.
func (f *follower) sendDraft() error {
	dr := &f.cur.draft
	now := time.Now()
	dr.changed(now)
	text := dr.text(now)
	if text == dr.sent {
		return nil
	}
	frame := draftFrame{T: frameDraft, Key: f.cur.key, Reset: true, Text: text}
	if after, ok := strings.CutPrefix(text, dr.sent); ok && dr.sent != "" {
		frame.Reset, frame.Text = false, after
	}
	dr.sent = text
	return f.out.Encode(frame)
}
