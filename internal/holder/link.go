package holder

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/wire"
)

const (
	registerTimeout = 5 * time.Second
	minBackoff      = 500 * time.Millisecond
	maxBackoff      = 30 * time.Second
	maxQueuedNotes  = 16
	noteMaxAge      = time.Minute // older program notifications are stale
)

// queuedNote is a notification to the daemon of something that happened
// in the session: holder.notify or holder.command_done with its params.
type queuedNote struct {
	method string
	p      any
	at     time.Time
}

// daemonLink keeps the holder registered with the daemon: it registers the
// full session, then sends coalesced holder.update patches, holder.notify
// for program notifications, holder.prompt_gone and holder.question_gone
// for the prompt and question watches the daemon asked for, and finally
// holder.ended. It redials with backoff (re-registering) whenever the
// daemon goes away; the session keeps running meanwhile. Nothing here is
// ever waited on by the output path.
type daemonLink struct {
	h    *Holder
	dial func() (net.Conn, error)
	// dialExisting connects without starting a daemon; used after the
	// daemon announced a deliberate stop (daemon.stopping), so that
	// `stagent uninstall --level stop` is not undone by a reconnecting
	// holder. The session re-registers once anything else starts it.
	dialExisting func() (net.Conn, error)
	stopped      atomic.Bool

	wakeCh  chan struct{}
	endCh   chan struct{}
	endOnce sync.Once
	code    int  // exit code, set before endCh closes
	hungUp  bool // the program was hung up (Holder.hungUp), set before endCh closes
	done    chan struct{}

	mu    sync.Mutex
	notes []queuedNote
	// goneGen is a holder.prompt_gone waiting to be sent (0: none).
	goneGen int64
	// shownGen is a holder.prompt_shown waiting to be sent (0: none).
	shownGen int64
	// questionGoneGen is a holder.question_gone waiting to be sent (0:
	// none).
	questionGoneGen int64
	// resumeState is the kept shell's resume state (holder.resume), resent
	// after each registration; resumeDirty: not sent since it changed.
	resumeState *wire.HolderResumeParams
	resumeDirty bool

	failing bool // logging: only transitions are logged
}

func newDaemonLink(h *Holder, dial, dialExisting func() (net.Conn, error)) *daemonLink {
	return &daemonLink{
		h: h, dial: dial, dialExisting: dialExisting,
		wakeCh: make(chan struct{}, 1), endCh: make(chan struct{}), done: make(chan struct{}),
	}
}

// wake asks the link to send whatever changed in the session.
func (l *daemonLink) wake() {
	select {
	case l.wakeCh <- struct{}{}:
	default:
	}
}

// notify queues a program notification (oldest dropped when full).
func (l *daemonLink) notify(p wire.HolderNotifyParams) {
	l.queue(wire.MethodHolderNotify, p)
}

// commandDone queues a shell command that ended, in order with the
// program notifications.
func (l *daemonLink) commandDone(p wire.HolderCommandDoneParams) {
	l.queue(wire.MethodHolderCommandDone, p)
}

func (l *daemonLink) queue(method string, p any) {
	l.mu.Lock()
	if len(l.notes) >= maxQueuedNotes {
		l.notes = append(l.notes[:0], l.notes[1:]...)
	}
	l.notes = append(l.notes, queuedNote{method: method, p: p, at: time.Now()})
	l.mu.Unlock()
	l.wake()
}

// promptGone queues holder.prompt_gone for watch gen. Reports not sent yet
// fold into the newest one: it covers the approvals the older ones did.
func (l *daemonLink) promptGone(gen int64) {
	l.mu.Lock()
	l.goneGen = max(l.goneGen, gen)
	l.mu.Unlock()
	l.wake()
}

// promptShown queues holder.prompt_shown for watch gen: the menu of a
// watch started with shown came on the screen. Reports not sent yet fold
// into the newest one: the daemon heeds the newest permission check only.
func (l *daemonLink) promptShown(gen int64) {
	l.mu.Lock()
	l.shownGen = max(l.shownGen, gen)
	l.mu.Unlock()
	l.wake()
}

// questionGone queues holder.question_gone for watch gen. Reports not sent
// yet fold into the newest one: the daemon heeds the watch of the question
// in force only.
func (l *daemonLink) questionGone(gen int64) {
	l.mu.Lock()
	l.questionGoneGen = max(l.questionGoneGen, gen)
	l.mu.Unlock()
	l.wake()
}

