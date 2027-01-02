package daemon

import (
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/obutora/stagent/internal/notify"
	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/wire"
)

// Host questions (ホストからの質問). `stagent ask` asks the phone a choice
// question over local IPC (ask.open, refused to coding agents' process
// trees). The daemon shows one question at a time: it goes to the watches
// that take questions (wire.WatchParams.Ask, an app over the bridge) as
// ask.opened, and the first ask.answer closes it everywhere (ask.closed).
// Later questions wait behind it. Nothing of a question goes into the
// event log, the daemon's log or a push: a push only says that one came
// (reason ask, a link with ask=<id>), and it is cleared once the question
// closes. A question lives in memory only; a daemon restart drops it with
// its caller's connection.

// asksServed: the daemon serves host questions on Linux and macOS, where
// it tells a coding agent's process tree (wire.CapAsk).
var asksServed = wire.AsksServedOn(runtime.GOOS)

// askRec is one question: the open one (Daemon.asking) or one waiting
// behind it (Daemon.askWaiting).
type askRec struct {
	a      wire.HostAsk
	caller *connState // the ask.open connection
	reqID  *int64     // its ask.open request, answered when the question ends
	timer  Timer      // ends the question at a.ExpiresAt
	pushed bool       // a push says it came (cleared when it closes)
	ended  bool
}

// askRune reports whether r may appear in a question's text: no control
// characters, no line or paragraph separators and no bidirectional
// controls, which could make the text read otherwise than it is.
func askRune(r rune) bool {
	return !unicode.IsControl(r) && r != '\u2028' && r != '\u2029' && !unicode.Is(unicode.Bidi_Control, r)
}

// checkAskText checks one text of a question: not blank, at most max
// characters, only askRune (JSON decoding made it valid UTF-8).
func checkAskText(what, s string, max int) error {
	switch {
	case strings.TrimSpace(s) == "":
		return wire.Errorf(wire.ErrBadRequest, "%s: %s is empty", wire.MethodAskOpen, what)
	case utf8.RuneCountInString(s) > max:
		return wire.Errorf(wire.ErrBadRequest, "%s: %s is longer than %d characters", wire.MethodAskOpen, what, max)
	case strings.ContainsFunc(s, func(r rune) bool { return !askRune(r) }):
		return wire.Errorf(wire.ErrBadRequest, "%s: %s has a control character", wire.MethodAskOpen, what)
	}
	return nil
}

// checkAsk checks ask.open's question against the limits (bad_request
// past them) and returns its timeout (0: the default).
func checkAsk(p wire.AskOpenParams) (time.Duration, error) {
	if err := checkAskText("the prompt", p.Prompt, wire.AskPromptMax); err != nil {
		return 0, err
	}
	if n := len(p.Choices); n < wire.AskChoicesMin || n > wire.AskChoicesMax {
		return 0, wire.Errorf(wire.ErrBadRequest, "%s: %d choices; %d to %d are allowed", wire.MethodAskOpen, n, wire.AskChoicesMin, wire.AskChoicesMax)
	}
	for i, c := range p.Choices {
		if err := checkAskText("a choice", c, wire.AskChoiceMax); err != nil {
			return 0, err
		}
		if slices.Contains(p.Choices[:i], c) {
			return 0, wire.Errorf(wire.ErrBadRequest, "%s: the choice %q is given twice", wire.MethodAskOpen, c)
		}
	}
	switch {
	case p.TimeoutMs < 0 || p.TimeoutMs > wire.AskTimeoutMax:
		return 0, wire.Errorf(wire.ErrBadRequest, "%s: timeout must be 1 ms to %d s", wire.MethodAskOpen, wire.AskTimeoutMax/1000)
	case p.TimeoutMs == 0:
		return wire.AskTimeoutDef * time.Millisecond, nil
	}
	return time.Duration(p.TimeoutMs) * time.Millisecond, nil
}

