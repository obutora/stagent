package daemon

import (
	"bytes"
	"cmp"
	"io"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/obutora/stagent/internal/notify"
	"github.com/obutora/stagent/internal/wire"
)

// The delegation's notice (委譲の知らせ, ADR 0030). A request that closes
// — its child completed, failed or was interrupted, or it was refused or
// expired — gets one notice: a fixed message about its end, typed into
// the session that carries the parent's conversation now (resolved again
// each time: a resume or a relay moves it) as a chat message. It goes
// through the send gate (sendgate.go), and besides only once that agent
// rested noticeRest and nobody typed into its session for noticeQuiet:
// never into a turn that runs. The notices waiting for the same session
// when it may take one go as one message. Their state
// (wire.DelegationNotice) is kept on the request in delegations.json:
// pending → claimed (being typed) → delivered → acknowledged (the parent
// worked after it). A claim that could not be typed is pending again; one
// the daemon stopped amid is delivered when the transcript it went into
// shows its mark after the claim, else pending. A notice whose parent is
// not live (the app shows the child's result) waits for its conversation
// to be live again, until the user drops it (delegation.dispose) or the
// request is forgotten.

const (
	// noticeReplyMax bounds one child's reply in a notice, noticeMax a
	// notice message (bytes): a request whose reply does not fit goes
	// without it, one that does not fit at all with the next message.
	noticeReplyMax = 4 << 10
	noticeMax      = 16 << 10
	// noticeRetry is how long a notice a session's holder did not type (a
	// menu on the screen, no answer) waits before it is tried there again.
	noticeRetry = 30 * time.Second
	// noticeScanChunk is how much of a transcript is read at a time for a
	// notice's mark.
	noticeScanChunk = 64 << 10
)

// noticeMark is where a notice being typed shows in the transcript of the
// session it goes to: the file and its size at the claim.
type noticeMark struct {
	Path   string `json:"path"`
	Offset int64  `json:"offset"`
}

// noticeSend is one notice message being typed into a session: the
// requests it tells of, claimed at at (unix ms).
type noticeSend struct {
	session string
	ids     []string
	at      int64
	text    string
}

// parentSessionLocked is the live session that carries the asking agent's
// conversation c now (session.carries); nil when none lives.
func (d *Daemon) parentSessionLocked(c wire.ConversationRef) *session {
	for _, s := range d.sessions {
		if !s.ended && s.carries(c) {
			return s
		}
	}
	return nil
}

// noticeGate is the send gate of a notice decided now for s: nothing came
// after it; it waits for s to rest and be left alone.
func noticeGate(s *session) sendGate {
	return sendGate{promptSince: s.promptAt, inputSince: s.s.LastInputAt, rest: noticeRest, quiet: noticeQuiet}
}

// noticesLocked looks at the notices that wait: those whose parent's
// session may take a message now are typed into it, one message for each
// session; the timer is set for the first that waits for time to go by.
// A session's change or a notice typed calls it again.
func (d *Daemon) noticesLocked() {
	if d.closed {
		return
	}
	now := d.opts.Now()
	typing := map[string]bool{}
	for _, r := range d.delegations {
		if r.Notice != nil && r.Notice.State == wire.DelegationNoticeClaimed {
			typing[r.Notice.SessionID] = true
		}
	}
	var wake time.Time
	at := func(t time.Time) {
		if wake.IsZero() || t.Before(wake) {
			wake = t
		}
	}
	var targets []*session
	waiting := map[*session][]*delegationRec{}
	for _, r := range d.delegations {
		if r.Notice == nil || r.Notice.State != wire.DelegationNoticePending {
			continue
		}
		s := d.parentSessionLocked(r.Parent.ConversationRef)
		if live := s != nil; live != r.Parent.Live {
			r.Parent.Live = live
			d.delegationChangedLocked(r)
		}
		switch {
		case s == nil || typing[s.s.ID]:
		case s.s.ID == r.retrySession && now.Before(r.retryAt):
			at(r.retryAt)
		default:
			if waiting[s] == nil {
				targets = append(targets, s)
			}
			waiting[s] = append(waiting[s], r)
		}
	}
	var sends []noticeSend
	for _, s := range targets {
		g := noticeGate(s)
		if d.sendBlockLocked(s, g) != "" {
			// A busy agent's change looks again; one still resting is
			// looked at when it has rested.
			if t := g.readyAt(s); t > now.UnixMilli() {
				at(time.UnixMilli(t))
			}
			continue
		}
		sends = append(sends, d.claimNoticesLocked(s, waiting[s], now))
	}
	d.armNoticesLocked(now, wake)
	for _, x := range sends {
		go d.sendNotices(x)
	}
}

// armNoticesLocked sets the notice timer for at (none when zero),
// replacing the one set.
func (d *Daemon) armNoticesLocked(now, at time.Time) {
	if d.noticeTimer != nil {
		d.noticeTimer.Stop()
		d.noticeTimer = nil
	}
	if at.IsZero() || d.closed {
		return
	}
	d.noticeTimer = d.opts.AfterFunc(max(at.Sub(now), 0), func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.noticesLocked()
	})
}

