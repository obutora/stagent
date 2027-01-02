package notify

import (
	"cmp"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/obutora/stagent/internal/wire"
)

// contentCases is one notification per reason as the daemon makes it, the
// body a push of notify.content project and minimal has, and what neither
// project (secret) nor minimal (named) may hold.
var contentCases = []struct {
	n                wire.NotificationData
	project, minimal string
}{
	{wire.NotificationData{Title: "SecretPrompt", ProjectTitle: "claude · api", Body: "Needs approval: SecretTool", Reason: "needs_approval", SessionID: testSession, TaskLabel: "SecretTask"},
		"Needs approval", "Needs approval"},
	{wire.NotificationData{Title: "SecretPrompt", ProjectTitle: "claude · api", Body: "SecretQuestion? (2 questions)", Reason: "waiting_input", Question: true, SessionID: testSession, TaskLabel: "SecretTask"},
		"Waiting for input", "Waiting for input"},
	{wire.NotificationData{Title: "SecretPrompt", ProjectTitle: "claude · api", Body: "Turn complete: SecretText", Reason: "turn_complete", SessionID: testSession},
		"Turn complete", "Turn complete"},
	{wire.NotificationData{Title: "SecretPrompt", ProjectTitle: "claude · api", Body: "Stopped with an error: SecretText", Level: wire.LevelWarn, Reason: "turn_complete", SessionID: testSession},
		"Stopped with an error", "Stopped with an error"},
	{wire.NotificationData{Title: "SecretPrompt", ProjectTitle: "claude · api", Body: "SecretTitle: SecretText", Reason: "terminal", SessionID: testSession},
		"Terminal notification", "Terminal notification"},
	{wire.NotificationData{Title: "SecretPrompt", ProjectTitle: "claude · api", Body: "Exited with code 7", Level: wire.LevelWarn, Reason: "exited", SessionID: testSession},
		"Exited with code 7", "Exited"},
	{wire.NotificationData{Title: "SecretPrompt nightly", ProjectTitle: "claude · api", Body: "claude could not authenticate: nobody is logged in to the GUI", Level: wire.LevelWarn, Reason: "schedule", ScheduleID: "5c4ed01e", RunID: "4a11"},
		"claude could not authenticate: nobody is logged in to the GUI", "A schedule has news"},
	{wire.NotificationData{Title: "Claude 5h", Body: "80% used · resets at 15:04", Level: wire.LevelWarn, Reason: wire.ReasonUsageLimit, Harness: "claude", Window: "five_hour", ResetsAt: 1790000000000, ConfigDir: "/Users/me/.claude"},
		"80% used · resets at 15:04", "A usage limit has news"},
	{wire.NotificationData{Title: "SecretPrompt", ProjectTitle: "claude · api", Body: "Not continued at the reset: the agent was busy", Level: wire.LevelWarn, Reason: wire.ReasonResume, SessionID: testSession},
		"Not continued at the reset: the agent was busy", "Not continued at the reset"},
	{wire.NotificationData{Title: "Suggested next steps", Body: "claude could not authenticate: nobody is logged in to the GUI", Level: wire.LevelWarn, Reason: wire.ReasonSuggestion},
		"claude could not authenticate: nobody is logged in to the GUI", "Suggested next steps"},
	{wire.NotificationData{Title: "An agent sent a request", Body: "Open SSH Term to approve or refuse it", Reason: wire.ReasonDelegation, DelegationID: "de1e"},
		"Open SSH Term to approve or refuse it", "An agent sent a request"},
	{wire.NotificationData{Title: "A question arrived", Body: "Open SSH Term to answer it", Reason: wire.ReasonAsk, AskID: "a5c1d"},
		"Open SSH Term to answer it", "A question arrived"},
	{wire.NotificationData{Title: "SSH Term", Body: "Test notification from stagent", Reason: "test"},
		"Test notification from stagent", "Test notification from stagent"},
	// A reason added later says nothing until it is given its phrase.
	{wire.NotificationData{Title: "SecretPrompt", ProjectTitle: "claude · api", Body: "SecretText", Reason: "brand_new", SessionID: testSession},
		"Needs your attention", "Needs your attention"},
}

// sentText is everything a request carries, headers decoded.
func sentText(r *http.Request, body []byte) string {
	var b strings.Builder
	b.WriteString(r.URL.String() + "\n")
	for k, vs := range r.Header {
		if k == "User-Agent" {
			continue
		}
		for _, v := range vs {
			d, err := new(mime.WordDecoder).DecodeHeader(v)
			if err != nil {
				d = v
			}
			b.WriteString(k + ": " + d + "\n")
		}
	}
	b.Write(body)
	return b.String()
}

