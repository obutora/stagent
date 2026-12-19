package holder

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/obutora/stagent/internal/wire"
)

// The holder answers a program's status query, reports its records and the
// state they make to the daemon, and drops a done record once the user
// types into the session.
func TestProgramStatusReachesTheDaemon(t *testing.T) {
	l := isolate(t)
	d := startFakeDaemon(t, l)
	id, done := startDetached(t, l, 80, 24, "sh", "-c", `stty -echo; printf '\033]7501;?\033\\'
IFS= read -r r; printf '<%s>' "$r" | tr '\033' '~'
printf '\033]7501;state=blocked:kind=permission:app=terraform\033\\'; read x
printf '\033]7501;state=done:app=terraform\033\\'; read y; read z`)
	c := dialHolder(t, l, id)
	call := func(method string, params any) {
		t.Helper()
		if err := c.call(t, method, params, nil); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
	}
	typed := func(text string) {
		t.Helper()
		call(wire.MethodSessionInput, wire.InputParams{ID: id, Text: text, Submit: true})
	}
	fromOut, from := 0, 0
	// Records and the state they make may come in one patch or two.
	await := func(what string, rec func(*wire.ProgramStatus) bool, state, source string) {
		t.Helper()
		var got wire.SessionPatch
		d.waitFor(t, &from, what, isPatch(func(p wire.SessionPatch) bool {
			got = p
			return p.Program != nil && rec(p.Program)
		}))
		if got.State != nil && *got.State == state && *got.StateSource == source {
			return
		}
		d.waitFor(t, &from, what+": "+state+"/"+source, isPatch(func(p wire.SessionPatch) bool {
			return p.State != nil && *p.State == state && *p.StateSource == source
		}))
	}
	var zero int64
	call(wire.MethodSessionAttach, wire.AttachParams{ID: id, Mode: wire.AttachRaw, Since: &zero})

	// The answer is queued as input before the query reaches a client, so
	// an Enter typed once the query is seen comes after it, however slowly
	// the shell starts (Windows).
	out := c.outputUntil(t, &fromOut, "\x1b]7501;?")
	typed("")
	out = append(out, c.outputUntil(t, &fromOut, ">")...)
	if want := "<~]7501;?:states=idle,working,done,blocked,error:kinds=permission,question,auth~\\>"; !bytes.Contains(out, []byte(want)) {
		t.Fatalf("the program read %q, want the answer %q", out, want)
	}
	await("blocked record", func(p *wire.ProgramStatus) bool {
		return p.Root != nil && p.Root.State == wire.ProgramBlocked && p.Root.Kind == wire.ProgramKindPermission && p.Root.App == "terraform"
	}, wire.StateNeedsApproval, wire.SourceProgram)

	typed("x")
	await("done record", func(p *wire.ProgramStatus) bool {
		return p.Root != nil && p.Root.State == wire.ProgramDone
	}, wire.StateIdle, wire.SourceProgram)

	typed("y") // seen
	await("records gone", (*wire.ProgramStatus).Empty, wire.StateWorking, wire.SourceActivity)
	typed("z")
	waitExit(t, done)
}

// A shell command's end (OSC 133 C … D) reaches the daemon with its exit
// code and how long it ran. The holder times C to D as it reads them, so
// the duration can fall a few ms short of the sleep (C read late, D read
// at once: 199 on a fast Linux box); the check leaves that slack.
func TestCommandEndReachesTheDaemon(t *testing.T) {
	l := isolate(t)
	d := startFakeDaemon(t, l)
	_, done := startDetached(t, l, 80, 24, "sh", "-c", `printf '\033]133;A\007$ \033]133;C\007'; sleep 0.3
printf '\033]133;D;3\007\033]133;A\007$ '`)
	from := 0
	m := d.waitFor(t, &from, "holder.command_done", func(m *wire.Msg) bool { return m.Method == wire.MethodHolderCommandDone })
	var p wire.HolderCommandDoneParams
	json.Unmarshal(m.Params, &p)
	if p.ExitCode == nil || *p.ExitCode != 3 || p.DurationMs < 200 {
		t.Fatalf("command_done %+v (exit %v)", p, p.ExitCode)
	}
	waitExit(t, done)
}
