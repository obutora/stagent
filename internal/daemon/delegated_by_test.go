//go:build !windows

package daemon

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/wire"
)

func (e *delegEnv) session(id string) wire.Session {
	e.t.Helper()
	var res wire.SessionsListResult
	call(e.t, e.app, wire.MethodSessionsList, struct{}{}, &res)
	for _, s := range res.Sessions {
		if s.ID == id {
			return s
		}
	}
	e.t.Fatalf("no session %s", id)
	return wire.Session{}
}

// approveShared approves request id and registers its child session, held
// by holderPID, the way its holder would.
func (e *delegEnv) approveShared(id string, holderPID int) string {
	e.t.Helper()
	res, err := e.answer(id, true)
	if err != nil {
		e.t.Fatal(err)
	}
	<-e.spawns
	child := res.Delegation.Child.SessionID
	cs := testSession(child)
	cs.HolderPID, cs.Cwd = holderPID, e.cwd
	e.register(cs)
	e.awaitState(id, wire.DelegationRunning)
	return child
}

// A delegated child session carries its parent (the request, the parent's
// session, conversation and harness); a child that delegates in turn is
// its grandchild's parent, so the chain follows back to the first agent.
// Sessions not started by a delegation carry none, whatever the holder
// sends.
func TestDelegatedByNested(t *testing.T) {
	e := startDelegationDaemon(t, fastConfig(), []string{"claude"})
	id := e.mustOpen(shared("plan")).DelegationID
	child := e.approveShared(id, 1000)
	want := wire.DelegatedBy{DelegationID: id, ConversationRef: wire.ConversationRef{SessionID: sid, ConversationID: "conv-1", Harness: wire.HarnessClaude}}
	if got := e.session(child).DelegatedBy; got == nil || *got != want {
		t.Fatalf("child delegated_by %+v, want %+v", got, want)
	}
	if got := e.session(sid).DelegatedBy; got != nil {
		t.Fatalf("parent delegated_by %+v", got)
	}

	sub, err := e.open(1200, shared("part"))
	if err != nil {
		t.Fatal(err)
	}
	grand := e.approveShared(sub.DelegationID, 0)
	got := e.session(grand).DelegatedBy
	if got == nil || got.DelegationID != sub.DelegationID || got.SessionID != child || got.Harness != wire.HarnessClaude {
		t.Fatalf("grandchild delegated_by %+v", got)
	}

	forged := testSession("s-forged")
	forged.DelegatedBy = &want
	e.register(forged)
	if got := e.session("s-forged").DelegatedBy; got != nil {
		t.Fatalf("forged delegated_by kept: %+v", got)
	}
}

// A closed request stays past its 7 days while its child's session lives,
// so the child keeps its delegated_by, also when its holder registers again
// after a daemon restart; once the child's session ended it goes.
func TestDelegatedByKeptWhileChildLives(t *testing.T) {
	e := startDelegationDaemon(t, fastConfig(), []string{"claude"})
	id := e.mustOpen(shared("plan")).DelegationID
	e.completeChild(id, "Done.")
	child := e.awaitState(id, wire.DelegationCompleted).Child.SessionID

	e.after(8 * 24 * time.Hour)
	if _, err := e.get(id); err != nil {
		t.Fatalf("closed 8 days ago, child alive: %v", err)
	}
	e.stop()
	e2 := startDaemonAt(t, fastConfig(), Options{Now: e.clock.Now})
	cs := testSession(child)
	cs.HolderPID = 0
	h := e2.register(cs)
	c, _ := e2.client()
	var list wire.SessionsListResult
	call(t, c, wire.MethodSessionsList, struct{}{}, &list)
	var got *wire.DelegatedBy
	for _, s := range list.Sessions {
		if s.ID == child {
			got = s.DelegatedBy
		}
	}
	if got == nil || got.DelegationID != id {
		t.Fatalf("child's delegated_by after the restart: %+v", got)
	}

	h.Notify(wire.MethodHolderEnded, wire.ClosedParams{ID: child, ExitCode: 0})
	deadline := time.Now().Add(5 * time.Second)
	for {
		var dl wire.Delegation
		if err := do(c, wire.MethodDelegationGet, wire.DelegationRef{ID: id}, &dl); errCode(err) == wire.ErrNotFound {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("request still kept after its child ended: %+v", dl)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A closed request whose notice never reached its parent (gone) is
// forgotten after 7 days with its notice disposed, which watchers are told
// first.
func TestDelegationForgottenNoticeDisposed(t *testing.T) {
	e := startDelegationDaemon(t, fastConfig(), []string{"claude"})
	id := e.mustOpen(shared("look")).DelegationID
	e.parent.Notify(wire.MethodHolderEnded, wire.ClosedParams{ID: sid, ExitCode: 0})
	if _, err := e.answer(id, false); err != nil {
		t.Fatal(err)
	}
	e.awaitNotice(id, wire.DelegationNoticePending)

	e.after(7 * 24 * time.Hour)
	await(t, e.events, "the notice disposed", func(m *wire.Msg) bool {
		var ch wire.DelegationChangedParams
		return m.Method == wire.NotifyDelegationChanged && json.Unmarshal(m.Params, &ch) == nil &&
			ch.Delegation.ID == id && ch.Delegation.Notice != nil && ch.Delegation.Notice.State == wire.DelegationNoticeDisposed
	})
	if _, err := e.get(id); errCode(err) != wire.ErrNotFound {
		t.Fatalf("7 days after it closed: %v, want %s", err, wire.ErrNotFound)
	}
}
