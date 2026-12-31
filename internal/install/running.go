package install

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/obutora/stagent/internal/ipc"
	"github.com/obutora/stagent/internal/paths"
	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/wire"
)

// RunningSession names a session that kept `uninstall --unless-running`
// from changing anything. Only ID is there when its holder does not say
// what it runs.
type RunningSession struct {
	ID      string `json:"id"`
	Harness string `json:"harness,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
	Title   string `json:"title,omitempty"` // its nickname, else the window title
}

// runningSessions lists the live sessions of this host: the daemon's, and
// those whose holder answers. Both are asked: a daemon that is stopped, or
// has just started, does not know the sessions whose holders have yet to
// reach it again (their backoff goes up to 30 s).
func (e *env) runningSessions() []RunningSession {
	listed, _ := e.daemon.Sessions()
	var out []RunningSession
	for _, s := range slices.Concat(listed, e.holders()) {
		if s.State == wire.StateExited || slices.ContainsFunc(out, func(r RunningSession) bool { return r.ID == s.ID }) {
			continue
		}
		out = append(out, RunningSession{ID: s.ID, Harness: s.Harness, Cwd: s.Cwd, Title: cmp.Or(s.Nickname, s.Title)})
	}
	return out
}

const (
	holderDialTimeout = 500 * time.Millisecond
	holderCallTimeout = 2 * time.Second
)

// answeringHolders asks every holder of l, and of the run directory the
// manifest recorded, for its session. A socket nothing serves (its holder
// crashed) is no session.
func answeringHolders(l *paths.Layout, recordedRunDir string) []wire.Session {
	var out []wire.Session
	for id, addr := range holderAddrs(l, recordedRunDir) {
		conn, err := ipc.Dial(addr, holderDialTimeout)
		if err != nil {
			continue
		}
		s := wire.Session{}
		c := rpc.NewClient(conn, nil)
		ctx, cancel := context.WithTimeout(context.Background(), holderCallTimeout)
		if c.Call(ctx, wire.MethodSessionInfo, wire.SessionRef{ID: id}, &s) != nil {
			s = wire.Session{}
		}
		cancel()
		c.Close()
		s.ID = id
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b wire.Session) int { return cmp.Compare(a.ID, b.ID) })
	return out
}
