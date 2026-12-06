package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/ipc"
	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/transcript"
	"github.com/obutora/stagent/internal/usage"
	"github.com/obutora/stagent/internal/wire"
)

// resumeEnv is a daemon whose resume tick is short, on a fake clock that
// starts at the real time (the holder's input times are real), with every
// harness's transcripts under home.
type resumeEnv struct {
	*testEnv
	clk   *fakeClock
	home  string
	roots transcript.Roots
}

func startResume(t *testing.T) *resumeEnv {
	t.Helper()
	home := t.TempDir()
	clk := &fakeClock{t: time.Now().Truncate(time.Second)}
	roots := transcript.Roots{
		wire.HarnessClaude:      filepath.Join(home, "claude", "projects"),
		wire.HarnessCodex:       filepath.Join(home, "codex"),
		wire.HarnessOmp:         filepath.Join(home, "omp"),
		wire.HarnessAntigravity: filepath.Join(home, "agy"),
	}
	cfg := fastConfig()
	cfg.Notify.Lang = wire.LangJa
	e := startDaemon(t, cfg, resumeOptions(clk, roots))
	return &resumeEnv{testEnv: e, clk: clk, home: home, roots: roots}
}

func resumeOptions(clk *fakeClock, roots transcript.Roots) Options {
	return Options{Now: clk.Now, Roots: roots, ResumeTick: 20 * time.Millisecond}
}

// restart stops the daemon and starts another one on the same home.
func (e *resumeEnv) restart() {
	e.stop()
	cfg := fastConfig()
	cfg.Notify.Lang = wire.LangJa
	e.testEnv = startDaemonAt(e.t, cfg, resumeOptions(e.clk, e.roots))
}

// holderInputs serves session id's holder socket: every session.input it
// gets lands in the channel, answered with reply's error.
func (e *testEnv) holderInputs(id string, reply func() error) chan wire.InputParams {
	e.t.Helper()
	ln, err := ipc.Listen(e.layout.HolderAddr(id))
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { ln.Close() })
	ch := make(chan wire.InputParams, 16)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go rpc.Serve(context.Background(), c, func(_ context.Context, _ *rpc.Conn, m *wire.Msg) (any, error) {
				if m.Method != wire.MethodSessionInput {
					return struct{}{}, nil
				}
				var p wire.InputParams
				json.Unmarshal(m.Params, &p)
				ch <- p
				if err := reply(); err != nil {
					return nil, err
				}
				return struct{}{}, nil
			})
		}
	}()
	return ch
}

func sent() error { return nil }

func (e *resumeEnv) hook(harness, event, id string, payload map[string]any) {
	e.t.Helper()
	if payload == nil {
		payload = map[string]any{}
	}
	payload["hook_event_name"] = event
	b, _ := json.Marshal(payload)
	hc, reply := e.hookAsync(wire.HookEventParams{Harness: harness, Event: event, SessionID: id, Payload: b})
	defer hc.Close()
	answered(e.t, reply, event)
}

// writeLines puts lines into the transcript at path (created with its
// directories), appending.
func writeLines(t *testing.T, path string, lines ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, l := range lines {
		f.WriteString(l + "\n")
	}
}

func claudeLimitLine(kind string, resetSec int64) string {
	return `{"type":"assistant","isApiErrorMessage":true,"error":"rate_limit","apiErrorStatus":429,"apiError":"usage_limit_reached",` +
		`"apiErrorParams":{"rate_limit_info":{"status":"rejected","rateLimitType":"` + kind + `","resetsAt":` + strconv.FormatInt(resetSec, 10) + `}},` +
		`"message":{"role":"assistant","content":[{"type":"text","text":"You've hit your session limit"}]}}`
}

