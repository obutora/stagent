package daemon

import (
	"errors"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/obutora/stagent/internal/harness"
	"github.com/obutora/stagent/internal/task"
	"github.com/obutora/stagent/internal/transcript"
	"github.com/obutora/stagent/internal/wire"
)

// conversations lists stored conversations, marking those a live session
// is running.
func (d *Daemon) conversations(p wire.ConversationsListParams) (wire.ConversationsListResult, error) {
	for _, h := range p.Harness {
		if !harness.Known(h) {
			return wire.ConversationsListResult{}, wire.Errorf(wire.ErrBadRequest, "unknown harness %q", h)
		}
	}
	// Those that made suggestions are not the user's (claude's and codex's
	// are left out as every non-interactive run's; omp's look like any).
	list, err := d.index.List(p.Harness, p.Limit, d.layout.SuggestDir, task.CanonicalPath(d.layout.SuggestDir))
	if err != nil {
		return wire.ConversationsListResult{}, err
	}
	d.mu.Lock()
	live := d.liveConversationsLocked()
	for i := range list {
		if s := live[conversationKey{list[i].Harness, list[i].ID}]; s != nil {
			list[i].LiveSessionID = s.s.ID
		}
		list[i].Relay = d.relayOfConversationLocked(list[i].Harness, list[i].ID)
	}
	d.mu.Unlock()
	if list == nil {
		list = []wire.Conversation{}
	}
	return wire.ConversationsListResult{Conversations: list}, nil
}

// conversationKey names a conversation: its harness and id.
type conversationKey struct{ harness, id string }

// liveConversationsLocked are the live sessions by the conversation each
// runs.
func (d *Daemon) liveConversationsLocked() map[conversationKey]*session {
	live := map[conversationKey]*session{}
	for _, s := range d.sessions {
		if !s.ended && s.s.ConversationID != "" {
			live[conversationKey{s.s.Harness, s.s.ConversationID}] = s
		}
	}
	return live
}

// resolveTranscript finds the file and harness a transcript request names:
// a live session, a harness conversation id, or a path under a harness
// transcript directory.
func (d *Daemon) resolveTranscript(sessionID, harnessID, conversationID, path string) (string, string, error) {
	switch {
	case sessionID != "":
		d.mu.Lock()
		s := d.sessions[sessionID]
		var h, p, conv string
		if s != nil {
			h, p, conv = s.s.Harness, s.s.TranscriptPath, s.s.ConversationID
		}
		d.mu.Unlock()
		if s == nil {
			return "", "", wire.Errorf(wire.ErrNotFound, "session %s", sessionID)
		}
		p, h = d.sessionTranscript(h, p)
		if p == "" && conv != "" && harness.Known(h) {
			p, _ = d.index.Find(h, conv)
		}
		if p == "" {
			return "", "", wire.Errorf(wire.ErrNotFound, "session %s has no transcript yet", sessionID)
		}
		if !harness.Known(h) {
			return "", "", wire.Errorf(wire.ErrUnsupported, "no transcript format for harness %q", h)
		}
		return p, h, nil
	case harnessID != "" && conversationID != "":
		if !harness.Known(harnessID) {
			return "", "", wire.Errorf(wire.ErrBadRequest, "unknown harness %q", harnessID)
		}
		p, ok := d.index.Find(harnessID, conversationID)
		if !ok {
			return "", "", wire.Errorf(wire.ErrNotFound, "%s conversation %s", harnessID, conversationID)
		}
		return p, harnessID, nil
	case path != "":
		h, ok := d.roots.HarnessOf(path)
		if !ok {
			return "", "", wire.Errorf(wire.ErrBadRequest, "not a transcript path: %s", path)
		}
		return filepath.Clean(path), h, nil
	}
	return "", "", wire.Errorf(wire.ErrBadRequest, "session_id, harness+conversation_id or path required")
}

// sessionTranscript is the transcript file a session's record names (p, as
// its hooks reported it) and its harness, or "" when p is not a transcript
// of the session's harness h under the transcript roots. Any process of the
// user can report a hook, so a reported ~/.ssh key or any other file outside
// them is never read for a session. An unknown h takes the harness whose
// directory holds p.
func (d *Daemon) sessionTranscript(h, p string) (string, string) {
	if p == "" {
		return "", h
	}
	rh, ok := d.roots.HarnessOf(p)
	if !ok || (harness.Known(h) && rh != h) {
		return "", h
	}
	return filepath.Clean(p), rh
}