// claimNoticesLocked claims the notices rs waiting for s, oldest end
// first, as many as one message holds, and returns that message.
func (d *Daemon) claimNoticesLocked(s *session, rs []*delegationRec, now time.Time) noticeSend {
	slices.SortStableFunc(rs, func(a, b *delegationRec) int { return cmp.Compare(a.EndedAt, b.EndedAt) })
	text, n := noticeText(rs, d.eff.Notify.Lang)
	x := noticeSend{session: s.s.ID, at: now.UnixMilli(), text: text}
	mark := noticeMarkOf(s)
	for _, r := range rs[:n] {
		r.Notice = &wire.DelegationNotice{State: wire.DelegationNoticeClaimed, At: x.at, SessionID: s.s.ID}
		r.NoticeMark = mark
		x.ids = append(x.ids, r.ID)
		d.delegationChangedLocked(r)
	}
	return x
}

// noticeMarkOf is where a notice typed into s now will show in its
// transcript (nil when it has none known).
func noticeMarkOf(s *session) *noticeMark {
	if s.s.TranscriptPath == "" {
		return nil
	}
	m := &noticeMark{Path: s.s.TranscriptPath}
	if st, err := os.Stat(m.Path); err == nil {
		m.Offset = st.Size()
	}
	return m
}

// sendNotices types claimed notice message x, outside Daemon.mu, and
// records how it went: delivered (acknowledged when the agent already
// works on it), or pending again, not tried on that session again for
// noticeRetry (another session may take its parent's conversation over).
func (d *Daemon) sendNotices(x noticeSend) {
	reason := d.sendMessage(x.session, x.text)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return // the next start settles the claims
	}
	now := d.opts.Now()
	s := d.sessions[x.session]
	worked := s != nil && (s.s.State == wire.StateWorking || s.promptAt >= x.at)
	if reason != "" {
		d.logf("daemon: delegation notice to %s: %s", x.session, reason)
	}
	for _, id := range x.ids {
		r := d.delegationLocked(id)
		if r == nil || r.Notice == nil || r.Notice.State != wire.DelegationNoticeClaimed || r.Notice.SessionID != x.session {
			continue
		}
		r.NoticeMark = nil
		n := &wire.DelegationNotice{State: wire.DelegationNoticeDelivered, At: now.UnixMilli(), SessionID: x.session}
		switch {
		case reason != "":
			n = &wire.DelegationNotice{State: wire.DelegationNoticePending, At: n.At}
			r.retrySession, r.retryAt = x.session, now.Add(noticeRetry)
		case worked:
			n.State = wire.DelegationNoticeAcknowledged
		}
		r.Notice = n
		d.delegationChangedLocked(r)
	}
	d.noticesLocked()
}

// noticeSessionLocked follows session s for the notices: one delivered to
// it is acknowledged once it works; those that wait are looked at again
// (s may take them now, or carry their parent's conversation).
func (d *Daemon) noticeSessionLocked(s *session) {
	waiting := false
	for _, r := range d.delegations {
		switch {
		case r.Notice == nil:
		case r.Notice.State == wire.DelegationNoticePending:
			waiting = true
		case r.Notice.State == wire.DelegationNoticeDelivered && r.Notice.SessionID == s.s.ID && s.s.State == wire.StateWorking:
			r.Notice = &wire.DelegationNotice{State: wire.DelegationNoticeAcknowledged, At: d.opts.Now().UnixMilli(), SessionID: s.s.ID}
			d.delegationChangedLocked(r)
		}
	}
	if waiting {
		d.noticesLocked()
	}
}

// settleNoticesLocked decides, at the daemon's start, the notices the
// last one stopped amid typing: delivered when the transcript they went
// into shows a request's mark (its id closing the heading's tag, "<id>]")
// after where it ended at the claim, else pending.
func (d *Daemon) settleNoticesLocked() {
	changed := false
	for _, r := range d.delegations {
		if r.Notice == nil || r.Notice.State != wire.DelegationNoticeClaimed {
			continue
		}
		n := &wire.DelegationNotice{State: wire.DelegationNoticePending, At: d.opts.Now().UnixMilli()}
		if m := r.NoticeMark; m != nil && fileHasAfter(m.Path, m.Offset, r.ID+"]") {
			n.State, n.SessionID = wire.DelegationNoticeDelivered, r.Notice.SessionID
		}
		r.Notice, r.NoticeMark, changed = n, nil, true
	}
	if changed {
		d.saveDelegationsLocked()
	}
}