// claudeLimitStop runs a claude turn that hits its five hours, reset in an
// hour, and returns the reset (unix ms).
func (e *resumeEnv) claudeLimitStop(id string, events chan *wire.Msg) int64 {
	e.t.Helper()
	reset := e.clk.Now().Add(time.Hour).Unix()
	path := filepath.Join(e.roots[wire.HarnessClaude], "-w", id+".jsonl")
	e.hook(wire.HarnessClaude, hookUserPromptSubmit, id, map[string]any{"prompt": "build it", "transcript_path": path})
	writeLines(e.t, path, `{"type":"user","message":{"role":"user","content":"build it"}}`, claudeLimitLine("five_hour", reset))
	e.hook(wire.HarnessClaude, hookStopFailure, id, map[string]any{"error": "rate_limit", "transcript_path": path, "last_assistant_message": "You've hit your session limit"})
	sessionUpdate(e.t, events, "limit stop", id, func(s wire.Session) bool {
		return s.LimitStop != nil && s.LimitStop.Window == wire.UsageWindowFiveHour && s.LimitStop.ResetsAt == reset*1000 && s.State == wire.StateIdle
	})
	return reset * 1000
}

func resumeAt(t *testing.T, c *rpc.Client, id string, at int64) wire.ResumeBooking {
	t.Helper()
	var b wire.ResumeBooking
	call(t, c, wire.MethodSessionResumeAt, wire.ResumeAtParams{ID: id, At: at}, &b)
	return b
}

// noInput fails when the holder gets a message within a few ticks.
func noInput(t *testing.T, inputs chan wire.InputParams, what string) {
	t.Helper()
	select {
	case p := <-inputs:
		t.Fatalf("%s: sent %+v", what, p)
	case <-time.After(200 * time.Millisecond):
	}
}

func nextInput(t *testing.T, inputs chan wire.InputParams, what string) wire.InputParams {
	t.Helper()
	select {
	case p := <-inputs:
		return p
	case <-time.After(5 * time.Second):
		t.Fatalf("%s: nothing sent", what)
	}
	return wire.InputParams{}
}

// A claude turn stopped by its five hours shows the window and its reset;
// a booking without a time sends the language's "continue" as a chat
// message two minutes after the reset (claude goes first by itself), not
// before; the next prompt drops the stop and the booking's result.
func TestClaudeLimitStopResumesAtReset(t *testing.T) {
	e := startResume(t)
	c, events := e.client()
	call(t, c, wire.MethodWatch, wire.WatchParams{}, nil)
	inputs := e.holderInputs(sid, sent)
	e.register(testSession(sid))

	if err := callErr(c, wire.MethodSessionResumeAt, wire.ResumeAtParams{ID: sid}, nil); errCode(err) != wire.ErrBadRequest {
		t.Fatalf("booking a session that did not stop: %v, want %s", err, wire.ErrBadRequest)
	}
	reset := e.claudeLimitStop(sid, events)

	if err := callErr(c, wire.MethodSessionResumeAt, wire.ResumeAtParams{ID: sid, At: reset - 1}, nil); errCode(err) != wire.ErrBadRequest {
		t.Errorf("booking before the reset: %v, want %s", err, wire.ErrBadRequest)
	}
	if err := callErr(c, wire.MethodSessionResumeAt, wire.ResumeAtParams{ID: "00000000000000ff"}, nil); errCode(err) != wire.ErrNotFound {
		t.Errorf("booking an unknown session: %v, want %s", err, wire.ErrNotFound)
	}
	b := resumeAt(t, c, sid, 0)
	if want := reset + (2 * time.Minute).Milliseconds(); b.State != wire.ResumeBooked || b.At != want {
		t.Fatalf("booking %+v, want booked at %d", b, want)
	}
	sessionUpdate(t, events, "booked", sid, func(s wire.Session) bool {
		return s.Resume != nil && s.Resume.State == wire.ResumeBooked && s.Resume.At == b.At
	})

	e.clk.Set(time.UnixMilli(reset + time.Minute.Milliseconds()))
	noInput(t, inputs, "before the booking's time")

	e.clk.Set(time.UnixMilli(b.At))
	if p := nextInput(t, inputs, "at the booking's time"); p.ID != sid || p.Paste != "続けて" || !p.Submit || p.Text != "" {
		t.Fatalf("sent %+v, want the chat message 続けて", p)
	}
	sessionUpdate(t, events, "sent", sid, func(s wire.Session) bool {
		return s.Resume != nil && s.Resume.State == wire.ResumeSent && s.Resume.Reason == "" && s.LimitStop != nil
	})
	noInput(t, inputs, "after it was sent")

	e.hook(wire.HarnessClaude, hookUserPromptSubmit, sid, map[string]any{"prompt": "続けて"})
	sessionUpdate(t, events, "next prompt", sid, func(s wire.Session) bool { return s.LimitStop == nil && s.Resume == nil })
}

