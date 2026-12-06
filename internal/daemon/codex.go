package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"sync"

	"github.com/obutora/stagent/internal/transcript"
	"github.com/obutora/stagent/internal/wire"
)

// codexDaemon: Codex's approval menu is watched on the screen, and the
// originator of its conversation (session_meta) tells how it was started.
// Its subagents are tracked (codexScan); it takes no turn of its own when
// they are done.
var codexDaemon = daemonHarness{
	watchPrompt: true,
	children:    childrenTracked,
	launch: func(p wire.HookEventParams) launchKind {
		switch {
		case p.Subagent:
			return launchBatch
		case p.Originator == "":
			return launchUnknown
		case codexDesktop[p.Originator]:
			return launchIDE
		case !codexTerminal[p.Originator]:
			return launchBatch // codex_exec, codex_sdk_ts, …
		}
		// The terminal UI, typed in a terminal or run by a program
		// without one: judged like the others.
		return launchUnknown
	},
}

// Codex originators (session_meta.originator): its terminal UI (current
// and older names) and the apps that run it without a terminal.
var (
	codexTerminal = map[string]bool{"codex-tui": true, "codex_cli_rs": true}
	codexDesktop  = map[string]bool{"Codex Desktop": true, "codex_vscode": true}
)

// codexScanMax bounds a read of a rollout for its subagents: a resumed
// conversation's may be long, its subagents are recent.
const codexScanMax = 4 << 20

// rolloutCursor is how far a growing record (a Codex rollout) was read.
type rolloutCursor struct {
	path string
	off  int64
}

// grow reads the complete lines path gained since the last read, at most
// limit bytes of its end. A path new to c, or one that shrank (written
// anew), is read from back bytes before its end (0: from its end on);
// restarted tells it.
func (c *rolloutCursor) grow(path string, back, limit int64) (lines []byte, restarted bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, false
	}
	size := fi.Size()
	if restarted = c.path != path || size < c.off; restarted {
		c.path, c.off = path, max(0, size-back)
	}
	from := max(c.off, size-limit)
	if from >= size {
		return nil, restarted
	}
	b := make([]byte, size-from)
	n, err := f.ReadAt(b, from)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, restarted
	}
	end := bytes.LastIndexByte(b[:n], '\n') + 1
	c.off = from + int64(end)
	return b[:end], restarted
}

// codexScan is how far a Codex session's rollout was read for its
// agent's subagents. Read on a Stop before Daemon.mu is taken
// (readCodexChildren), under its own lock.
type codexScan struct {
	mu  sync.Mutex
	cur rolloutCursor
}

// codexChildren is what a Codex Stop's rollout tells of the agent's
// subagents since the last Stop: those that started and completed, in
// order, and those whose own rollout ended its turn.
type codexChildren struct {
	events []codexChildEvent
	done   []string
}

type codexChildEvent struct {
	id      string
	started bool
}

// readCodexChildren reads the rollout of the Codex agent of a Stop in a
// stagent session where its last Stop left off. Its SubagentStart may
// come after that Stop (#2096: 0.5 s after it), but the rollout records
// each subagent's start (SubAgentActivity started) when the spawn_agent
// call returns, and its end (completed). A subagent stopped with
// interrupt_agent sends no SubagentStop (openai/codex#38142): one whose
// own rollout, beside the parent's, ends its turn (task_complete,
// turn_aborted) is done. The session and the children it knows are looked
// up under Daemon.mu; the files are read without it, the rollout's path
// checked to be a Codex transcript (sessionTranscript).
func (d *Daemon) readCodexChildren(p wire.HookEventParams, pl hookPayload) codexChildren {
	d.mu.Lock()
	var sc *codexScan
	var recorded string
	var known []string
	if s := d.hookSessionLocked(p, pl); s != nil {
		sc, recorded, known = &s.childScan, s.s.TranscriptPath, slices.Clone(s.track.Children)
	}
	d.mu.Unlock()
	if sc == nil {
		return codexChildren{}
	}
	path, _ := d.sessionTranscript(wire.HarnessCodex, firstNonBlank(pl.TranscriptPath, recorded))
	if path == "" {
		return codexChildren{}
	}
	return sc.read(path, known)
}

// read reads what the rollout at path gained since the last read, and
// which of the children known and those started since have ended their
// own rollout's turn.
func (sc *codexScan) read(path string, known []string) codexChildren {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	b, _ := sc.cur.grow(path, codexScanMax, codexScanMax)
	var out codexChildren
	for line := range bytes.SplitSeq(b, []byte{'\n'}) {
		if c, ok := codexChildOf(line); ok {
			out.events = append(out.events, c)
		}
	}
	for _, id := range out.apply(stateTrack{Children: known}).Children {
		if st, _ := transcript.CodexTurnState(transcript.CodexThread(path, id)); st == wire.SubagentCompleted || st == wire.SubagentFailed {
			out.done = append(out.done, id)
		}
	}
	return out
}

// codexChildOf is the subagent start or end a rollout line records.
func codexChildOf(line []byte) (codexChildEvent, bool) {
	if !bytes.Contains(line, []byte(`"SubAgentActivity"`)) {
		return codexChildEvent{}, false
	}
	var r struct {
		Type    string `json:"type"`
		Payload struct {
			Type string `json:"type"`
			Item struct {
				Type          string `json:"type"`
				Kind          string `json:"kind"`
				AgentThreadID string `json:"agent_thread_id"`
			} `json:"item"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &r) != nil || r.Type != "event_msg" || r.Payload.Type != "item_completed" ||
		r.Payload.Item.Type != "SubAgentActivity" || r.Payload.Item.AgentThreadID == "" {
		return codexChildEvent{}, false
	}
	switch r.Payload.Item.Kind {
	case "started":
		return codexChildEvent{r.Payload.Item.AgentThreadID, true}, true
	case "completed":
		return codexChildEvent{r.Payload.Item.AgentThreadID, false}, true
	}
	return codexChildEvent{}, false
}

// apply brings the children t knows up to c.
func (c codexChildren) apply(t stateTrack) stateTrack {
	for _, e := range c.events {
		if e.started {
			t = t.childStarted(e.id)
		} else {
			t, _ = t.childStopped(e.id)
		}
	}
	for _, id := range c.done {
		t, _ = t.childStopped(id)
	}
	return t
}
