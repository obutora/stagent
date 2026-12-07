//go:build !windows

package holder

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/obutora/stagent/internal/wire"
)

// The holder follows the program in the session's foreground and its
// directory: the shell while it waits, then the program it became.
func TestHolderFollowsForegroundProgram(t *testing.T) {
	l := isolate(t)
	d := startFakeDaemon(t, l)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := wire.NewSessionID()
	done := runDetached(t, Options{
		Command:  []string{"sh", "-c", `mkdir sub && cd sub && printf ready; read a; exec sleep 30`},
		Detached: true, ID: id, Cols: 80, Rows: 24, Dir: dir, Layout: l, Logf: func(string, ...any) {},
	})

	from := 0
	program := func(want, wantCwd string) {
		t.Helper()
		d.waitFor(t, &from, "program "+want, func(m *wire.Msg) bool {
			var s wire.Session
			switch m.Method {
			case wire.MethodHolderRegister:
				json.Unmarshal(m.Params, &s)
			case wire.MethodHolderUpdate:
				var p wire.SessionPatch
				json.Unmarshal(m.Params, &p)
				if p.Foreground == nil {
					return false
				}
				s.Foreground = *p.Foreground
				if p.ForegroundCwd != nil {
					s.ForegroundCwd = *p.ForegroundCwd
				} else {
					s.ForegroundCwd = wantCwd
				}
			}
			return s.Foreground == want && s.ForegroundCwd == wantCwd
		})
	}
	sub := filepath.Join(dir, "sub")
	program("sh", sub)

	c := dialHolder(t, l, id)
	c.call(t, wire.MethodSessionInput, wire.InputParams{ID: id, Submit: true}, nil)
	program("sleep", sub)

	c.call(t, wire.MethodSessionSignal, wire.SignalParams{ID: id, Signal: wire.SignalKill}, nil)
	waitExit(t, done)
}
