package hook

import (
	"encoding/json"
	"time"

	"github.com/obutora/stagent/internal/draft"
	"github.com/obutora/stagent/internal/harness"
	"github.com/obutora/stagent/internal/paths"
	"github.com/obutora/stagent/internal/wire"
)

// eventMessageDisplay comes while the agent's reply streams (Claude Code,
// Qwen Code). It is kept as the conversation's draft and never reaches the
// daemon: it changes nothing the daemon tracks, and Claude Code waits for
// the hook before it shows the lines.
const eventMessageDisplay = "MessageDisplay"

// draftEnds are the events after which no reply is being written. The end
// of a turn (false) leaves the text, now complete, to its record: Claude
// Code writes that after its Stop hook. The others (true) remove it.
var draftEnds = map[string]bool{
	"Stop": false, "StopFailure": false, "StopCancelled": false,
	"UserPromptSubmit": true, "SessionEnd": true,
}

type draftPayload struct {
	TranscriptPath string `json:"transcript_path"`
	// AgentID: the hook is a subagent's, whose text is not the
	// conversation's.
	AgentID   string `json:"agent_id"`
	MessageID string `json:"message_id"`
	// Claude Code: the lines completed since the batch before.
	Index int    `json:"index"`
	Delta string `json:"delta"`
	Final bool   `json:"final"`
	// Qwen Code: the whole text so far.
	DisplayedText *string `json:"displayed_text"`
	IsFinal       bool    `json:"is_final"`
}

// keepDraft follows the reply being written through event: MessageDisplay
// brings its text, draftEnds end it.
func keepDraft(l *paths.Layout, harnessID, event string, payload []byte) {
	remove, ends := draftEnds[event]
	if event != eventMessageDisplay && !ends || !harness.Known(harnessID) {
		return
	}
	var pl draftPayload
	if json.Unmarshal(payload, &pl) != nil || pl.TranscriptPath == "" || pl.AgentID != "" {
		return
	}
	path := draft.Path(l.Drafts, harnessID, pl.TranscriptPath)
	if event == "UserPromptSubmit" && harnessID == wire.HarnessOpenCode {
		// OpenCode's plugin queues its hooks behind reads of the session and
		// writes the draft itself: this may come after the next reply.
		return
	}
	if remove {
		draft.Remove(path, time.Now())
		return
	}
	last, err := draft.Read(path)
	if ends {
		if err == nil && !last.Final {
			last.Final = true
			draft.Write(path, last)
		}
		return
	}
	d := draft.Draft{ID: pl.MessageID}
	same := err == nil && last.ID == pl.MessageID
	if pl.DisplayedText != nil {
		// Qwen Code's last call may overtake the one before it.
		if same && (last.Final || len(last.Text) > len(*pl.DisplayedText)) {
			return
		}
		d.Text, d.Final = *pl.DisplayedText, pl.IsFinal
	} else {
		// Claude Code waits for each batch's hook, so they come in order;
		// one whose start was missed is not shown from its middle.
		if pl.Index > 0 && !same {
			return
		}
		if pl.Index > 0 {
			d.Text = last.Text
		}
		d.Text, d.Final = d.Text+pl.Delta, pl.Final
	}
	draft.Write(path, d)
}
