//go:build !windows

package holder

import (
	"bytes"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/scrollback"
	"github.com/obutora/stagent/internal/wire"
)

// The holder leaves the times and the sizes of its output beside it: the
// size the session started with from the first byte, a new one from the
// byte it came at.
func TestOutputIsIndexed(t *testing.T) {
	l := isolate(t)
	before := time.Now().UnixMilli()
	id, done := startDetached(t, l, 80, 24, "sh", "-c", `stty -echo; printf ready; read l; printf over`)
	c := dialHolder(t, l, id)
	waitScrollback(t, c, id, "ready")
	if err := c.call(t, wire.MethodSessionResize, wire.ResizeParams{ID: id, Cols: 100, Rows: 30}, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.call(t, wire.MethodSessionInput, wire.InputParams{ID: id, Text: "x", Submit: true}, nil); err != nil {
		t.Fatal(err)
	}
	waitExit(t, done)

	ix, err := scrollback.ReadIndex(l.SessionDataDir(id))
	if err != nil {
		t.Fatal(err)
	}
	if len(ix.Points) == 0 || ix.Points[0].Offset != 0 || ix.Points[0].At < before || ix.Points[0].At > time.Now().UnixMilli() {
		t.Fatalf("points %v, want the first byte's time", ix.Points)
	}
	want := []scrollback.Size{{Offset: 0, Cols: 80, Rows: 24}, {Offset: 5, Cols: 100, Rows: 30}}
	if len(ix.Sizes) != 2 || ix.Sizes[0] != want[0] || ix.Sizes[1] != want[1] || ix.End != 9 {
		t.Fatalf("index %+v, want sizes %v of 9 bytes", ix, want)
	}
}

// waitScrollback polls the session's scrollback until it holds want.
func waitScrollback(t *testing.T, c *testClient, id, want string) {
	t.Helper()
	for deadline := time.Now().Add(testTimeout); ; time.Sleep(20 * time.Millisecond) {
		var sb wire.ScrollbackResult
		if err := c.call(t, wire.MethodSessionScrollback, wire.ScrollbackParams{ID: id}, &sb); err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(sb.Data, []byte(want)) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("scrollback never showed %q: %q", want, sb.Data)
		}
	}
}