// askShown is what the app shows of the caller's report of itself: control
// characters made spaces, cut to max characters.
func askShown(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if !askRune(r) {
			return ' '
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > max {
		s = string([]rune(s)[:max-1]) + "…"
	}
	return s
}

// askOpen serves ask.open: the question is checked, refused while this
// host's questions are turned off (refused), when nobody could answer it
// (no_answerer) or when too many wait already (refused), then shown now or
// queued behind the open one. The request is answered when it ends.
func (d *Daemon) askOpen(cs *connState, id *int64, p wire.AskOpenParams) (any, error) {
	timeout, err := checkAsk(p)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case d.closed:
		return nil, wire.Errorf(wire.ErrUnavailable, "the daemon is stopping")
	case d.eff.AskBlocked:
		return nil, wire.Errorf(wire.ErrRefused, "questions from this host are turned off in SSH Term")
	case !d.askAnswerableLocked():
		return nil, errNoAnswerer()
	case d.asking != nil && len(d.askWaiting) >= wire.AskWaitingMax:
		return nil, wire.Errorf(wire.ErrRefused, "%d questions are waiting already", len(d.askWaiting))
	}
	now := d.opts.Now()
	rec := &askRec{
		a: wire.HostAsk{
			ID:      wire.NewAskID(),
			Prompt:  p.Prompt,
			Choices: slices.Clone(p.Choices),
			From: wire.AskFrom{
				Command:   askShown(p.From.Command, wire.AskCommandMax),
				Cwd:       askShown(p.From.Cwd, wire.AskCwdMax),
				SessionID: d.askSessionLocked(p.From.SessionID),
			},
			ExpiresAt: now.Add(timeout).UnixMilli(),
		},
		caller: cs,
		reqID:  id,
	}
	rec.timer = d.opts.AfterFunc(timeout, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.endAskLocked(rec, wire.AskOpenResult{Reason: wire.AskReasonExpired}, nil)
	})
	if d.asking != nil {
		d.askWaiting = append(d.askWaiting, rec)
	} else {
		d.showAskLocked(rec)
	}
	return rpc.Async, nil
}

// askAnswerableLocked reports whether the user would see a question now:
// an app watching for questions is in the foreground, or a push would
// tell the phone. An app in the background shows nothing by itself.
func (d *Daemon) askAnswerableLocked() bool {
	return d.askForegroundLocked() || d.askPushesLocked()
}

// askPushesLocked reports whether a question would be pushed: a channel
// is on and notify.reasons.ask (off while the phone takes no questions).
func (d *Daemon) askPushesLocked() bool {
	cfg := d.eff.Notify
	return notify.Enabled(cfg) && notify.Wants(cfg, wire.NotificationData{Reason: wire.ReasonAsk})
}

// askForegroundLocked reports whether a watch that takes questions is in
// the foreground (presence.set).
func (d *Daemon) askForegroundLocked() bool {
	for cs := range d.watchers {
		if cs.ask && cs.foreground {
			return true
		}
	}
	return false
}

// errNoAnswerer refuses a question nobody would see.
func errNoAnswerer() *wire.Error {
	return wire.Errorf(wire.ErrNoAnswerer, "no SSH Term app watching this host is in the foreground and questions are not pushed")
}

// askSessionLocked is the session a question says it comes from when that
// session is live here, else none: the app covers that session's terminal
// with the question, and no other.
func (d *Daemon) askSessionLocked(id string) string {
	if s := d.sessions[id]; s != nil && !s.ended {
		return id
	}
	return ""
}

// askBroadcastLocked pushes a notification to the watches that take
// questions.
func (d *Daemon) askBroadcastLocked(method string, params any) {
	var m *wire.Msg
	for cs := range d.watchers {
		if !cs.ask {
			continue
		}
		if m == nil {
			m = notification(method, params)
		}
		cs.out.push(m)
	}
}

// showAskLocked makes rec the open question: the watches that take
// questions get it, and unless one of them is in the foreground a push
// says that a question came. With nobody to see it any more (the apps
// left the foreground and pushes were turned off while it waited) it ends
// no_answerer and the next one is shown.
func (d *Daemon) showAskLocked(rec *askRec) {
	if !d.askAnswerableLocked() {
		d.endAskLocked(rec, wire.AskOpenResult{}, errNoAnswerer())
		return
	}
	rec.a.OpenedAt = d.opts.Now().UnixMilli()
	d.asking = rec
	d.askBroadcastLocked(wire.NotifyAskOpened, rec.a)
	cfg := d.eff.Notify
	if !d.askForegroundLocked() && d.askPushesLocked() {
		rec.pushed = true
		d.sender.Send(cfg, wire.NotificationData{
			Title:  notify.Text(cfg.Lang, notify.PhraseAsk),
			Body:   notify.Text(cfg.Lang, notify.PhraseAskBody),
			Level:  wire.LevelInfo,
			Reason: wire.ReasonAsk,
			AskID:  rec.a.ID,
		})
	}
}