// At its time a booking is not sent, and is notified (reason resume) with
// why, when the agent is waiting on an approval, a menu is on its screen
// (the holder refuses the message), someone went on — a prompt since the
// stop, claude's own continuing included, or input typed after the booking
// — or the session ended.
func TestResumeNotSent(t *testing.T) {
	for _, tc := range []struct {
		name   string
		menu   bool
		before func(e *resumeEnv, h *rpc.Client, b wire.ResumeBooking)
		reason string
		input  bool // the holder was asked to write it
	}{
		{name: "approval waiting", reason: wire.SendBusy, before: func(e *resumeEnv, _ *rpc.Client, _ wire.ResumeBooking) {
			e.hook(wire.HarnessClaude, hookNotification, sid, map[string]any{"notification_type": "permission_prompt", "message": "Claude needs your permission to use Bash"})
		}},
		{name: "menu open", menu: true, reason: wire.SendMenuOpen, input: true},
		{name: "claude went on by itself", reason: wire.SendNewerInput, before: func(e *resumeEnv, _ *rpc.Client, b wire.ResumeBooking) {
			// Right after the reset, before the booking's time.
			e.clk.Set(time.UnixMilli(b.At - time.Minute.Milliseconds()))
			e.hook(wire.HarnessClaude, hookUserPromptSubmit, sid, map[string]any{"prompt": "Your claude.ai usage limit has reset. Continue the task."})
		}},
		{name: "typed after booking", reason: wire.SendNewerInput, before: func(_ *resumeEnv, h *rpc.Client, b wire.ResumeBooking) {
			h.Notify(wire.MethodHolderUpdate, wire.SessionPatch{ID: sid, LastInputAt: ptr(b.BookedAt + 1), Title: ptr("typed")})
		}},
		{name: "session ended", reason: wire.SendEnded, before: func(_ *resumeEnv, h *rpc.Client, _ wire.ResumeBooking) {
			h.Notify(wire.MethodHolderEnded, wire.ClosedParams{ID: sid, ExitCode: 0})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := startResume(t)
			c, events := e.client()
			call(t, c, wire.MethodWatch, wire.WatchParams{}, nil)
			inputs := e.holderInputs(sid, func() error {
				if tc.menu {
					return wire.Errorf(wire.ErrMenuOpen, "a menu is on the screen")
				}
				return nil
			})
			h := e.register(testSession(sid))
			e.claudeLimitStop(sid, events)
			b := resumeAt(t, c, sid, 0)
			if tc.before != nil {
				tc.before(e, h, b)
			}
			e.clk.Set(time.UnixMilli(b.At))

			m := await(t, events, "notification", notificationWith(wire.ReasonResume))
			_, n := decodeEvent[wire.NotificationData](t, m)
			if want := resumePhraseJa[tc.reason]; n.Body != want || n.Level != wire.LevelWarn || n.SessionID != sid {
				t.Errorf("notification %+v, want body %q warn for %s", n, want, sid)
			}
			if tc.reason != wire.SendEnded {
				sessionUpdate(t, events, "failed", sid, func(s wire.Session) bool {
					return s.Resume != nil && s.Resume.State == wire.ResumeFailed && s.Resume.Reason == tc.reason
				})
			}
			if tc.input {
				nextInput(t, inputs, "asked of the holder")
			} else {
				noInput(t, inputs, "not sent")
			}
		})
	}
}

// The bodies of the resume notification in Japanese, by reason.
var resumePhraseJa = map[string]string{
	wire.SendBusy:       "リセットで続けられませんでした: agent が作業中でした",
	wire.SendMenuOpen:   "リセットで続けられませんでした: 画面にメニューが開いています",
	wire.SendNewerInput: "リセットで続けませんでした: 先に続きが始まっていました",
	wire.SendEnded:      "リセットで続けられませんでした: セッションが終了しました",
}

