package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/obutora/stagent/internal/notify"
	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/wire"
)

func skipWithoutAsks(t *testing.T) {
	t.Helper()
	if !asksServed {
		t.Skip("host questions are served on Linux and macOS only")
	}
}

// askReply is the answer to one ask.open, once it comes.
type askReply struct {
	res wire.AskOpenResult
	err error
}

// askAsync sends ask.open on its own connection, as `stagent ask` does;
// closing the returned client is the caller going away.
func (e *testEnv) askAsync(p wire.AskOpenParams) (*rpc.Client, <-chan askReply) {
	c, _ := e.client()
	out := make(chan askReply, 1)
	go func() {
		var r askReply
		r.err = c.Call(context.Background(), wire.MethodAskOpen, p, &r.res)
		out <- r
	}()
	return c, out
}

func askReplied(t *testing.T, reply <-chan askReply, what string) askReply {
	t.Helper()
	select {
	case r := <-reply:
		return r
	case <-time.After(5 * time.Second):
		t.Fatalf("%s: ask.open not answered", what)
	}
	return askReply{}
}

func notYetReplied(t *testing.T, reply <-chan askReply, what string) {
	t.Helper()
	select {
	case r := <-reply:
		t.Fatalf("%s: ask.open answered early: %+v %v", what, r.res, r.err)
	case <-time.After(50 * time.Millisecond):
	}
}

// askApp is an app watching the host for questions, in the foreground
// (presence.set) when foreground.
func (e *testEnv) askApp(foreground bool) (*rpc.Client, chan *wire.Msg) {
	c, msgs := e.client()
	call(e.t, c, wire.MethodWatch, wire.WatchParams{Ask: true}, nil)
	if foreground {
		call(e.t, c, wire.MethodPresenceSet, wire.PresenceSetParams{Foreground: true}, nil)
	}
	return c, msgs
}

func opened(t *testing.T, msgs chan *wire.Msg, what string) wire.HostAsk {
	t.Helper()
	m := await(t, msgs, what, func(m *wire.Msg) bool { return m.Method == wire.NotifyAskOpened })
	var a wire.HostAsk
	if err := json.Unmarshal(m.Params, &a); err != nil {
		t.Fatal(err)
	}
	return a
}