// endAskLocked ends rec once: its caller gets res (or werr), the apps get
// ask.closed and the push is cleared when it was the open question, and
// the next waiting one is shown.
func (d *Daemon) endAskLocked(rec *askRec, res wire.AskOpenResult, werr *wire.Error) {
	if rec.ended {
		return
	}
	rec.ended = true
	rec.timer.Stop()
	if res.Reason != wire.AskReasonGone {
		c, id := rec.caller.c, rec.reqID
		if werr != nil {
			go c.ReplyResult(id, nil, werr)
		} else {
			go c.ReplyResult(id, res, nil)
		}
	}
	if d.asking != rec {
		d.askWaiting = slices.DeleteFunc(d.askWaiting, func(r *askRec) bool { return r == rec })
		return
	}
	d.asking = nil
	reason := res.Reason
	if werr != nil {
		reason = wire.AskReasonRefused
	}
	d.askBroadcastLocked(wire.NotifyAskClosed, wire.AskClosed{ID: rec.a.ID, Reason: reason})
	if rec.pushed {
		d.sender.Clear(d.eff.Notify, notify.AskKey(rec.a.ID))
	}
	for d.asking == nil && len(d.askWaiting) > 0 && !d.closed {
		next := d.askWaiting[0]
		d.askWaiting = d.askWaiting[1:]
		d.showAskLocked(next)
	}
}

// askList serves ask.list: the open question, if any.
func (d *Daemon) askList() wire.AskListResult {
	d.mu.Lock()
	defer d.mu.Unlock()
	res := wire.AskListResult{Asks: []wire.HostAsk{}}
	if d.asking != nil {
		res.Asks = append(res.Asks, d.asking.a)
	}
	return res
}

// askAnswer serves ask.answer: one of the open question's choices, or
// dismissed. Only the open question takes an answer, and only once: a
// question that closed (answered on another phone, expired, its caller
// gone) or was never shown is not_found.
func (d *Daemon) askAnswer(p wire.AskAnswerParams) error {
	if !wire.ValidAskID(p.ID) {
		return wire.Errorf(wire.ErrBadRequest, "%s: invalid id %q", wire.MethodAskAnswer, p.ID)
	}
	if p.Dismissed == (p.Choice != "") {
		return wire.Errorf(wire.ErrBadRequest, "%s: give either a choice or dismissed", wire.MethodAskAnswer)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	rec := d.asking
	if rec == nil || rec.a.ID != p.ID {
		return wire.Errorf(wire.ErrNotFound, "no open question %s: it was answered, closed or expired", p.ID)
	}
	if p.Dismissed {
		d.endAskLocked(rec, wire.AskOpenResult{Reason: wire.AskReasonDismissed}, nil)
		return nil
	}
	if !slices.Contains(rec.a.Choices, p.Choice) {
		return wire.Errorf(wire.ErrBadRequest, "%s: %q is not one of the question's choices", wire.MethodAskAnswer, p.Choice)
	}
	d.endAskLocked(rec, wire.AskOpenResult{Choice: p.Choice, Reason: wire.AskReasonAnswered}, nil)
	return nil
}

// askCallerGoneLocked ends the questions cs asked: its caller went away.
func (d *Daemon) askCallerGoneLocked(cs *connState) {
	var mine []*askRec
	if d.asking != nil && d.asking.caller == cs {
		mine = append(mine, d.asking)
	}
	for _, r := range d.askWaiting {
		if r.caller == cs {
			mine = append(mine, r)
		}
	}
	for _, r := range mine {
		d.endAskLocked(r, wire.AskOpenResult{Reason: wire.AskReasonGone}, nil)
	}
}

// askBlockedLocked: this host's questions were turned off; the open and
// waiting ones are refused.
func (d *Daemon) askBlockedLocked() {
	refused := wire.Errorf(wire.ErrRefused, "questions from this host were turned off in SSH Term")
	for _, r := range slices.Clone(d.askWaiting) {
		d.endAskLocked(r, wire.AskOpenResult{}, refused)
	}
	if d.asking != nil {
		d.endAskLocked(d.asking, wire.AskOpenResult{}, refused)
	}
}

// askStopLocked stops the questions' timers (Shutdown): their callers
// lose the connection.
func (d *Daemon) askStopLocked() {
	if d.asking != nil {
		d.asking.timer.Stop()
	}
	for _, r := range d.askWaiting {
		r.timer.Stop()
	}
}