// everyChannel answers for ntfy, the webhook and the chat services and
// returns what each request sent.
func everyChannel(t *testing.T, s *Sender) (string, func() []string) {
	t.Helper()
	ch := make(chan string, 256)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		ch <- sentText(r, b)
		io.WriteString(w, `{"id": "1", "ok": true, "result": {"message_id": 1, "chat": {"id": 555}}}`)
	}))
	t.Cleanup(srv.Close)
	redirectChat(s, srv.Listener.Addr().String())
	return srv.URL, func() []string {
		var got []string
		for {
			select {
			case r := <-ch:
				got = append(got, r)
			default:
				return got
			}
		}
	}
}

var chatURLs = map[string]string{
	"discord":  testDiscordURL,
	"slack":    "https://hooks.slack.com/services/T0/B0/xyz",
	"telegram": testTelegramURL,
}

func contentConfig(url, chat, content string) wire.NotifyConfig {
	return wire.NotifyConfig{
		Ntfy:      wire.NtfyConfig{Enabled: true, Server: url, Topic: "t"},
		Webhook:   wire.WebhookConfig{Enabled: true, URL: url + "/hook"},
		Chat:      wire.ChatConfig{Enabled: true, URL: chat},
		HostLabel: "devbox", ClickBase: "sshtermx://open", ClickPage: "https://sshterm.iru-yo.com/open",
		Lang: wire.LangEn, Content: content,
	}
}

// forbidden are the words a push of content must not hold.
func forbidden(content string) []string {
	switch content {
	case wire.ContentFull:
		return nil
	case wire.ContentProject:
		return []string{"secret"}
	}
	return []string{"secret", "claude", "api", "devbox", "nightly", "five_hour", "5h", "15:04", "1790000000"}
}

func holdsNone(t *testing.T, what, text string, words []string) {
	t.Helper()
	// Telegram's own host and Discord's path are no part of the message.
	text = strings.NewReplacer("/api/webhooks/", "", "User-Agent", "").Replace(text)
	for _, w := range words {
		if strings.Contains(strings.ToLower(text), w) {
			t.Errorf("%s holds %q:\n%s", what, w, text)
		}
	}
}

// Whatever the reason and the channel, a push holds no more than
// notify.content allows: queued, sent by notify.test or folded into a
// digest. An unknown value (a hand-edited config.json) is the least.
func TestContentOfEveryReasonAndChannel(t *testing.T) {
	for _, content := range []string{wire.ContentFull, wire.ContentProject, wire.ContentMinimal, "typo"} {
		for service, chat := range chatURLs {
			for _, c := range contentCases {
				name := content + "/" + service + "/" + c.n.Reason
				s, path, logged := chatSender(t, t.TempDir())
				url, sent := everyChannel(t, s)
				cfg := contentConfig(url, chat, content)
				if err := s.Push(t.Context(), cfg, c.n); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				s.SendDigest(cfg, []wire.NotificationData{c.n})
				s.Close()
				got := sent()
				if len(got) != 6 {
					t.Fatalf("%s: %d requests, want 6", name, len(got))
				}
				want, title := c.n.Body, c.n.Title
				switch content {
				case wire.ContentProject:
					want, title = c.project, cmp.Or(c.n.ProjectTitle, c.n.Title)
				case wire.ContentMinimal, "typo":
					want, title = c.minimal, "SSH Term"
				}
				for _, text := range got {
					holdsNone(t, name, text, forbidden(content))
					if !strings.Contains(text, want) || !strings.Contains(text, title) {
						t.Errorf("%s: want %q and %q in\n%s", name, title, want, text)
					}
				}
				if b, err := os.ReadFile(path); err == nil {
					holdsNone(t, name+" chat messages", string(b), forbidden(content))
				}
				holdsNone(t, name+" log", strings.Join(logged(), "\n"), forbidden(content))
			}
		}
	}
}

func TestContentOfDigest(t *testing.T) {
	var all []wire.NotificationData
	for _, c := range contentCases {
		all = append(all, c.n)
	}
	approvals := []wire.NotificationData{contentCases[0].n, contentCases[0].n}
	for _, content := range []string{wire.ContentProject, wire.ContentMinimal} {
		for service, chat := range chatURLs {
			s, path, _ := chatSender(t, t.TempDir())
			url, sent := everyChannel(t, s)
			cfg := contentConfig(url, chat, content)
			// Every reason among the lines a digest lists.
			for part := range slices.Chunk(all, digestItems) {
				s.SendDigest(cfg, part)
			}
			s.SendDigest(cfg, approvals)
			s.Close()
			got := sent()
			for _, text := range got {
				holdsNone(t, content+"/"+service, text, forbidden(content))
			}
			if b, err := os.ReadFile(path); err == nil {
				holdsNone(t, content+"/"+service+" chat messages", string(b), forbidden(content))
			}
			last := strings.Join(got[len(got)-3:], "\n")
			if !strings.Contains(last, "2 approvals requested") {
				t.Errorf("%s/%s: the digest does not count: %s", content, service, last)
			}
			if lines := strings.Contains(last, "claude · api: Needs approval"); lines != (content == wire.ContentProject) {
				t.Errorf("%s/%s: lines listed %v: %s", content, service, lines, last)
			}
		}
	}
}

