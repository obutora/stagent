package daemon

import (
	"os"
	"time"

	"github.com/obutora/stagent/internal/transcript"
	"github.com/obutora/stagent/internal/wire"
)

// While an app watches, the daemon reads the newest tool call of each
// agent that works or waits on the user from its transcript
// (Session.last_tool), for the app's list to say what the agent is doing
// when its program reports nothing itself (OSC 7501's msg). A transcript is
// read again only once it grew; a page with no call leaves the call before
// it. Nobody watching, nothing is read.

const defaultToolInterval = 2 * time.Second

// toolRead is one transcript a round of the loop reads: the calls since
// the agent's latest prompt.
type toolRead struct {
	s             *session
	path, harness string
	size, since   int64
}

// startToolsLocked starts the last tool loop unless it runs or no app
// watches.
func (d *Daemon) startToolsLocked() {
	d.whileWatchedLocked(&d.toolsOn, d.opts.ToolInterval, d.toolsRoundLocked)
}

// toolsRoundLocked reads the transcripts once; false once no app watches
// or no session lives.
func (d *Daemon) toolsRoundLocked() bool {
	live := false
	var reads []toolRead
	if len(d.watchers) > 0 && !d.closed {
		for _, s := range d.sessions {
			if s.ended {
				continue
			}
			live = true
			if r, ok := toolReadOf(s); ok {
				reads = append(reads, r)
			}
		}
	}
	if !live {
		return false
	}
	d.mu.Unlock()
	found := make([]string, len(reads))
	for i, r := range reads {
		if line, err := transcript.LastTool(r.path, r.harness, r.since); err == nil {
			found[i] = line
		}
	}
	d.mu.Lock()
	for i, r := range reads {
		s := r.s
		// A session that ended or moved on meanwhile is left to the
		// next round.
		if d.sessions[s.s.ID] != s || s.ended || s.s.TranscriptPath != r.path {
			continue
		}
		s.toolPath, s.toolRead = r.path, r.size
		if found[i] != "" && found[i] != s.s.LastTool {
			s.s.LastTool = found[i]
			d.sessionChangedLocked(s)
		}
	}
	return true
}

// toolReadOf is the read s needs: an agent that works or waits on the
// user, whose transcript grew since it was last read.
func toolReadOf(s *session) (toolRead, bool) {
	switch s.s.State {
	case wire.StateWorking, wire.StateNeedsApproval, wire.StateWaitingInput:
	default:
		return toolRead{}, false
	}
	path := s.s.TranscriptPath
	if path == "" || s.s.Harness == "" || s.s.Harness == wire.HarnessOther {
		return toolRead{}, false
	}
	st, err := os.Stat(path)
	if err != nil || path == s.toolPath && st.Size() == s.toolRead {
		return toolRead{}, false
	}
	return toolRead{s: s, path: path, harness: s.s.Harness, size: st.Size(), since: s.promptAt}, true
}
