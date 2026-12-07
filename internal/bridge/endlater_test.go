package bridge

import (
	"context"
	"testing"

	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/wire"
)

// The app's session.end_later and session.end_cancel reach the daemon,
// which books and cancels the end.
func TestEndLaterGoesToTheDaemon(t *testing.T) {
	l, a := startBridge(t)
	got := make(chan string, 4)
	serveFake(t, l.DaemonAddr, func(ctx context.Context, c *rpc.Conn, m *wire.Msg) (any, error) {
		switch m.Method {
		case wire.MethodSessionEndLater:
			got <- m.Method
			return wire.EndLaterResult{EndsAt: 1_700_000_030_000}, nil
		case wire.MethodSessionEndCancel:
			got <- m.Method
		}
		return struct{}{}, nil
	})
	var res wire.EndLaterResult
	if e := a.call(t, wire.MethodSessionEndLater, wire.EndLaterParams{ID: idA, AfterMs: 30_000}, &res); e != nil {
		t.Fatal(e)
	}
	if res.EndsAt != 1_700_000_030_000 {
		t.Fatalf("ends_at %d, want the daemon's", res.EndsAt)
	}
	if e := a.call(t, wire.MethodSessionEndCancel, wire.SessionRef{ID: idA}, nil); e != nil {
		t.Fatal(e)
	}
	for _, want := range []string{wire.MethodSessionEndLater, wire.MethodSessionEndCancel} {
		if m := <-got; m != want {
			t.Fatalf("daemon got %s, want %s", m, want)
		}
	}
}
