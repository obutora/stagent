package daemon

import (
	"testing"

	"github.com/obutora/stagent/internal/wire"
)

// The program in the session's foreground and its directory reach the
// watchers as soon as the holder reports them, and so does going back to
// the shell.
func TestHolderForegroundReachesWatchers(t *testing.T) {
	e := startDaemon(t, fastConfig(), Options{})
	watcher, events := e.client()
	call(t, watcher, wire.MethodWatch, wire.WatchParams{}, nil)
	holderConn, _ := e.client()
	call(t, holderConn, wire.MethodHolderRegister, testSession(sid), nil)

	holderConn.Notify(wire.MethodHolderUpdate, wire.SessionPatch{ID: sid, Foreground: ptr("nvim"), ForegroundCwd: ptr("/home/u/proj/src")})
	sessionUpdate(t, events, "nvim in src", sid, func(s wire.Session) bool {
		return s.Foreground == "nvim" && s.ForegroundCwd == "/home/u/proj/src"
	})

	holderConn.Notify(wire.MethodHolderUpdate, wire.SessionPatch{ID: sid, Foreground: ptr("zsh")})
	s := sessionUpdate(t, events, "back to zsh", sid, func(s wire.Session) bool { return s.Foreground == "zsh" })
	if s.ForegroundCwd != "/home/u/proj/src" {
		t.Fatalf("foreground_cwd = %q, want it kept", s.ForegroundCwd)
	}
}
