package daemon

import (
	"context"
	"errors"
	"time"

	"github.com/obutora/stagent/internal/ipc"
	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/wire"
)

// The send gate: the one rule for a message the daemon types into an
// agent on its own, with nobody at the keyboard — a booked resume at reset
// (resume.go, #2102) and the notices of delegated work (#2109). Such a
// message goes only to an agent that is idle (not working, no approval or
// question waiting; resting at its prompt counts as idle) with no menu on
// its screen, and only when nobody went on since the moment it was
// decided: its text must never land on a menu, be cut into a turn that
// runs (typing into a running turn cannot be done safely, #2031), or
// follow a prompt that already did the same. The daemon tells the state,
// the holder tells the menu as it writes the message.

// sendGate is the moment a message was decided: promptSince, a prompt
// submitted after it (a prompt hook: the user, an app, the agent continuing
// by itself), and inputSince, input written into the session after it,
// keep the message back (wire.SendNewerInput). A message nobody booked for
// a time (a delegation notice) waits besides until the agent has rested
// rest in its state and nobody typed into the session for quiet
// (Session.last_input_at): until then the agent counts as busy.
type sendGate struct {
	promptSince int64
	inputSince  int64
	rest, quiet time.Duration
}

// What a delegation notice waits for (sendGate.rest and quiet).
const (
	noticeRest  = 5 * time.Second
	noticeQuiet = 30 * time.Second
)

// readyAt is when s will have rested and been left alone long enough for
// a message under g (unix ms; 0 when g waits for neither).
func (g sendGate) readyAt(s *session) int64 {
	if g.rest == 0 && g.quiet == 0 {
		return 0
	}
	return max(s.s.StateSince+g.rest.Milliseconds(), s.s.LastInputAt+g.quiet.Milliseconds())
}

// sendTimeout bounds the holder's answer to a message: it answers once the
// text is written.
const sendTimeout = 10 * time.Second

// sendBlockLocked is why a message decided at g may not go to s now
// (wire.Send*), "" when it may: a menu is the holder's to tell
// (sendMessage). A waiting state the holder read off the screen is left
// to it too: it may be a menu.
func (d *Daemon) sendBlockLocked(s *session, g sendGate) string {
	switch {
	case s == nil || s.ended || s.s.State == wire.StateExited:
		return wire.SendEnded
	case s.promptAt > g.promptSince || s.s.LastInputAt > g.inputSince:
		return wire.SendNewerInput
	case s.s.State == wire.StateWorking || waitsForUser(s.track.Hook) && !s.restsAtPrompt() || d.firstApprovalLocked(s.s.ID) != nil,
		g.readyAt(s) > d.opts.Now().UnixMilli():
		return wire.SendBusy
	}
	return ""
}

// restsAtPrompt: the hook-derived waiting_input of s is its agent resting
// at its prompt (claude's idle_prompt, a minute after its turn ended), no
// question or dialog waiting.
func (s *session) restsAtPrompt() bool {
	return s.track.Hook == wire.StateWaitingInput && s.track.Question == nil &&
		s.idlePromptAt != 0 && s.idlePromptAt == s.track.HookAt
}

// sendMessage types text into session id as a chat message (paste, then
// Enter) through its holder, outside Daemon.mu, and tells why it was not
// sent ("" when it was): the holder refuses it while a menu is on the
// screen, and drops it when one comes up before it is written
// (wire.SendMenuOpen).
func (d *Daemon) sendMessage(id, text string) string {
	conn, err := ipc.Dial(d.layout.HolderAddr(id), time.Second)
	if err != nil {
		d.logf("daemon: send to %s: %v", id, err)
		return wire.SendFailed
	}
	c := rpc.NewClient(conn, nil)
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	err = c.Call(ctx, wire.MethodSessionInput, wire.InputParams{ID: id, Paste: text, Submit: true}, nil)
	if err == nil {
		return ""
	}
	if we, ok := errors.AsType[*wire.Error](err); ok {
		switch we.Code {
		case wire.ErrMenuOpen:
			return wire.SendMenuOpen
		case wire.ErrSessionEnded, wire.ErrNotFound:
			return wire.SendEnded
		}
	}
	d.logf("daemon: send to %s: %v", id, err)
	return wire.SendFailed
}