// resume queues the kept shell's resume state (holder.resume), whole.
func (l *daemonLink) resume(p wire.HolderResumeParams) {
	l.mu.Lock()
	l.resumeState, l.resumeDirty = &p, true
	l.mu.Unlock()
	l.wake()
}

// end reports the exit (hungUp: see Holder.hungUp)
// and makes run return after sending holder.ended (or right away when no
// daemon is connected).
func (l *daemonLink) end(code int, hungUp bool) {
	l.endOnce.Do(func() {
		l.code, l.hungUp = code, hungUp
		close(l.endCh)
	})
}

func (l *daemonLink) ended() bool {
	select {
	case <-l.endCh:
		return true
	default:
		return false
	}
}

func (l *daemonLink) run() {
	defer close(l.done)
	backoff := minBackoff
	for {
		dial := l.dial
		if l.stopped.Load() {
			dial = l.dialExisting
		}
		conn, err := dial()
		if err == nil {
			var registered bool
			registered, err = l.session(conn)
			if registered {
				backoff = minBackoff
			}
			if err == nil {
				return // ended and reported
			}
		}
		if l.ended() {
			return
		}
		if !l.failing {
			l.failing = true
			l.h.logf("stagent run: daemon unavailable, retrying in the background: %v", err)
		}
		select {
		case <-time.After(backoff):
		case <-l.endCh:
			return
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

// session registers over conn and serves it until the connection drops
// (error) or the session ended and holder.ended was sent (nil).
func (l *daemonLink) session(conn net.Conn) (registered bool, err error) {
	// A prompt or question watch belongs to the connection that asked for
	// it: a daemon that restarted has none, one we reconnect to asks again.
	l.h.prompt.stop()
	l.h.question.stop()
	l.mu.Lock()
	l.goneGen, l.shownGen, l.questionGoneGen = 0, 0, 0
	// A daemon that restarted knows nothing of it.
	l.resumeDirty = l.resumeState != nil
	l.mu.Unlock()
	// stopping: daemon.stopping came on this connection (guarded by l.mu,
	// together with setting l.stopped).
	var stopping bool
	c := rpc.NewClient(conn, func(m *wire.Msg) {
		switch m.Method {
		case wire.MethodDaemonStopping:
			l.mu.Lock()
			stopping = true
			l.stopped.Store(true)
			l.mu.Unlock()
		case wire.MethodHolderPromptWatch:
			var p wire.HolderPromptWatchParams
			if rpc.Decode(m, &p) == nil && p.ID == l.h.id {
				if p.On && p.Shown {
					l.h.prompt.startShown(p.Gen, p.Harness)
				} else {
					l.h.prompt.set(p.Gen, p.On, p.Harness)
				}
			}
		case wire.MethodHolderQuestionWatch:
			var p wire.HolderPromptWatchParams
			if rpc.Decode(m, &p) == nil && p.ID == l.h.id {
				l.h.question.set(p.Gen, p.On, p.Harness)
			}
		case wire.MethodHolderNickname:
			var p wire.SessionNicknameParams
			if rpc.Decode(m, &p) == nil && p.ID == l.h.id {
				l.h.setNickname(p.Nickname)
			}
		}
	})
	defer c.Close()

	cur := l.h.session()
	ctx, cancel := context.WithTimeout(context.Background(), registerTimeout)
	var res wire.HolderRegisterResult
	err = c.Call(ctx, wire.MethodHolderRegister, cur, &res)
	cancel()
	if err != nil {
		return false, err
	}
	if res.IdleAfterMs > 0 {
		l.h.det.SetIdleAfter(time.Duration(res.IdleAfterMs) * time.Millisecond)
	}
	if l.failing {
		l.failing = false
		l.h.logf("stagent run: registered with the daemon")
	}
	// A daemon that accepted us is running again: a later crash should be
	// recovered by auto-starting as usual. Not when it is stopping already:
	// a stop right after it took us sends daemon.stopping behind the reply,
	// which the read goroutine may handle before this one gets here.
	l.mu.Lock()
	if !stopping {
		l.stopped.Store(false)
	}
	l.mu.Unlock()
	sent := cur
	for {
		if err := l.flush(c, &sent); err != nil {
			return true, err
		}
		select {
		case <-l.wakeCh:
		case <-l.endCh:
			if err := l.flush(c, &sent); err != nil {
				return true, err
			}
			if err := c.Notify(wire.MethodHolderEnded, wire.ClosedParams{ID: l.h.id, ExitCode: l.code, HungUp: l.hungUp}); err != nil {
				return true, err
			}
			return true, nil
		case <-c.Done():
			if err := c.Err(); err != nil {
				return true, err
			}
			return true, errors.New("daemon closed the connection")
		}
	}
}

// flush sends the session fields that changed since sent, then queued
// notifications.
func (l *daemonLink) flush(c *rpc.Client, sent *wire.Session) error {
	cur := l.h.session()
	if p, ok := sessionPatch(sent, &cur); ok {
		if err := c.Notify(wire.MethodHolderUpdate, p); err != nil {
			return err
		}
		*sent = cur
	}
	l.mu.Lock()
	notes := l.notes
	l.notes = nil
	goneGen, shownGen, questionGoneGen := l.goneGen, l.shownGen, l.questionGoneGen
	l.goneGen, l.shownGen, l.questionGoneGen = 0, 0, 0
	var resume *wire.HolderResumeParams
	if l.resumeDirty {
		resume, l.resumeDirty = l.resumeState, false
	}
	l.mu.Unlock()
	for _, n := range notes {
		if time.Since(n.at) > noteMaxAge {
			continue
		}
		if err := c.Notify(n.method, n.p); err != nil {
			return err
		}
	}
	// A menu that came and went before this flush is reported in that
	// order.
	if shownGen != 0 {
		if err := c.Notify(wire.MethodHolderPromptShown, wire.HolderPromptGoneParams{ID: l.h.id, Gen: shownGen}); err != nil {
			return err
		}
	}
	if goneGen != 0 {
		if err := c.Notify(wire.MethodHolderPromptGone, wire.HolderPromptGoneParams{ID: l.h.id, Gen: goneGen}); err != nil {
			return err
		}
	}
	if questionGoneGen != 0 {
		if err := c.Notify(wire.MethodHolderQuestionGone, wire.HolderPromptGoneParams{ID: l.h.id, Gen: questionGoneGen}); err != nil {
			return err
		}
	}
	if resume != nil {
		return c.Notify(wire.MethodHolderResume, *resume)
	}
	return nil
}

func sessionPatch(old, cur *wire.Session) (wire.SessionPatch, bool) {
	p := wire.SessionPatch{ID: cur.ID}
	changed := false
	if old.State != cur.State || old.StateSource != cur.StateSource {
		p.State, p.StateSource = &cur.State, &cur.StateSource
		changed = true
	}
	if old.Title != cur.Title {
		p.Title = &cur.Title
		changed = true
	}
	if old.LastActivityAt != cur.LastActivityAt {
		p.LastActivityAt = &cur.LastActivityAt
		changed = true
	}
	if old.LastLocalInputAt != cur.LastLocalInputAt {
		p.LastLocalInputAt = &cur.LastLocalInputAt
		changed = true
	}
	if old.LastInputAt != cur.LastInputAt {
		p.LastInputAt = &cur.LastInputAt
		changed = true
	}
	if old.Cols != cur.Cols || old.Rows != cur.Rows {
		p.Cols, p.Rows = &cur.Cols, &cur.Rows
		changed = true
	}
	if old.Mode != cur.Mode {
		p.Mode = &cur.Mode
		changed = true
	}
	if old.Attached != cur.Attached {
		p.Attached = &cur.Attached
		changed = true
	}
	if old.Focused != cur.Focused {
		p.Focused = &cur.Focused
		changed = true
	}
	if old.Foreground != cur.Foreground {
		p.Foreground = &cur.Foreground
		changed = true
	}
	if old.ForegroundCwd != cur.ForegroundCwd {
		p.ForegroundCwd = &cur.ForegroundCwd
		changed = true
	}
	// Each change of the records is a new value (Holder.onProgram).
	if old.Program != cur.Program {
		p.Program = cur.Program
		if p.Program == nil {
			p.Program = &wire.ProgramStatus{}
		}
		changed = true
	}
	return p, changed
}
