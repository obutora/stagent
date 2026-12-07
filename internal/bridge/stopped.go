package bridge

import (
	"context"
	"encoding/json"
	"os"
	"regexp"
	"time"

	"github.com/obutora/stagent/internal/harness"
	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/wire"
)

// stoppedCallWait bounds each daemon call of stopped.resume and
// stopped.restore.
const stoppedCallWait = 10 * time.Second

// conversationIDPattern is what a conversation id must look like to be
// resumed.
var conversationIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func (b *Bridge) stoppedResume(m *wire.Msg) {
	var p wire.StoppedResumeParams
	if err := rpc.Decode(m, &p); err != nil {
		b.replyResult(m.ID, nil, err)
		return
	}
	res, err := b.doStoppedResume(p)
	b.replyResult(m.ID, res, err)
}

func (b *Bridge) stoppedRestore(m *wire.Msg) {
	var p wire.StoppedRestoreParams
	if err := rpc.Decode(m, &p); err != nil {
		b.replyResult(m.ID, nil, err)
		return
	}
	res, err := b.doStoppedRestore(p)
	b.replyResult(m.ID, res, err)
}

// stoppedStart is a stopped agent or shell the daemon claimed for the new
// session id; fail releases the claim and returns err.
type stoppedStart struct {
	id         string
	cols, rows int
	res        wire.StoppedClaimResult
	fail       func(err error) (*wire.StoppedResumeResult, error)
}

// claimStopped checks a start of stopped agent or shell p.ID and has the
// daemon claim it (stopped.claim) for a new session id.
func (b *Bridge) claimStopped(method string, p wire.StoppedResumeParams, shellOnly bool) (*stoppedStart, error) {
	// Its holder would start, refuse this bridge and keep running out of
	// reach (ADR 0004).
	if werr := b.agentRefusal(); werr != nil {
		return nil, werr
	}
	if !wire.StoppedAgentsServedOn(b.goos) {
		return nil, wire.Errorf(wire.ErrUnsupported, "%s: stopped agents and shells are kept on Linux and macOS only", method)
	}
	cols, rows, err := termSize(method, p.Cols, p.Rows)
	if err != nil {
		return nil, err
	}
	if p.ID == "" {
		return nil, wire.Errorf(wire.ErrBadRequest, "%s: id is empty", method)
	}
	if _, err := addEnv(method, nil, p.Env); err != nil {
		return nil, err
	}
	dc, err := b.daemonConn(b.dialDaemon)
	if err != nil {
		return nil, upstreamError(err, wire.Errorf(wire.ErrUnavailable, "daemon: %v", err))
	}
	b.rewatch(dc)
	st := &stoppedStart{id: wire.NewSessionID(), cols: cols, rows: rows}
	claim := wire.StoppedClaimParams{ID: p.ID, SessionID: st.id, ShellOnly: shellOnly}
	ctx, cancel := context.WithTimeout(b.ctx, stoppedCallWait)
	err = dc.c.Call(ctx, wire.MethodStoppedClaim, claim, &st.res)
	cancel()
	if err != nil {
		return nil, err
	}
	st.fail = func(err error) (*wire.StoppedResumeResult, error) {
		ctx, cancel := context.WithTimeout(b.ctx, stoppedCallWait)
		defer cancel()
		var none struct{}
		dc.c.Call(ctx, wire.MethodStoppedUnclaim, claim, &none)
		return nil, err
	}
	return st, nil
}

