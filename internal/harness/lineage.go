package harness

import (
	"errors"
	"fmt"
	"net"
	"runtime"

	"github.com/obutora/stagent/internal/ipc"
	"github.com/obutora/stagent/internal/ptable"
)

// Ancestor is a process on the way up from a connecting process: its pid
// and, when it is a coding agent (Of), the harness and its argv.
type Ancestor struct {
	PID     int
	Harness string
	Argv    []string
}

// Lineage reads where connections come from: the processes from the
// connecting one up to the top of its tree, so the daemon can tell a
// coding agent's process tree (Guard, ADR 0004) and the agent that made a
// delegation request and the stagent session it runs in (the one whose
// holder_pid is on the way; ADR 0030).
type Lineage struct {
	// PeerPID returns the pid of the process that connected c.
	PeerPID func(c net.Conn) (int, error)
	Table   Table
}

// NewLineage returns the lineage of the host's processes: nil on Windows,
// which keeps the parent pid of a process whose parent exited, so parents
// cannot be told reliably.
func NewLineage() *Lineage {
	if runtime.GOOS == "windows" {
		return nil
	}
	return &Lineage{PeerPID: ipc.PeerPID, Table: Table{Process: ptable.Process, Argv: ptable.Argv}}
}

// Trace returns the ancestry of the process that connected c, itself
// first. It fails when that cannot be read: the connecting process is not
// known, or its ancestry (see Ancestry).
func (l *Lineage) Trace(c net.Conn) ([]Ancestor, error) {
	pid, err := l.PeerPID(c)
	if err == nil && pid <= 0 {
		err = errors.New("no pid") // Linux: the peer's pid namespace is not ours
	}
	if err != nil {
		return nil, fmt.Errorf("cannot tell which process connected (%w)", err)
	}
	return l.ancestry(pid)
}

// ancestry is the Ancestry of pid, its failure naming pid.
func (l *Lineage) ancestry(pid int) ([]Ancestor, error) {
	anc, err := l.Table.Ancestry(pid)
	if err != nil {
		return nil, fmt.Errorf("%w (pid %d)", err, pid)
	}
	return anc, nil
}

// Ancestry returns pid and its ancestors, pid first, up to the first one
// whose parent cannot be read (another user's, pid 1's parent). It fails
// when pid exited, the ancestry is deeper than maxAncestry, or kept
// changing while it was read.
//
// An ancestor that cannot be read while its child is still there with the
// same parent ends the walk: it runs as another user, or is hidden like one
// (Linux's hidepid), and an agent runs as stagent's user — the only user
// ipc lets connect. When the child is gone or has a new parent instead,
// an ancestor exited meanwhile, and the walk starts again from pid along
// the new parents (up to a sandbox's subreaper).
func (t Table) Ancestry(pid int) ([]Ancestor, error) {
	for range maxWalks {
		out, again, err := t.ancestry(pid)
		if !again {
			return out, err
		}
	}
	return nil, errUnstable
}

// ancestry is one walk of Ancestry; again asks for another.
func (t Table) ancestry(pid int) (out []Ancestor, again bool, err error) {
	p, ok := t.Process(pid)
	if !ok {
		return nil, false, errGone
	}
	for range maxAncestry {
		a := Ancestor{PID: p.PID}
		argv, err := t.Argv(p.PID)
		if err != nil {
			// An agent run by an interpreter is told by its argv. One that
			// cannot be read of a process still there with the same parent
			// is another user's (macOS) and leaves the name; one that
			// exited or was reparented meanwhile walks again.
			if now, still := t.Process(p.PID); !still || now.PPID != p.PPID {
				return nil, true, nil
			}
		}
		if h := Of(p.Name, argv); h != "" {
			a.Harness, a.Argv = h, argv
		}
		out = append(out, a)
		if p.PPID <= 0 || p.PPID == p.PID {
			return out, false, nil
		}
		parent, found := t.Process(p.PPID)
		if !found {
			if now, still := t.Process(p.PID); still && now.PPID == p.PPID {
				return out, false, nil
			}
			return nil, true, nil
		}
		p = parent
	}
	return nil, false, errTooDeep
}
