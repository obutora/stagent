package daemon

import (
	"context"
	"time"

	"github.com/obutora/stagent/internal/ipc"
	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/wire"
)

// Closing with undo (session.end_later / session.end_cancel, #2167). The
// app closing a kept shell books its end after a grace instead of hanging
// it up at once; until then the session runs on with Session.EndsAt and
// the close can be taken back. At its time the booking hangs the session
// up through its holder, as the app's session.signal would, and has the
// daemon end it (session.end) when the holder does not answer. Bookings
// live in memory only: after a daemon restart the session stays.

// endLaterSignalWait bounds the holder's answer to the hangup.
const endLaterSignalWait = 5 * time.Second

// endLater serves session.end_later: it (re)books the end of live session
// p.ID p.AfterMs from now.
func (d *Daemon) endLater(p wire.EndLaterParams) (wire.EndLaterResult, error) {
	if p.ID == "" {
		return wire.EndLaterResult{}, wire.Errorf(wire.ErrBadRequest, "%s: id is empty", wire.MethodSessionEndLater)
	}
	if p.AfterMs < 1 || p.AfterMs > wire.EndLaterMaxMs {
		return wire.EndLaterResult{}, wire.Errorf(wire.ErrBadRequest, "%s: after_ms %d is not between 1 and %d", wire.MethodSessionEndLater, p.AfterMs, wire.EndLaterMaxMs)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.sessions[p.ID]
	if s == nil || s.ended {
		return wire.EndLaterResult{}, wire.Errorf(wire.ErrNotFound, "no live session %s", p.ID)
	}
	s.stopEndLater()
	after := time.Duration(p.AfterMs) * time.Millisecond
	s.s.EndsAt = time.Now().Add(after).UnixMilli()
	var timer *time.Timer
	timer = time.AfterFunc(after, func() {
		d.mu.Lock()
		due := !d.closed && d.sessions[p.ID] == s && !s.ended && s.endTimer == timer
		if due {
			s.endTimer = nil
		}
		d.mu.Unlock()
		if due {
			d.goTracked(func() { d.endBooked(p.ID) })
		}
	})
	s.endTimer = timer
	d.sessionChangedLocked(s)
	return wire.EndLaterResult{EndsAt: s.s.EndsAt}, nil
}

// endCancel serves session.end_cancel: live session p.ID's booked end, if
// any, is dropped.
func (d *Daemon) endCancel(p wire.SessionRef) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.sessions[p.ID]
	if s == nil || s.ended {
		return wire.Errorf(wire.ErrNotFound, "no live session %s", p.ID)
	}
	if s.endTimer == nil && s.s.EndsAt == 0 {
		return nil
	}
	s.stopEndLater()
	s.s.EndsAt = 0
	d.sessionChangedLocked(s)
	return nil
}

// stopEndLater stops the timer of the session's booked end, if any.
func (s *session) stopEndLater() {
	if s.endTimer != nil {
		s.endTimer.Stop()
		s.endTimer = nil
	}
}

// endBooked hangs session id up at its booked time: through its holder,
// else as session.end does.
func (d *Daemon) endBooked(id string) {
	conn, err := ipc.Dial(d.layout.HolderAddr(id), time.Second)
	if err == nil {
		c := rpc.NewClient(conn, nil)
		ctx, cancel := context.WithTimeout(context.Background(), endLaterSignalWait)
		err = c.Call(ctx, wire.MethodSessionSignal, wire.SignalParams{ID: id, Signal: wire.SignalHangup}, nil)
		cancel()
		c.Close()
		if err == nil {
			return
		}
	}
	d.logf("daemon: session %s: booked end: its holder did not take the hangup (%v)", id, err)
	if err := d.sessionEnd(wire.SessionEndParams{ID: id, Signal: wire.SignalHangup}); err != nil {
		d.logf("daemon: session %s: booked end: %v", id, err)
	}
}
