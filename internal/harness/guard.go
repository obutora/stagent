package harness

import (
	"errors"
	"fmt"
	"net"
	"runtime"

	"github.com/obutora/stagent/internal/ipc"
	"github.com/obutora/stagent/internal/paths"
	"github.com/obutora/stagent/internal/ptable"
	"github.com/obutora/stagent/internal/seatbelt"
	"github.com/obutora/stagent/internal/wire"
)

const (
	// maxAncestry bounds walks up the process tree; a deeper one is not
	// trusted.
	maxAncestry = 256
	// maxWalks bounds the walks restarted because the tree changed under
	// them.
	maxWalks = 8
)

// Why Table.Agent cannot tell; Guard.Check refuses on each.
var (
	errGone     = errors.New("the connecting process has exited")
	errTooDeep  = fmt.Errorf("the connecting process has more than %d ancestors", maxAncestry)
	errUnstable = errors.New("the connecting process's ancestors kept changing")
)

// Table reads single processes; ptable.Process and ptable.Argv on a real
// host.
type Table struct {
	Process func(pid int) (ptable.Proc, bool)
	Argv    func(pid int) ([]string, error)
}

// Agent returns the harness that pid is, or that is one of its ancestors
// ("" when there is none): the first agent of its Ancestry, which fails
// when that cannot be told.
func (t Table) Agent(pid int) (string, error) {
	anc, err := t.Ancestry(pid)
	if err != nil {
		return "", err
	}
	return firstAgent(anc), nil
}

// firstAgent is the harness of the first coding agent of an ancestry, ""
// when there is none.
func firstAgent(anc []Ancestor) string {
	for _, a := range anc {
		if a.Harness != "" {
			return a.Harness
		}
	}
	return ""
}

// Guard tells whether a connection comes from a coding agent's process
// tree, which stagent refuses (ADR 0004): with a sandboxed agent's commands
// approved without asking, the agent could otherwise type approvals into
// its own session or commands into another one outside its sandbox. Its
// Lineage traces the connecting process.
type Guard struct {
	Lineage
	// Sandboxed tells whether pid runs in a macOS sandbox (nil: not
	// asked). Seatbelt has no PID namespace, so a sandboxed command that
	// double forks leaves the agent's tree but stays sandboxed.
	Sandboxed func(pid int) bool
}

// NewGuard returns the guard of the stagent location l: nil, which refuses
// nothing, when l is isolated (STAGENT_HOME: tests and development, which
// run under agents) and on Windows, which keeps the parent pid of a process
// whose parent exited, so parents cannot be told reliably. The receiving
// side decides with its own layout, so a client cannot opt out.
func NewGuard(l *paths.Layout) *Guard {
	if l.Isolated || runtime.GOOS == "windows" {
		return nil
	}
	return &Guard{Lineage: Lineage{PeerPID: ipc.PeerPID, Table: Table{Process: ptable.Process, Argv: ptable.Argv}}, Sandboxed: seatbelt.Load()}
}

// Check returns nil when c may be served, else the agent_refused error to
// answer its requests with. A connection whose process cannot be read any
// more is refused too: a process could otherwise hand its socket to a child
// and exit before it is checked.
func (g *Guard) Check(c net.Conn) *wire.Error {
	if g == nil {
		return nil
	}
	return g.Refusal(g.Trace(c))
}

// CheckPID is Check for the process pid: the bridge asks it of itself
// before it starts a holder that would refuse its connection.
func (g *Guard) CheckPID(pid int) *wire.Error {
	if g == nil {
		return nil
	}
	return g.Refusal(g.ancestry(pid))
}

// Refusal is Check of a connection whose lineage was traced already
// (Lineage.Trace, which failed with err): the daemon traces each
// connection once, for this and for delegation requests.
func (g *Guard) Refusal(lineage []Ancestor, err error) *wire.Error {
	if g == nil {
		return nil
	}
	if err != nil {
		return wire.Errorf(wire.ErrAgentRefused, "%v; stagent refuses connections it cannot trace to a non-agent process (ADR 0004)", err)
	}
	if h := firstAgent(lineage); h != "" {
		return wire.Errorf(wire.ErrAgentRefused, "stagent refuses connections from processes started by a coding agent (%s); run this command in your own terminal (ADR 0004)", h)
	}
	if pid := lineage[0].PID; g.Sandboxed != nil && g.Sandboxed(pid) {
		return wire.Errorf(wire.ErrAgentRefused, "stagent refuses connections from processes in a macOS sandbox (pid %d), as a coding agent's commands run; run this command in your own terminal (ADR 0004)", pid)
	}
	return nil
}
