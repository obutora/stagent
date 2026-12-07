package daemon

import (
	"testing"
	"time"

	"github.com/obutora/stagent/internal/wire"
)

// A shell command that ran for notify.command_after_s (default 60 s) or
// longer notifies when it ends, as a program's done or error does: a
// failure (exit code other than 0) at warn level with its code in the app.
// Shorter ones do not.
func TestLongCommandNotifiesItsEnd(t *testing.T) {
	e, reqs := pushEnv(t, nil, Options{})
	watcher, events := e.client()
	call(t, watcher, wire.MethodWatch, wire.WatchParams{}, nil)
	h := e.register(shellSession(sid))

	h.Notify(wire.MethodHolderCommandDone, wire.HolderCommandDoneParams{ID: sid, ExitCode: ptr(1), DurationMs: 59_999})
	noReq(t, reqs, "a command under a minute", 300*time.Millisecond)

	h.Notify(wire.MethodHolderCommandDone, wire.HolderCommandDoneParams{ID: sid, ExitCode: ptr(1), DurationMs: 70_000})
	n := noticeOf(t, await(t, events, "failure in-app", notificationWith(reasonTurnComplete)))
	if n.Level != wire.LevelWarn || n.Body != "Stopped with an error: exit 1" {
		t.Fatalf("failure notification %+v", n)
	}
	wantPush(t, reqs, "failure pushed", sid, "Stopped with an error")

	time.Sleep(50 * time.Millisecond) // past notify.debounce_ms
	h.Notify(wire.MethodHolderCommandDone, wire.HolderCommandDoneParams{ID: sid, ExitCode: ptr(0), DurationMs: 60_000})
	n = noticeOf(t, await(t, events, "success in-app", notificationWith(reasonTurnComplete)))
	if n.Level != wire.LevelInfo || n.Body != "Turn complete" {
		t.Fatalf("success notification %+v", n)
	}
	wantPush(t, reqs, "success pushed", sid, "Turn complete")
}

func TestCommandNotificationThresholdIsConfigured(t *testing.T) {
	e, reqs := pushEnv(t, func(c *wire.Config) { c.Notify.CommandAfterS = 5 }, Options{})
	h := e.register(shellSession(sid))
	// No exit code: it ended, whether it failed is unknown.
	h.Notify(wire.MethodHolderCommandDone, wire.HolderCommandDoneParams{ID: sid, DurationMs: 5_000})
	wantPush(t, reqs, "over the configured threshold", sid, "Turn complete")
}

func TestCommandNotificationsTurnOff(t *testing.T) {
	e2, reqs2 := pushEnv(t, func(c *wire.Config) { c.Notify.CommandAfterS = -1 }, Options{})
	h2 := e2.register(shellSession(sid))
	h2.Notify(wire.MethodHolderCommandDone, wire.HolderCommandDoneParams{ID: sid, ExitCode: ptr(1), DurationMs: 3_600_000})
	noReq(t, reqs2, "notifications of commands turned off", 300*time.Millisecond)
}