func (d *Daemon) transcriptGet(p wire.TranscriptGetParams) (wire.TranscriptGetResult, error) {
	path, harness, err := d.resolveTranscript(p.SessionID, p.Harness, p.ConversationID, p.Path)
	if err != nil {
		return wire.TranscriptGetResult{}, err
	}
	page, err := transcript.ReadPage(path, harness, p.Before, p.Limit)
	if errors.Is(err, fs.ErrNotExist) {
		return wire.TranscriptGetResult{}, wire.Errorf(wire.ErrNotFound, "%s", path)
	}
	if err != nil {
		return wire.TranscriptGetResult{}, err
	}
	msgs := page.Messages
	if msgs == nil {
		msgs = []wire.Message{}
	}
	return wire.TranscriptGetResult{Path: path, Harness: harness, Messages: msgs, Cursor: page.Cursor}, nil
}

// tailSub is one transcript subscription of a connection. Session
// subscriptions follow the session's current transcript (a new
// conversation in the same session switches files).
type tailSub struct {
	cs        *connState
	sessionID string
	recorded  string // session subscriptions: the record's path last seen, as reported
	path      string
	harness   string
	offset    int64
}

func (d *Daemon) transcriptSubscribe(cs *connState, p wire.TranscriptSubscribeParams) error {
	sub := &tailSub{cs: cs, sessionID: p.SessionID}
	if p.SessionID != "" {
		d.mu.Lock()
		s := d.sessions[p.SessionID]
		if s != nil {
			sub.recorded = s.s.TranscriptPath
			sub.path, sub.harness = d.sessionTranscript(s.s.Harness, s.s.TranscriptPath)
		}
		d.mu.Unlock()
		if s == nil {
			return wire.Errorf(wire.ErrNotFound, "session %s", p.SessionID)
		}
	} else {
		path, harness, err := d.resolveTranscript("", "", "", p.Path)
		if err != nil {
			return err
		}
		sub.path, sub.harness = path, harness
	}
	if sub.path != "" {
		// Start at the end: history comes from transcript.get.
		sub.offset, _ = transcript.EndOffset(sub.path)
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	for _, old := range cs.subs {
		if old.sessionID == sub.sessionID && (sub.sessionID != "" || old.path == sub.path) {
			return nil // already subscribed
		}
	}
	cs.subs = append(cs.subs, sub)
	d.tails[sub] = struct{}{}
	cs.outLocked()
	if !d.tailing {
		d.tailing = true
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			d.tailLoop()
		}()
	}
	return nil
}

func (d *Daemon) transcriptUnsubscribe(cs *connState, p wire.TranscriptSubscribeParams) {
	path := ""
	if p.Path != "" {
		path = filepath.Clean(p.Path)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	kept := cs.subs[:0]
	for _, sub := range cs.subs {
		match := (p.SessionID != "" && sub.sessionID == p.SessionID) ||
			(p.SessionID == "" && sub.sessionID == "" && sub.path == path)
		if match {
			delete(d.tails, sub)
			continue
		}
		kept = append(kept, sub)
	}
	cs.subs = kept
}

// tailLoop polls subscribed transcripts while any subscription exists and
// pushes new messages as `transcript` notifications. It exits when the
// last subscription goes away.
func (d *Daemon) tailLoop() {
	t := time.NewTicker(d.opts.TranscriptPoll)
	defer t.Stop()
	type job struct {
		sub     *tailSub
		path    string
		harness string
		offset  int64
	}
	for {
		select {
		case <-t.C:
		case <-d.shutdown:
			d.mu.Lock()
			d.tailing = false
			d.mu.Unlock()
			return
		}
		d.mu.Lock()
		if len(d.tails) == 0 {
			d.tailing = false
			d.mu.Unlock()
			return
		}
		jobs := make([]job, 0, len(d.tails))
		for sub := range d.tails {
			if sub.sessionID != "" {
				if s := d.sessions[sub.sessionID]; s != nil && s.s.TranscriptPath != sub.recorded {
					// A new conversation file in the session: read it whole.
					sub.recorded = s.s.TranscriptPath
					sub.path, sub.harness = d.sessionTranscript(s.s.Harness, s.s.TranscriptPath)
					sub.offset = 0
				}
			}
			if sub.path != "" && harness.Known(sub.harness) {
				jobs = append(jobs, job{sub, sub.path, sub.harness, sub.offset})
			}
		}
		d.mu.Unlock()

		for _, j := range jobs {
			msgs, next, err := transcript.ReadFrom(j.path, j.harness, j.offset)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				d.logf("daemon: tail %s: %v", j.path, err)
			}
			d.mu.Lock()
			if _, ok := d.tails[j.sub]; ok && j.sub.path == j.path && j.sub.offset == j.offset {
				j.sub.offset = next
				if len(msgs) > 0 {
					j.sub.cs.outLocked().push(notification(wire.NotifyTranscript, wire.TranscriptParams{
						SessionID: j.sub.sessionID, Path: j.path, Messages: msgs,
					}))
				}
			}
			d.mu.Unlock()
		}
	}
}
