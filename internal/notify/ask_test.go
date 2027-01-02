package notify

import (
	"encoding/json"
	"mime"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/wire"
)

// A host question's push goes out with its fixed text on every channel,
// titled "<host>: …", linking ask=<id>, keyed by the question (ntfy's
// sequence ID), and Clear with AskKey dismisses it on ntfy and resolves
// the chat message.
func TestAskPush(t *testing.T) {
	const askID = "00112233445566778899aabbccddeeff"
	ntfy, ntfyGot := recorder(t, 200)
	hook, hooked := recorder(t, 200)
	s := newSender(t)
	chat := fakeChat(t, s, http.StatusOK, `{"id": "3"}`)
	cfg := wire.NotifyConfig{
		Ntfy:      wire.NtfyConfig{Enabled: true, Server: ntfy.URL, Topic: "t"},
		Webhook:   wire.WebhookConfig{Enabled: true, URL: hook.URL + "/hook"},
		Chat:      wire.ChatConfig{Enabled: true, URL: "discord://123456/tok"},
		HostLabel: "box",
		ClickBase: "sshtermx://open",
		ClickPage: "https://sshterm.iru-yo.com/open",
		Lang:      wire.LangJa,
	}
	n := wire.NotificationData{
		Title: Text(cfg.Lang, PhraseAsk), Body: Text(cfg.Lang, PhraseAskBody),
		Level: wire.LevelInfo, Reason: wire.ReasonAsk, AskID: askID,
	}
	if !s.Send(cfg, n) {
		t.Fatal("send rejected")
	}
	wantTitle := "box: 質問が届いています"
	page := "https://sshterm.iru-yo.com/open#h=" + testHostID + "&ask=" + askID

	r := <-ntfyGot
	title, _ := new(mime.WordDecoder).DecodeHeader(r.header.Get("Title"))
	if title != wantTitle || r.body != "SSH Term を開いて答えてください" {
		t.Errorf("ntfy title %q body %q", title, r.body)
	}
	if got, want := r.header.Get("Click"), "sshtermx://open?ask="+askID+"&h="+testHostID; got != want {
		t.Errorf("ntfy Click %q, want %q", got, want)
	}
	if got := r.header.Get("X-Sequence-ID"); got != AskKey(askID) {
		t.Errorf("ntfy X-Sequence-ID %q, want %q", got, AskKey(askID))
	}
	if r.header.Get("Priority") != "high" || !strings.Contains(r.header.Get("Tags"), "speech_balloon") {
		t.Errorf("ntfy priority %q tags %q", r.header.Get("Priority"), r.header.Get("Tags"))
	}

	var w struct {
		Title    string `json:"title"`
		AskID    string `json:"ask_id"`
		ClickURL string `json:"click_url"`
	}
	if err := json.Unmarshal([]byte((<-hooked).body), &w); err != nil || w.Title != wantTitle || w.AskID != askID || w.ClickURL != page {
		t.Errorf("webhook %+v (%v)", w, err)
	}

	c := <-chat
	embeds, _ := c.body["embeds"].([]any)
	if len(embeds) != 1 || embeds[0].(map[string]any)["title"] != "💬 "+wantTitle {
		t.Errorf("chat embeds %v", c.body["embeds"])
	}
	if !strings.Contains(c.query, "with_components=true") || !strings.Contains(stringOf(c.body["components"]), page) {
		t.Errorf("chat link: query %q components %v", c.query, c.body["components"])
	}

	if !s.Clear(cfg, AskKey(askID)) {
		t.Fatal("clear rejected")
	}
	select {
	case r := <-ntfyGot:
		if r.path != "/t/"+AskKey(askID)+"/clear" {
			t.Errorf("ntfy clear %s", r.path)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no ntfy clear")
	}
	select {
	case c := <-chat:
		if c.path != "/api/webhooks/123456/tok/messages/3" {
			t.Errorf("chat resolve %s", c.path)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("chat message not resolved")
	}
}

// stringOf flattens a decoded JSON value for a contains check.
func stringOf(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case []any:
		var b strings.Builder
		for _, e := range v {
			b.WriteString(stringOf(e))
		}
		return b.String()
	case map[string]any:
		var b strings.Builder
		for _, e := range v {
			b.WriteString(stringOf(e))
		}
		return b.String()
	}
	return ""
}