// doStoppedResume continues a stopped agent's conversation in a new kept
// shell: a session in the agent's cwd, tied to its task, whose shell runs
// the harness's resume command and then the login shell. The daemon's
// stopped.claim reserves the stopped agent for the new session first and
// answers the live session instead when one already carries the
// conversation (nothing starts). It runs on the spawn queue.
func (b *Bridge) doStoppedResume(p wire.StoppedResumeParams) (*wire.StoppedResumeResult, error) {
	const method = wire.MethodStoppedResume
	st, err := b.claimStopped(method, p, false)
	if err != nil {
		return nil, err
	}
	if st.res.Session != nil {
		return &wire.StoppedResumeResult{Session: *st.res.Session, Existed: true}, nil
	}
	a := st.res.Agent
	if a == nil {
		return st.fail(wire.Errorf(wire.ErrBadRequest, "%s: %s is not a stopped agent", method, p.ID))
	}
	argv, ok := harness.ResumeArgv(a.Harness, a.ConversationID)
	if !ok || !conversationIDPattern.MatchString(a.ConversationID) {
		return st.fail(wire.Errorf(wire.ErrBadRequest, "%s: cannot resume conversation %q of %s", method, a.ConversationID, a.Harness))
	}
	if fi, err := os.Stat(a.Cwd); err != nil || !fi.IsDir() {
		return st.fail(wire.Errorf(wire.ErrBadRequest, "%s: cwd %q is not a directory", method, a.Cwd))
	}
	env := ensureOnPath(b.sessionEnv(), argv[0], b.l.Home)
	if env, err = addEnv(method, env, p.Env); err != nil {
		return st.fail(err)
	}
	// The user stays in a kept shell when the agent exits.
	command := wire.KeptShellCommand(shellCommand(env)[0], argv)
	s, err := b.startSession(st.id, command, a.Cwd, st.cols, st.rows, env, a.TaskID)
	if err != nil {
		return st.fail(err)
	}
	// The daemon gives the session the agent's nickname as it registers;
	// the holder's answer does not have it yet.
	s.Nickname = a.Nickname
	return &wire.StoppedResumeResult{Session: *s}, nil
}

// doStoppedRestore brings a stopped shell back in a new kept shell where
// the daemon's stopped.claim says (its directory, or its program's),
// tied to its task, running the program the claim hands out (the rules
// trust it and it was not tried) and then the login shell. It runs on the
// spawn queue.
func (b *Bridge) doStoppedRestore(p wire.StoppedRestoreParams) (*wire.StoppedResumeResult, error) {
	const method = wire.MethodStoppedRestore
	st, err := b.claimStopped(method, p.StoppedResumeParams, p.ShellOnly)
	if err != nil {
		return nil, err
	}
	if st.res.Session != nil {
		return &wire.StoppedResumeResult{Session: *st.res.Session, Existed: true}, nil
	}
	sh := st.res.Shell
	if sh == nil {
		return st.fail(wire.Errorf(wire.ErrBadRequest, "%s: %s is not a stopped shell", method, p.ID))
	}
	var program []string
	if sh.Program != nil {
		program = sh.Program.Command
	}
	env := b.shellBrowser(b.sessionEnv())
	if len(program) > 0 {
		env = ensureOnPath(env, program[0], b.l.Home)
	}
	if env, err = addEnv(method, env, p.Env); err != nil {
		return st.fail(err)
	}
	s, err := b.startSession(st.id, wire.RestoreCommand(sh.Shell, program), sh.Cwd, st.cols, st.rows, env, sh.TaskID)
	if err != nil {
		return st.fail(err)
	}
	s.Nickname = sh.Nickname
	return &wire.StoppedResumeResult{Session: *s}, nil
}

// attachRestored answers session.attach m of session id, whose holder is
// gone, with an attach to the session id lives on as: the one a restore
// or resume already started for it, or a new one restoring it when it is
// a stopped shell (stopped.restore, its rules and its claim). The result
// names that session and its stream starts afresh. It reports whether it
// answered m; false leaves it to the caller (nothing to attach to).
func (b *Bridge) attachRestored(id string, m *wire.Msg) bool {
	var p wire.AttachParams
	if rpc.Decode(m, &p) != nil {
		return false
	}
	res, err := b.doStoppedRestore(wire.StoppedRestoreParams{StoppedResumeParams: wire.StoppedResumeParams{ID: id}})
	if err != nil {
		return false
	}
	to := res.Session.ID
	c, err := b.holderConn(to)
	if err != nil {
		return false
	}
	p.ID, p.Since = to, nil
	params, err := json.Marshal(p)
	if err != nil {
		return false
	}
	lost := wire.Errorf(wire.ErrNotFound, "session %s: holder went away", to)
	done := make(chan struct{})
	c.Go(m.Method, params, func(resp *wire.Msg) {
		defer close(done)
		switch {
		case resp == nil:
			b.out.ReplyError(m.ID, lost)
		case resp.Error != nil:
			b.relayResponse(m.ID, resp)
		default:
			var r wire.AttachResult
			if err := json.Unmarshal(resp.Result, &r); err != nil {
				b.out.ReplyError(m.ID, wire.Errorf(wire.ErrInternal, "session %s: attach result: %v", to, err))
				return
			}
			r.ID = to
			b.out.Reply(m.ID, r)
		}
	})
	<-done
	return true
}