// A cancelled booking is not sent.
func TestResumeCancel(t *testing.T) {
	e := startResume(t)
	c, events := e.client()
	call(t, c, wire.MethodWatch, wire.WatchParams{}, nil)
	inputs := e.holderInputs(sid, sent)
	e.register(testSession(sid))
	e.claudeLimitStop(sid, events)
	b := resumeAt(t, c, sid, 0)
	call(t, c, wire.MethodSessionResumeCancel, wire.SessionRef{ID: sid}, nil)
	sessionUpdate(t, events, "cancelled", sid, func(s wire.Session) bool { return s.Resume == nil && s.LimitStop != nil })
	e.clk.Set(time.UnixMilli(b.At + 1000))
	noInput(t, inputs, "cancelled")
}

// A booking whose time came while the daemon was down is sent once, when
// its session registers with the restarted daemon; a later restart does
// not send it again.
func TestResumeAfterRestartSentOnce(t *testing.T) {
	e := startResume(t)
	c, events := e.client()
	call(t, c, wire.MethodWatch, wire.WatchParams{}, nil)
	inputs := e.holderInputs(sid, sent)
	e.register(testSession(sid))
	e.claudeLimitStop(sid, events)
	b := resumeAt(t, c, sid, 0)

	e.restart()
	e.clk.Set(time.UnixMilli(b.At + time.Hour.Milliseconds()))
	c2, events2 := e.client()
	call(t, c2, wire.MethodWatch, wire.WatchParams{}, nil)
	e.register(testSession(sid))
	if p := nextInput(t, inputs, "after the restart"); p.Paste != "続けて" {
		t.Fatalf("sent %+v", p)
	}
	sessionUpdate(t, events2, "sent", sid, func(s wire.Session) bool { return s.Resume != nil && s.Resume.State == wire.ResumeSent })

	e.restart()
	e.register(testSession(sid))
	noInput(t, inputs, "after a second restart")
}

// Codex sends no hook when a usage limit refuses its turn: the daemon
// finds the stop in the session's rollout as it grows, with the window at
// 100%, and the turn's working ends.
func TestCodexLimitStopFromRollout(t *testing.T) {
	e := startResume(t)
	c, events := e.client()
	call(t, c, wire.MethodWatch, wire.WatchParams{}, nil)
	ws := testSession(sid)
	ws.Harness, ws.Command = wire.HarnessCodex, []string{"codex"}
	e.register(ws)
	path := filepath.Join(e.roots[wire.HarnessCodex], "sessions", "2026", "12", "06", "rollout-x.jsonl")
	writeLines(t, path, `{"timestamp":"2026-12-06T00:00:00.000Z","type":"session_meta","payload":{"id":"conv-1","cwd":"/w"}}`)
	e.hook(wire.HarnessCodex, hookUserPromptSubmit, sid, map[string]any{"session_id": "conv-1", "transcript_path": path, "prompt": "go"})
	sessionUpdate(t, events, "working", sid, func(s wire.Session) bool { return s.State == wire.StateWorking })
	time.Sleep(100 * time.Millisecond) // the rollout is read from its end on

	reset := e.clk.Now().Add(3 * time.Hour).Unix()
	writeLines(t, path,
		`{"timestamp":"2026-12-06T00:00:01.000Z","type":"event_msg","payload":{"type":"token_count","info":null,"rate_limits":{"limit_id":"codex","primary":{"used_percent":100.0,"window_minutes":300,"resets_at":`+strconv.FormatInt(reset, 10)+`},"secondary":{"used_percent":30.0,"window_minutes":10080,"resets_at":`+strconv.FormatInt(reset+86400, 10)+`}}}}`,
		`{"timestamp":"2026-12-06T00:00:01.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t","error":{"message":"You've hit your usage limit.","codex_error_info":"usage_limit_exceeded"}}}`)
	sessionUpdate(t, events, "limit stop", sid, func(s wire.Session) bool {
		return s.LimitStop != nil && s.LimitStop.Window == wire.UsageWindowFiveHour && s.LimitStop.ResetsAt == reset*1000 && s.State == wire.StateIdle
	})
	b := resumeAt(t, c, sid, 0)
	if want := reset*1000 + (30 * time.Second).Milliseconds(); b.At != want {
		t.Errorf("booked at %d, want 30 s after the reset %d", b.At, want)
	}
}