// Minimal keeps what a tap opens and what a newer push replaces: the
// session's, a host question's (which Clear dismisses by its key), and one
// key per limit window that does not name it.
func TestMinimalKeepsLinksAndReplacing(t *testing.T) {
	var session, usage, question wire.NotificationData
	for _, c := range contentCases {
		switch c.n.Reason {
		case "needs_approval":
			session = c.n
		case wire.ReasonUsageLimit:
			usage = c.n
		case wire.ReasonAsk:
			question = c.n
		}
	}
	srv, got := recorder(t, 200)
	s := newSender(t)
	cfg := wire.NotifyConfig{Ntfy: wire.NtfyConfig{Enabled: true, Server: srv.URL, Topic: "t"}, ClickBase: "sshtermx://open", Content: wire.ContentMinimal}
	push := func(n wire.NotificationData) http.Header {
		t.Helper()
		if err := s.Push(t.Context(), cfg, n); err != nil {
			t.Fatal(err)
		}
		return (<-got).header
	}
	if h := push(session); h.Get("Click") != "sshtermx://open?h="+testHostID+"&s="+testSession || h.Get("X-Sequence-ID") != testSession {
		t.Errorf("session: Click %q sequence %q", h.Get("Click"), h.Get("X-Sequence-ID"))
	}
	if h := push(question); h.Get("Click") != "sshtermx://open?ask="+question.AskID+"&h="+testHostID || h.Get("X-Sequence-ID") != AskKey(question.AskID) {
		t.Errorf("question: Click %q sequence %q", h.Get("Click"), h.Get("X-Sequence-ID"))
	}
	h := push(usage)
	if h.Get("Click") != "sshtermx://open?h="+testHostID+"&u=" {
		t.Errorf("usage: Click %q", h.Get("Click"))
	}
	full := usage
	full.Body, full.Level = "100% used", wire.LevelError
	seq := h.Get("X-Sequence-ID")
	if seq == "" || IsSessionKey(seq) || push(full).Get("X-Sequence-ID") != seq {
		t.Errorf("the 100%% push of a window does not replace its 80%% one (%q)", seq)
	}
	full.Window = wire.UsageWindowSevenDay
	if push(full).Get("X-Sequence-ID") == seq {
		t.Error("two windows share a sequence ID")
	}
}

// Choosing less takes effect on the messages already sent: neither the
// chat messages file nor the edit to resolved holds the words any more,
// also after a restart.
func TestContentReducedAfterSending(t *testing.T) {
	for service, chat := range map[string]string{"discord": testDiscordURL, "telegram": testTelegramURL} {
		for _, content := range []string{wire.ContentProject, wire.ContentMinimal} {
			for _, restart := range []bool{false, true} {
				name := service + "/" + content
				dir := t.TempDir()
				s, path, _ := chatSender(t, dir)
				url, sent := everyChannel(t, s)
				cfg := contentConfig(url, chat, wire.ContentFull)
				cfg.Ntfy.Enabled, cfg.Webhook.Enabled = false, false
				s.Send(cfg, contentCases[0].n)
				for _, c := range contentCases {
					if c.n.Reason == wire.ReasonUsageLimit {
						s.Send(cfg, c.n)
					}
				}
				if restart {
					s.Close()
					sent()
					s, path, _ = chatSender(t, dir)
					redirectChat(s, strings.TrimPrefix(url, "http://"))
				}
				cfg.Content = content
				s.Reconfigure(cfg)
				s.Clear(cfg, testSession)
				s.Close()
				got := sent()
				edit := got[len(got)-1]
				holdsNone(t, name+" edit", edit, forbidden(content))
				title := "SSH Term (resolved)"
				if content == wire.ContentProject {
					title = "devbox · claude · api (resolved)"
				}
				if !strings.Contains(edit, title) || !strings.Contains(edit, "&s="+testSession) && !strings.Contains(edit, `\u0026s=`+testSession) {
					t.Errorf("%s: resolved as %s", name, edit)
				}
				b, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				holdsNone(t, name+" chat messages", string(b), forbidden(content))
				if refs := storedRefs(t, path); len(refs) != 1 {
					t.Errorf("%s: stored %+v, want the limit window's", name, refs)
				}
			}
		}
	}
}

// A title nobody vouched for (a daemon path added later, a chat message kept
// by an older stagent) is not sent at project.
func TestProjectDropsUnknownTitles(t *testing.T) {
	cfg := wire.NotifyConfig{HostLabel: "devbox", Content: wire.ContentProject}
	n := compose(cfg, []wire.NotificationData{{Title: "SecretPrompt", TaskLabel: "SecretTask", Body: "x", Reason: "turn_complete"}}, nil)
	if n.Title != "devbox · SSH Term" {
		t.Errorf("titled %q", n.Title)
	}
	old := chatRef{Title: "devbox · SecretPrompt", Body: "b"}
	if r := old.reducedTo(wire.ContentProject); r.Title != "SSH Term" || r.Body != "" {
		t.Errorf("an older message kept as %+v", r)
	}
}