// fileHasAfter reports whether the file at path holds needle after offset
// off (from its start when it is shorter now), read a chunk at a time.
func fileHasAfter(path string, off int64, needle string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || st.Size() < off {
		off = 0
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return false
	}
	want := []byte(needle)
	buf := make([]byte, 0, noticeScanChunk+len(want))
	for {
		n, err := f.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if bytes.Contains(buf, want) {
			return true
		}
		if err != nil {
			return false
		}
		// Keep what may begin the needle across the chunks.
		if keep := len(want) - 1; len(buf) > keep {
			buf = append(buf[:0], buf[len(buf)-keep:]...)
		}
	}
}

// delegationDispose is delegation.dispose: the pending notice of request
// id goes (disposed); the user read the child's result in the app.
func (d *Daemon) delegationDispose(id string) (wire.DelegationDisposeResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.opts.Now()
	d.reviewDelegationsLocked(now)
	r := d.delegationLocked(id)
	switch {
	case r == nil:
		return wire.DelegationDisposeResult{}, wire.Errorf(wire.ErrNotFound, "delegation %s", id)
	case r.Notice == nil:
		return wire.DelegationDisposeResult{Delegation: r.Delegation}, wire.Errorf(wire.ErrClosed, "delegation %s is %s: no notice yet", id, r.State)
	case r.Notice.State != wire.DelegationNoticePending:
		return wire.DelegationDisposeResult{Delegation: r.Delegation}, wire.Errorf(wire.ErrClosed, "the notice of delegation %s is %s", id, r.Notice.State)
	}
	r.Notice = &wire.DelegationNotice{State: wire.DelegationNoticeDisposed, At: now.UnixMilli()}
	r.retrySession, r.retryAt = "", time.Time{}
	d.delegationChangedLocked(r)
	return wire.DelegationDisposeResult{Delegation: r.Delegation}, nil
}

// ---------------------------------------------------------------------------
// The words

// noticeText is the message telling of the ends of rs (closed requests,
// in the order they go), each in its answering app's language (else
// lang): as many as fit in noticeMax — with their child's reply when it
// fits too — and n, how many (at least one).
func noticeText(rs []*delegationRec, lang string) (text string, n int) {
	var b strings.Builder
	for i, r := range rs {
		sep := 0
		if i > 0 {
			sep = len("\n\n")
		}
		block := noticeBlock(r, lang, true)
		if b.Len()+sep+len(block) > noticeMax {
			block = noticeBlock(r, lang, false)
		}
		if i > 0 && b.Len()+sep+len(block) > noticeMax {
			return b.String(), i
		}
		if i > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(block)
	}
	return b.String(), len(rs)
}

// noticeBlock tells of the end of r: its heading (its id, title and, for
// a child's end, the harness and branch), the reason of a failure, the
// child's last reply (its first noticeReplyMax bytes) when withReply, and
// the command that reads it all.
func noticeBlock(r *delegationRec, lang string, withReply bool) string {
	if r.Lang != "" {
		lang = r.Lang
	}
	var head string
	switch r.State {
	case wire.DelegationRefused:
		head = notify.Text(lang, notify.PhraseNoticeRefused, r.ID, r.Title)
	case wire.DelegationExpired:
		head = notify.Text(lang, notify.PhraseNoticeExpired, r.ID, r.Title)
	default:
		child := r.Harness
		if r.Child.Branch != "" {
			child += notify.Text(lang, notify.PhraseNoticeBranch, r.Child.Branch)
		}
		p := notify.PhraseNoticeCompleted
		switch r.State {
		case wire.DelegationFailed:
			p = notify.PhraseNoticeFailed
		case wire.DelegationInterrupted:
			p = notify.PhraseNoticeInterrupted
		}
		head = notify.Text(lang, p, r.ID, r.Title, child)
	}
	reply := strings.TrimSpace(noticeClean(r.Reply))
	var b strings.Builder
	b.WriteString(head)
	if reply != "" && withReply {
		b.WriteString(notify.Text(lang, notify.PhraseNoticeReplyIntro))
	}
	b.WriteByte('\n')
	if r.Error != "" {
		b.WriteString(notify.Text(lang, notify.PhraseNoticeReason, noticeClean(r.Error)))
		b.WriteByte('\n')
	}
	switch {
	case reply == "":
	case withReply:
		cut := cutUTF8(reply, noticeReplyMax)
		b.WriteString("---\n" + cut + "\n")
		if len(cut) < len(reply) {
			b.WriteString(notify.Text(lang, notify.PhraseNoticeReplyCut) + "\n")
		}
		b.WriteString("---\n")
	default:
		b.WriteString(notify.Text(lang, notify.PhraseNoticeOmitted) + "\n")
	}
	b.WriteString(notify.Text(lang, notify.PhraseNoticeShow, r.ID))
	return b.String()
}

// noticeClean drops the control characters of s but newline and tab: an
// agent's words never become keys in its parent's terminal.
func noticeClean(s string) string {
	return strings.Map(func(c rune) rune {
		if c != '\n' && c != '\t' && unicode.IsControl(c) {
			return -1
		}
		return c
	}, s)
}
