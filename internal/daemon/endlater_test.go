package daemon

import (
	"context"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/ipc"
	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/wire"
)

// liveHolder registers session id as a holder whose socket answers
// session.signal as a holder does: a hangup ends the program, which the
// holder reports (holder.ended, hung up). The signals it got come out of
// the channel.
func liveHolder(t *testing.T, e *testEnv, id string) <-chan string {
	t.Helper()
	h, _ := e.client()
	call(t, h, wire.MethodHolderRegister, testSession(id), nil)
	ln, err := ipc.Listen(e.layout.HolderAddr(id))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	signals := make(chan string, 8)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go rpc.Serve(context.Background(), c, func(ctx context.Context, _ *rpc.Conn, m *wire.Msg) (any, error) {
				if m.Method != wire.MethodSessionSignal {
					return nil, wire.Errorf(wire.ErrUnknownMethod, "%s", m.Method)
				}
				var p wire.SignalParams
				if err := rpc.Decode(m, &p); err != nil {
					return nil, err
				}
				signals <- p.Signal
				if p.Signal == wire.SignalHangup {
					h.Notify(wire.MethodHolderEnded, wire.ClosedParams{ID: id, ExitCode: 129, HungUp: true})
				}
				return struct{}{}, nil
			})
		}
	}()
	return signals
}

func listed(t *testing.T, c *rpc.Client, id string) wire.Session {
	t.Helper()
	var sl wire.SessionsListResult
	call(t, c, wire.MethodSessionsList, nil, &sl)
	for _, s := range sl.Sessions {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("session %s not listed", id)
	return wire.Session{}
}

func endLater(c *rpc.Client, id string, afterMs int64) (wire.EndLaterResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var res wire.EndLaterResult
	err := c.Call(ctx, wire.MethodSessionEndLater, wire.EndLaterParams{ID: id, AfterMs: afterMs}, &res)
	return res, err
}

func endCancel(c *rpc.Client, id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return c.Call(ctx, wire.MethodSessionEndCancel, wire.SessionRef{ID: id}, nil)
}

// A booked end leaves the session running and listed with ends_at until
// the grace is over, then hangs it up through its holder.
func TestEndLaterEndsTheSessionAfterTheGrace(t *testing.T) {
	e := startDaemon(t, fastConfig(), Options{})
	watcher, events := e.client()
	call(t, watcher, wire.MethodWatch, wire.WatchParams{}, nil)
	signals := liveHolder(t, e, sid)

	app, _ := e.client()
	booked := time.Now()
	res, err := endLater(app, sid, 400)
	if err != nil {
		t.Fatal(err)
	}
	if res.EndsAt < booked.Add(400*time.Millisecond).UnixMilli() || res.EndsAt > time.Now().Add(400*time.Millisecond).UnixMilli() {
		t.Fatalf("ends_at %d, want 400 ms after the booking (%d)", res.EndsAt, booked.UnixMilli())
	}
	if s := listed(t, app, sid); s.EndsAt != res.EndsAt || s.ExitCode != nil {
		t.Fatalf("listed %+v, want live with ends_at %d", s, res.EndsAt)
	}
	select {
	case sig := <-signals:
		t.Fatalf("signalled %s before the grace was over", sig)
	case <-time.After(200 * time.Millisecond):
	}
	select {
	case sig := <-signals:
		if sig != wire.SignalHangup {
			t.Fatalf("signal %s, want hangup", sig)
		}
		if since := time.Since(booked); since < 400*time.Millisecond {
			t.Fatalf("hung up %v after the booking, before the grace", since)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("not hung up after the grace")
	}
	m := await(t, events, "session_ended", event(wire.EventSessionEnded, nil))
	if _, se := decodeEvent[wire.SessionEndedData](t, m); !se.HungUp {
		t.Fatalf("session_ended %+v, want hung up", se)
	}
}

// Cancelling the booked end keeps the session: nothing signals it after
// the grace, and it is listed without ends_at again.
func TestEndCancelKeepsTheSession(t *testing.T) {
	e := startDaemon(t, fastConfig(), Options{})
	signals := liveHolder(t, e, sid)
	app, _ := e.client()
	if _, err := endLater(app, sid, 200); err != nil {
		t.Fatal(err)
	}
	if err := endCancel(app, sid); err != nil {
		t.Fatal(err)
	}
	select {
	case sig := <-signals:
		t.Fatalf("signalled %s after the end was cancelled", sig)
	case <-time.After(600 * time.Millisecond):
	}
	if s := listed(t, app, sid); s.EndsAt != 0 || s.ExitCode != nil {
		t.Fatalf("listed %+v, want live without ends_at", s)
	}
	// Nothing booked: cancelling again is no error.
	if err := endCancel(app, sid); err != nil {
		t.Fatalf("session.end_cancel with nothing booked: %v", err)
	}
}

// Booking again moves the end: the first time passes and the session
// stays until the second.
func TestEndLaterAgainMovesTheEnd(t *testing.T) {
	e := startDaemon(t, fastConfig(), Options{})
	signals := liveHolder(t, e, sid)
	app, _ := e.client()
	if _, err := endLater(app, sid, 150); err != nil {
		t.Fatal(err)
	}
	if _, err := endLater(app, sid, 60_000); err != nil {
		t.Fatal(err)
	}
	select {
	case sig := <-signals:
		t.Fatalf("signalled %s at the first booking's time", sig)
	case <-time.After(500 * time.Millisecond):
	}
}

// What cannot be ended later: a session nobody lists or one that ended
// (not_found), and a grace that is no time or longer than an hour.
func TestEndLaterRefuses(t *testing.T) {
	e := startDaemon(t, fastConfig(), Options{})
	signals := liveHolder(t, e, sid)
	app, _ := e.client()
	for _, after := range []int64{0, -1, 3_600_001} {
		if _, err := endLater(app, sid, after); errCode(err) != wire.ErrBadRequest {
			t.Errorf("session.end_later after %d ms: %v, want bad_request", after, err)
		}
	}
	if _, err := endLater(app, "fedcba9876543210", 1000); errCode(err) != wire.ErrNotFound {
		t.Errorf("session.end_later of an unknown session: %v, want not_found", err)
	}
	if err := endCancel(app, "fedcba9876543210"); errCode(err) != wire.ErrNotFound {
		t.Errorf("session.end_cancel of an unknown session: %v, want not_found", err)
	}
	if _, err := endLater(app, sid, 1); err != nil {
		t.Fatal(err)
	}
	<-signals
	deadline := time.Now().Add(5 * time.Second)
	for listed(t, app, sid).ExitCode == nil {
		if time.Now().After(deadline) {
			t.Fatal("session not ended")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := endLater(app, sid, 1000); errCode(err) != wire.ErrNotFound {
		t.Errorf("session.end_later of an ended session: %v, want not_found", err)
	}
	if err := endCancel(app, sid); errCode(err) != wire.ErrNotFound {
		t.Errorf("session.end_cancel of an ended session: %v, want not_found", err)
	}
}
