package bridge

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/wire"
)

// The host announces ask on Linux and macOS only.
func TestHelloAnnouncesAsk(t *testing.T) {
	for _, goos := range []string{"linux", "darwin", "windows"} {
		_, a := startBridge(t, func(b *Bridge) { b.goos = goos })
		var hello wire.HelloResult
		if e := a.call(t, wire.MethodHello, wire.HelloParams{Protocol: 1, Client: "test"}, &hello); e != nil {
			t.Fatal(e)
		}
		if got := slices.Contains(hello.Capabilities, wire.CapAsk); got != (goos != "windows") {
			t.Errorf("%s: hello announces ask: %v", goos, got)
		}
	}
}

// The watch the bridge restores after a daemon restart takes questions
// as the app's did, and the questions the app was told of (ask.opened,
// ask.list) close for it: the restart dropped them.
func TestAskWatchIsRestoredAfterDaemonRestart(t *testing.T) {
	for _, ask := range []bool{true, false} {
		l, a := startBridge(t)
		watched := make(chan bool, 2)
		first := serveFake(t, l.DaemonAddr, func(ctx context.Context, c *rpc.Conn, m *wire.Msg) (any, error) {
			switch m.Method {
			case wire.MethodWatch:
				var p wire.WatchParams
				rpc.Decode(m, &p)
				watched <- p.Ask
				c.Reply(m.ID, wire.WatchResult{Seq: 1})
				if p.Ask {
					c.Notify(wire.NotifyAskOpened, wire.HostAsk{ID: "11111111111111111111111111111111", Prompt: "p", Choices: []string{"a", "b"}})
				}
				return rpc.Async, nil
			case wire.MethodAskList:
				return wire.AskListResult{Asks: []wire.HostAsk{{ID: "22222222222222222222222222222222"}}}, nil
			}
			return struct{}{}, nil
		})
		if e := a.call(t, wire.MethodWatch, wire.WatchParams{Ask: ask}, nil); e != nil {
			t.Fatal(e)
		}
		if got := <-watched; got != ask {
			t.Fatalf("watch ask %v, want %v", got, ask)
		}
		if ask {
			a.nextNotify(t, wire.NotifyAskOpened)
			if e := a.call(t, wire.MethodAskList, nil, nil); e != nil {
				t.Fatal(e)
			}
		}

		first.stop()
		serveFake(t, l.DaemonAddr, func(ctx context.Context, c *rpc.Conn, m *wire.Msg) (any, error) {
			if m.Method == wire.MethodWatch {
				var p wire.WatchParams
				rpc.Decode(m, &p)
				watched <- p.Ask
				return wire.WatchResult{Seq: 1}, nil
			}
			return struct{}{}, nil
		})
		select {
		case got := <-watched:
			if got != ask {
				t.Fatalf("restored watch ask %v, want %v", got, ask)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("bridge did not resubscribe")
		}
		if !ask {
			continue
		}
		gone := map[string]string{}
		for range 2 {
			var c wire.AskClosed
			json.Unmarshal(a.nextNotify(t, wire.NotifyAskClosed).Params, &c)
			gone[c.ID] = c.Reason
		}
		if gone["11111111111111111111111111111111"] != wire.AskReasonGone || gone["22222222222222222222222222222222"] != wire.AskReasonGone {
			t.Fatalf("ask.closed after the restart: %v", gone)
		}
	}
}