func closed(t *testing.T, msgs chan *wire.Msg, what string) wire.AskClosed {
	t.Helper()
	m := await(t, msgs, what, func(m *wire.Msg) bool { return m.Method == wire.NotifyAskClosed })
	var c wire.AskClosed
	if err := json.Unmarshal(m.Params, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

// noAskMsg fails when msgs holds a question notification: everything
// sent so far has arrived by the time a later call was answered.
func noAskMsg(t *testing.T, msgs chan *wire.Msg, what string) {
	t.Helper()
	for {
		select {
		case m := <-msgs:
			if strings.HasPrefix(m.Method, "ask.") {
				t.Errorf("%s got %s", what, m.Method)
			}
		default:
			return
		}
	}
}

func deployQuestion() wire.AskOpenParams {
	return wire.AskOpenParams{
		Prompt:  "本番に deploy する？",
		Choices: []string{"yes", "no"},
		From:    wire.AskFrom{Command: "sh ./deploy.sh\x1b[31m", Cwd: "/home/u/app"},
	}
}

// A question goes to every app watching for questions; the first answer
// is the caller's, the other app's question closes, and a second answer
// or one that is not a choice is refused. An app watching without asking
// for questions gets nothing.
func TestAskAnsweredOnce(t *testing.T) {
	skipWithoutAsks(t)
	e := startDaemon(t, fastConfig(), Options{})
	app1, msgs1 := e.askApp(true)
	_, msgs2 := e.askApp(false)
	plain, plainMsgs := e.client()
	call(t, plain, wire.MethodWatch, wire.WatchParams{}, nil)

	_, reply := e.askAsync(deployQuestion())
	a := opened(t, msgs1, "first app")
	if a2 := opened(t, msgs2, "second app"); a2.ID != a.ID {
		t.Fatalf("the apps got %s and %s", a.ID, a2.ID)
	}
	if !wire.ValidAskID(a.ID) || a.Prompt != "本番に deploy する？" || strings.Join(a.Choices, ",") != "yes,no" {
		t.Fatalf("opened %+v", a)
	}
	if a.From.Command != "sh ./deploy.sh [31m" || a.From.Cwd != "/home/u/app" {
		t.Fatalf("from %+v: control characters must not reach the app", a.From)
	}
	if a.OpenedAt == 0 || a.ExpiresAt-a.OpenedAt < 599_000 || a.ExpiresAt-a.OpenedAt > 600_000 {
		t.Fatalf("opened_at %d expires_at %d: want the default timeout, 10 minutes", a.OpenedAt, a.ExpiresAt)
	}
	var list wire.AskListResult
	call(t, app1, wire.MethodAskList, nil, &list)
	if len(list.Asks) != 1 || list.Asks[0].ID != a.ID {
		t.Fatalf("ask.list %+v", list)
	}
	notYetReplied(t, reply, "before an answer")

	if err := callErr(app1, wire.MethodAskAnswer, wire.AskAnswerParams{ID: a.ID, Choice: "maybe"}, nil); errCode(err) != wire.ErrBadRequest {
		t.Fatalf("a choice the question does not have: %v, want %s", err, wire.ErrBadRequest)
	}
	if err := callErr(app1, wire.MethodAskAnswer, wire.AskAnswerParams{ID: a.ID}, nil); errCode(err) != wire.ErrBadRequest {
		t.Fatalf("neither a choice nor dismissed: %v, want %s", err, wire.ErrBadRequest)
	}
	notYetReplied(t, reply, "after refused answers")
	call(t, app1, wire.MethodAskAnswer, wire.AskAnswerParams{ID: a.ID, Choice: "yes"}, nil)
	r := askReplied(t, reply, "answered")
	if r.err != nil || r.res != (wire.AskOpenResult{Choice: "yes", Reason: wire.AskReasonAnswered}) {
		t.Fatalf("caller got %+v %v", r.res, r.err)
	}
	if c := closed(t, msgs2, "the other app"); c.ID != a.ID || c.Reason != wire.AskReasonAnswered {
		t.Fatalf("ask.closed %+v", c)
	}
	if err := callErr(app1, wire.MethodAskAnswer, wire.AskAnswerParams{ID: a.ID, Choice: "no"}, nil); errCode(err) != wire.ErrNotFound {
		t.Fatalf("a second answer: %v, want %s", err, wire.ErrNotFound)
	}
	if err := callErr(app1, wire.MethodAskAnswer, wire.AskAnswerParams{ID: wire.NewAskID(), Dismissed: true}, nil); errCode(err) != wire.ErrNotFound {
		t.Fatalf("an unknown id: %v, want %s", err, wire.ErrNotFound)
	}
	call(t, app1, wire.MethodAskList, nil, &list)
	if len(list.Asks) != 0 {
		t.Fatalf("ask.list after the answer %+v", list)
	}
	noAskMsg(t, plainMsgs, "a watch without ask")
}

// The limits: 2 to 6 choices of at most 40 characters, each once; a prompt
// of at most 500; no blank text, control character, line separator or
// bidirectional control; a timeout of at most a day.
func TestAskLimits(t *testing.T) {
	skipWithoutAsks(t)
	e := startDaemon(t, fastConfig(), Options{})
	app, msgs := e.askApp(true)
	with := func(f func(*wire.AskOpenParams)) wire.AskOpenParams {
		p := deployQuestion()
		f(&p)
		return p
	}
	for name, p := range map[string]wire.AskOpenParams{
		"one choice":       with(func(p *wire.AskOpenParams) { p.Choices = []string{"yes"} }),
		"seven choices":    with(func(p *wire.AskOpenParams) { p.Choices = []string{"1", "2", "3", "4", "5", "6", "7"} }),
		"41 characters":    with(func(p *wire.AskOpenParams) { p.Choices = []string{strings.Repeat("あ", 41), "no"} }),
		"blank choice":     with(func(p *wire.AskOpenParams) { p.Choices = []string{" ", "no"} }),
		"same choice":      with(func(p *wire.AskOpenParams) { p.Choices = []string{"yes", "yes"} }),
		"501 characters":   with(func(p *wire.AskOpenParams) { p.Prompt = strings.Repeat("あ", 501) }),
		"empty prompt":     with(func(p *wire.AskOpenParams) { p.Prompt = "" }),
		"escape in prompt": with(func(p *wire.AskOpenParams) { p.Prompt = "deploy?\x1b]52;c;eA==\x07" }),
		"newline":          with(func(p *wire.AskOpenParams) { p.Prompt = "deploy?\nnow" }),
		"line separator":   with(func(p *wire.AskOpenParams) { p.Prompt = "deploy?\u2028now" }),
		"bidi override":    with(func(p *wire.AskOpenParams) { p.Choices = []string{"yes\u202e", "no"} }),
		"tab in choice":    with(func(p *wire.AskOpenParams) { p.Choices = []string{"y\tes", "no"} }),
		"over a day":       with(func(p *wire.AskOpenParams) { p.TimeoutMs = 86_400_001 }),
		"negative timeout": with(func(p *wire.AskOpenParams) { p.TimeoutMs = -1 }),
	} {
		_, reply := e.askAsync(p)
		if r := askReplied(t, reply, name); errCode(r.err) != wire.ErrBadRequest {
			t.Errorf("%s: %+v %v, want %s", name, r.res, r.err, wire.ErrBadRequest)
		}
	}
	// At the limits (6 choices, 40 characters, 500, a day): shown.
	longest := with(func(p *wire.AskOpenParams) {
		p.Prompt = strings.Repeat("あ", 500)
		p.Choices = []string{strings.Repeat("い", 40), "2", "3", "4", "5", "6"}
		p.TimeoutMs = 86_400_000
	})
	_, reply := e.askAsync(longest)
	a := opened(t, msgs, "the longest question")
	if utf8.RuneCountInString(a.Prompt) != 500 || len(a.Choices) != 6 {
		t.Fatalf("opened %+v", a)
	}
	call(t, app, wire.MethodAskAnswer, wire.AskAnswerParams{ID: a.ID, Dismissed: true}, nil)
	if r := askReplied(t, reply, "dismissed"); r.err != nil || r.res.Reason != wire.AskReasonDismissed {
		t.Fatalf("caller got %+v %v", r.res, r.err)
	}
}

// A question nobody answers ends at its timeout: the caller hears expired,
// the app's question closes, and an answer after it is refused.
func TestAskExpires(t *testing.T) {
	skipWithoutAsks(t)
	e := startDaemon(t, fastConfig(), Options{})
	app, msgs := e.askApp(true)
	p := deployQuestion()
	p.TimeoutMs = 100
	_, reply := e.askAsync(p)
	a := opened(t, msgs, "opened")
	if r := askReplied(t, reply, "expired"); r.err != nil || r.res.Reason != wire.AskReasonExpired {
		t.Fatalf("caller got %+v %v", r.res, r.err)
	}
	if c := closed(t, msgs, "closed"); c.ID != a.ID || c.Reason != wire.AskReasonExpired {
		t.Fatalf("ask.closed %+v", c)
	}
	if err := callErr(app, wire.MethodAskAnswer, wire.AskAnswerParams{ID: a.ID, Choice: "yes"}, nil); errCode(err) != wire.ErrNotFound {
		t.Fatalf("an answer after the timeout: %v, want %s", err, wire.ErrNotFound)
	}
}

// One question is open at a time: the next waits and is shown once the
// first closes; one whose caller goes away closes; past the waiting limit
// a question is refused.
func TestAskOneAtATime(t *testing.T) {
	skipWithoutAsks(t)
	e := startDaemon(t, fastConfig(), Options{})
	app, msgs := e.askApp(true)
	first, firstReply := e.askAsync(deployQuestion())
	a := opened(t, msgs, "first")
	second := deployQuestion()
	second.Prompt = "migrate?"
	_, secondReply := e.askAsync(second)
	notYetReplied(t, secondReply, "second waiting")
	var list wire.AskListResult
	call(t, app, wire.MethodAskList, nil, &list)
	if len(list.Asks) != 1 || list.Asks[0].ID != a.ID {
		t.Fatalf("ask.list while one waits %+v", list)
	}
	var waiting []*rpc.Client
	for range 7 { // 8 wait with the second one
		c, _ := e.askAsync(deployQuestion())
		waiting = append(waiting, c)
	}
	// Each waiting question is in once its ask.open was handled.
	deadline := time.Now().Add(5 * time.Second)
	for {
		e.d.mu.Lock()
		n := len(e.d.askWaiting)
		e.d.mu.Unlock()
		if n == 8 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	_, refused := e.askAsync(deployQuestion())
	if r := askReplied(t, refused, "past the waiting limit"); errCode(r.err) != wire.ErrRefused {
		t.Fatalf("past the waiting limit: %+v %v, want %s", r.res, r.err, wire.ErrRefused)
	}
	for _, c := range waiting {
		c.Close()
	}

	first.Close()
	if c := closed(t, msgs, "first caller gone"); c.ID != a.ID || c.Reason != wire.AskReasonGone {
		t.Fatalf("ask.closed %+v", c)
	}
	select {
	case r := <-firstReply:
		if r.err == nil {
			t.Fatalf("a closed caller got %+v", r.res)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the closed caller's call did not end")
	}
	b := opened(t, msgs, "second shown")
	if b.Prompt != "migrate?" {
		t.Fatalf("shown next %+v", b)
	}
	call(t, app, wire.MethodAskAnswer, wire.AskAnswerParams{ID: b.ID, Choice: "no"}, nil)
	if r := askReplied(t, secondReply, "second answered"); r.err != nil || r.res.Choice != "no" {
		t.Fatalf("second caller got %+v %v", r.res, r.err)
	}
}

// Nobody would see the question: no app watching for questions is in the
// foreground and no push channel is on. An app watching without questions
// does not count, nor one in the background (it shows nothing by itself).
func TestAskNoAnswerer(t *testing.T) {
	skipWithoutAsks(t)
	e := startDaemon(t, fastConfig(), Options{})
	plain, _ := e.client()
	call(t, plain, wire.MethodWatch, wire.WatchParams{}, nil)
	call(t, plain, wire.MethodPresenceSet, wire.PresenceSetParams{Foreground: true}, nil)
	e.askApp(false)
	_, reply := e.askAsync(deployQuestion())
	if r := askReplied(t, reply, "no app"); errCode(r.err) != wire.ErrNoAnswerer {
		t.Fatalf("%+v %v, want %s", r.res, r.err, wire.ErrNoAnswerer)
	}
}

// With notify.reasons.ask off (the phone takes no questions) a push channel
// does not make a question answerable, and nothing is pushed.
func TestAskNotPushedWhileTheReasonIsOff(t *testing.T) {
	skipWithoutAsks(t)
	e, reqs := pushEnv(t, func(c *wire.Config) { c.Notify.Reasons.Ask = new(false) }, Options{})
	e.askApp(false)
	_, reply := e.askAsync(deployQuestion())
	if r := askReplied(t, reply, "reason off"); errCode(r.err) != wire.ErrNoAnswerer {
		t.Fatalf("%+v %v, want %s", r.res, r.err, wire.ErrNoAnswerer)
	}
	noReq(t, reqs, "reason off", 200*time.Millisecond)
}

// A question keeps the session it says it comes from only while that
// session is live here: the app covers that session's terminal with it.
func TestAskFromSession(t *testing.T) {
	skipWithoutAsks(t)
	e := startDaemon(t, fastConfig(), Options{})
	const live = "00000000000000c1"
	e.register(testSession(live))
	app, msgs := e.askApp(true)
	for _, c := range []struct{ said, want string }{
		{live, live},
		{"00000000000000c2", ""}, // no such session
	} {
		q := deployQuestion()
		q.From.SessionID = c.said
		_, reply := e.askAsync(q)
		a := opened(t, msgs, c.said)
		if a.From.SessionID != c.want {
			t.Fatalf("said %q: session_id %q, want %q", c.said, a.From.SessionID, c.want)
		}
		call(t, app, wire.MethodAskAnswer, wire.AskAnswerParams{ID: a.ID, Dismissed: true}, nil)
		askReplied(t, reply, c.said)
	}
}

// Turning this host's questions off refuses new ones and the open one.
func TestAskBlocked(t *testing.T) {
	skipWithoutAsks(t)
	e := startDaemon(t, fastConfig(), Options{})
	app, msgs := e.askApp(true)
	_, reply := e.askAsync(deployQuestion())
	a := opened(t, msgs, "opened")
	call(t, app, wire.MethodConfigSet, wire.ConfigSetParams{Config: json.RawMessage(`{"ask_blocked": true}`)}, nil)
	if r := askReplied(t, reply, "turned off"); errCode(r.err) != wire.ErrRefused {
		t.Fatalf("open question: %+v %v, want %s", r.res, r.err, wire.ErrRefused)
	}
	if c := closed(t, msgs, "closed"); c.ID != a.ID || c.Reason != wire.AskReasonRefused {
		t.Fatalf("ask.closed %+v", c)
	}
	_, reply = e.askAsync(deployQuestion())
	if r := askReplied(t, reply, "new one"); errCode(r.err) != wire.ErrRefused {
		t.Fatalf("new question: %+v %v, want %s", r.res, r.err, wire.ErrRefused)
	}
	call(t, app, wire.MethodConfigSet, wire.ConfigSetParams{Config: json.RawMessage(`{"ask_blocked": null}`)}, nil)
	_, reply = e.askAsync(deployQuestion())
	b := opened(t, msgs, "turned on again")
	call(t, app, wire.MethodAskAnswer, wire.AskAnswerParams{ID: b.ID, Choice: "yes"}, nil)
	askReplied(t, reply, "answered")
}

// With no app in the foreground a push says that a question came, and
// nothing of it — not the prompt, a choice, the command or its directory
// — goes to ntfy or the webhook (the notification the chat destination
// is made of is the webhook's); it is cleared once the question closes.
// An app in the foreground watching for questions gets no push.
func TestAskPushCarriesNothingOfTheQuestion(t *testing.T) {
	skipWithoutAsks(t)
	hook := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		hook <- string(b)
	}))
	t.Cleanup(srv.Close)
	e, reqs := pushEnv(t, func(c *wire.Config) {
		c.Notify.ClickBase = "sshtermx://open"
		c.Notify.ClickPage = "https://sshterm.iru-yo.com/open"
		c.Notify.Webhook = wire.WebhookConfig{Enabled: true, URL: srv.URL}
	}, Options{})
	app, msgs := e.askApp(false)
	p := wire.AskOpenParams{
		Prompt:  "PROMPT-本番 deploy",
		Choices: []string{"CHOICE-yes", "CHOICE-no"},
		From:    wire.AskFrom{Command: "COMMAND-deploy.sh", Cwd: "/CWD/app"},
	}
	secrets := []string{"PROMPT", "本番", "CHOICE", "COMMAND", "deploy", "CWD"}
	_, reply := e.askAsync(p)
	a := opened(t, msgs, "opened")
	r := nextReq(t, reqs, "ntfy push")
	if r.clear() || r.seq != notify.AskKey(a.ID) || r.title != "box: A question arrived" || r.body != "Open SSH Term to answer it" {
		t.Fatalf("ntfy push %+v", r)
	}
	var body string
	select {
	case body = <-hook:
	case <-time.After(5 * time.Second):
		t.Fatal("no webhook push")
	}
	if !strings.Contains(body, `"ask_id":"`+a.ID+`"`) || !strings.Contains(body, "ask="+a.ID) {
		t.Fatalf("webhook body %s", body)
	}
	for _, s := range secrets {
		if strings.Contains(r.title+r.body, s) || strings.Contains(body, s) {
			t.Errorf("%q went into a push: ntfy %q %q, webhook %s", s, r.title, r.body, body)
		}
	}
	call(t, app, wire.MethodAskAnswer, wire.AskAnswerParams{ID: a.ID, Choice: "CHOICE-no"}, nil)
	askReplied(t, reply, "answered")
	wantClear(t, reqs, "cleared", notify.AskKey(a.ID))

	// In the foreground: no push.
	call(t, app, wire.MethodPresenceSet, wire.PresenceSetParams{Foreground: true}, nil)
	_, reply = e.askAsync(p)
	b := opened(t, msgs, "opened in the foreground")
	noReq(t, reqs, "app in the foreground", 200*time.Millisecond)
	call(t, app, wire.MethodAskAnswer, wire.AskAnswerParams{ID: b.ID, Dismissed: true}, nil)
	askReplied(t, reply, "dismissed")
	noReq(t, reqs, "nothing to clear", 100*time.Millisecond)

	// Questions never reach the event log.
	var w wire.WatchResult
	c, _ := e.client()
	call(t, c, wire.MethodWatch, wire.WatchParams{}, &w)
	ev, _ := json.Marshal(w.Missed)
	for _, s := range secrets {
		if strings.Contains(string(ev), s) {
			t.Errorf("%q went into the event log", s)
		}
	}
}

// A coding agent's process may neither ask, list nor answer questions,
// nor take them with its watch.
func TestAskRefusedToAgents(t *testing.T) {
	skipWithoutAsks(t)
	e := startDaemon(t, fastConfig(), Options{Guard: guardAs("claude")})
	c, msgs := e.client()
	call(t, c, wire.MethodWatch, wire.WatchParams{Ask: true}, nil)
	_, reply := e.askAsync(deployQuestion())
	if r := askReplied(t, reply, "ask.open"); errCode(r.err) != wire.ErrAgentRefused {
		t.Fatalf("ask.open from an agent: %+v %v, want %s", r.res, r.err, wire.ErrAgentRefused)
	}
	if err := callErr(c, wire.MethodAskList, nil, nil); errCode(err) != wire.ErrAgentRefused {
		t.Fatalf("ask.list from an agent: %v", err)
	}
	if err := callErr(c, wire.MethodAskAnswer, wire.AskAnswerParams{ID: wire.NewAskID(), Choice: "yes"}, nil); errCode(err) != wire.ErrAgentRefused {
		t.Fatalf("ask.answer from an agent: %v", err)
	}
	e.d.mu.Lock()
	taken := false
	for cs := range e.d.watchers {
		taken = taken || cs.ask
	}
	e.d.mu.Unlock()
	if taken {
		t.Fatal("an agent's watch takes questions")
	}
	noAskMsg(t, msgs, "an agent's watch")
}