// omp tells only the provider whose limit stopped its reply: the window is
// the account's that ran out, found once it is measured; until then the
// stop has no reset and a booking needs a time.
func TestOmpLimitStopWaitsForTheAccountsWindows(t *testing.T) {
	e := startResume(t)
	c, events := e.client()
	call(t, c, wire.MethodWatch, wire.WatchParams{}, nil)
	ws := testSession(sid)
	ws.Harness, ws.Command = wire.HarnessOmp, []string{"omp"}
	e.register(ws)
	path := filepath.Join(e.roots[wire.HarnessOmp], "--w--", "s.jsonl")
	writeLines(t, path, `{"type":"message","message":{"role":"user","content":"go"}}`,
		`{"type":"message","message":{"role":"assistant","provider":"anthropic","model":"claude-opus-5-5","stopReason":"error","errorId":524289,"errorMessage":"limit"}}`)
	e.hook(wire.HarnessOmp, hookStop, sid, map[string]any{"session_id": "s", "transcript_path": path})
	sessionUpdate(t, events, "limit stop without its window", sid, func(s wire.Session) bool {
		return s.LimitStop != nil && s.LimitStop.Window == "" && s.LimitStop.ResetsAt == 0
	})
	if err := callErr(c, wire.MethodSessionResumeAt, wire.ResumeAtParams{ID: sid}, nil); errCode(err) != wire.ErrBadRequest {
		t.Errorf("booking with no reset known: %v, want %s", err, wire.ErrBadRequest)
	}

	reset := e.clk.Now().Add(2 * time.Hour)
	if _, err := e.d.limits.Record(wire.HarnessClaude, "/acct", usage.Measurement{Source: wire.UsageSourceOmpUsage, At: e.clk.Now(), Windows: []usage.Window{
		{ID: wire.UsageWindowFiveHour, UsedPercent: 100, ResetsAt: reset.UnixMilli()},
		{ID: wire.UsageWindowSevenDay, UsedPercent: 60, ResetsAt: reset.Add(48 * time.Hour).UnixMilli()},
	}}); err != nil {
		t.Fatal(err)
	}
	sessionUpdate(t, events, "window found", sid, func(s wire.Session) bool {
		return s.LimitStop != nil && s.LimitStop.Window == wire.UsageWindowFiveHour && s.LimitStop.ResetsAt == reset.UnixMilli()
	})
}

// Antigravity CLI's quota error names no window: the model's quota group
// does (a Gemini model: the plain windows, not Claude and GPT models').
func TestAntigravityLimitStopByModel(t *testing.T) {
	e := startResume(t)
	c, events := e.client()
	call(t, c, wire.MethodWatch, wire.WatchParams{}, nil)
	ws := testSession(sid)
	ws.Harness, ws.Command = wire.HarnessAntigravity, []string{"agy"}
	e.register(ws)
	own, third := e.clk.Now().Add(time.Hour), e.clk.Now().Add(4*time.Hour)
	if _, err := e.d.limits.Record(wire.HarnessAntigravity, "/agy", usage.Measurement{Source: wire.UsageSourceAntigravityUsage, At: e.clk.Now(), Windows: []usage.Window{
		{ID: wire.UsageWindowFiveHour, UsedPercent: 100, ResetsAt: own.UnixMilli()},
		{ID: "five_hour_3p", Label: "Claude and GPT models", UsedPercent: 100, ResetsAt: third.UnixMilli()},
	}}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.roots[wire.HarnessAntigravity], "brain", "conv-a", ".system_generated", "logs", "transcript_full.jsonl")
	writeLines(t, path,
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-4-neon-high","created_at":"2026-12-06T00:00:00Z"}`,
		`{"step_index":2,"type":"ERROR_MESSAGE","status":"ERROR","error":"You have exhausted your quota on this model."}`)
	e.hook(wire.HarnessAntigravity, hookStop, sid, map[string]any{"session_id": "conv-a", "transcript_path": path, "terminationReason": "ERROR"})
	sessionUpdate(t, events, "limit stop", sid, func(s wire.Session) bool {
		return s.LimitStop != nil && s.LimitStop.Window == wire.UsageWindowFiveHour && s.LimitStop.ResetsAt == own.UnixMilli()
	})
}
