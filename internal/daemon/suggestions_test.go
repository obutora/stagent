//go:build !windows

package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/wire"
)

// suggestAt is when the tests' suggestions are made: 09:00 Asia/Tokyo.
var suggestAt = tokyoNine

func suggestSettings() wire.SuggestionSettings {
	return wire.SuggestionSettings{Enabled: true, Harness: wire.HarnessClaude, Times: []string{"18:30", "09:00"},
		TZ: "Asia/Tokyo", Lang: "ja", Notify: true}
}

func conversationID(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }

// writeConversation writes claude's conversation n of exchanges (what the
// user said, what claude replied, …), last changed at at.
func (e *scheduleEnv) writeConversation(n int, at time.Time, texts ...string) string {
	e.t.Helper()
	var b []byte
	for i, text := range texts {
		r := map[string]any{"type": "user", "cwd": "/repo", "entrypoint": "cli", "timestamp": at.Add(time.Duration(i-len(texts)) * time.Minute).Format(time.RFC3339),
			"message": map[string]any{"content": text}}
		if i%2 == 1 {
			r["type"], r["message"] = "assistant", map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}
		}
		l, _ := json.Marshal(r)
		b = append(append(b, l...), '\n')
	}
	p := filepath.Join(e.layout.Home, ".claude", "projects", "repo", conversationID(n)+".jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o600); err != nil {
		e.t.Fatal(err)
	}
	if err := os.Chtimes(p, at, at); err != nil {
		e.t.Fatal(err)
	}
	return p
}

func (e *scheduleEnv) configure(set wire.SuggestionSettings) (st wire.SuggestionState) {
	e.t.Helper()
	call(e.t, e.c, wire.MethodSuggestionConfigure, wire.SuggestionConfigureParams{Settings: set}, &st)
	return st
}

func (e *scheduleEnv) suggestions() (st wire.SuggestionState) {
	e.t.Helper()
	call(e.t, e.c, wire.MethodSuggestionGet, nil, &st)
	return st
}

func (e *scheduleEnv) runSuggestNow() {
	e.t.Helper()
	call(e.t, e.c, wire.MethodSuggestionRunNow, nil, nil)
}

// document is what the agent of the running run reads.
func (e *scheduleEnv) document() string {
	e.t.Helper()
	b, err := os.ReadFile(filepath.Join(e.layout.SuggestDir, "conversations.md"))
	if err != nil {
		e.t.Fatal(err)
	}
	return string(b)
}

// reply ends the run sp started with its agent's reply and returns the
// state after it.
func (e *scheduleEnv) reply(sp spawned, reply string) wire.SuggestionState {
	e.t.Helper()
	cmd := sp.command()
	i := slices.Index(cmd, "--result")
	b, _ := json.Marshal(map[string]any{"result": "succeeded", "conversation_id": "c", "summary": reply})
	if err := os.WriteFile(cmd[i+1], b, 0o600); err != nil {
		e.t.Fatal(err)
	}
	e.holderOf(sp).Notify(wire.MethodHolderEnded, wire.ClosedParams{ID: sp.flag("id")})
	return e.awaitSuggestRun(func(r wire.ScheduleRun) bool { return r.RunID == sp.flag("run") && r.Result != wire.RunRunning })
}

func (e *scheduleEnv) awaitSuggestRun(pred func(wire.ScheduleRun) bool) wire.SuggestionState {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		st := e.suggestions()
		if st.LastRun != nil && pred(*st.LastRun) {
			return st
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("last run %+v", st.LastRun)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

const twoSuggestions = `{"suggestions":[
	{"conversation":"c2","title":"DB を選ぶ","reason":"返事を待っている","prompt":"SQLite で進めて"},
	{"conversation":"c1","title":"テストを直す","prompt":"残りのテストを直して"}]}`

// At a chosen time the agent is given the recent conversations and nothing
// of them on its command line; its reply is the list, in its order, about
// the conversations it named. No schedule method shows any of it.
func TestSuggestionsAreMadeAtTheirTimes(t *testing.T) {
	e := startScheduleDaemon(t, suggestAt.Add(-time.Minute), nil, nil)
	e.writeConversation(1, suggestAt.Add(-time.Hour), "テストを直して", "半分直しました")
	e.writeConversation(2, suggestAt.Add(-2*time.Hour), "DB を足して", "どの DB にしますか")
	e.writeConversation(3, suggestAt.Add(-8*24*time.Hour), "古い話", "はい")

	st := e.configure(suggestSettings())
	if st.NextAt != suggestAt.UnixMilli() || !slices.Equal(st.Settings.Times, []string{"09:00", "18:30"}) || st.LastRun != nil {
		t.Fatalf("configured %+v (%+v)", st, st.Settings)
	}
	e.noSpawn(50 * time.Millisecond)
	e.clock.Set(suggestAt.Add(time.Second))
	sp := e.awaitSpawn()

	doc := e.document()
	for _, want := range []string{"## c1", "> 半分直しました", "## c2", "> どの DB にしますか"} {
		if !strings.Contains(doc, want) {
			t.Errorf("no %q in %s", want, doc)
		}
	}
	if strings.Contains(doc, "古い話") {
		t.Error("a conversation of over a week ago is there")
	}
	cmd := strings.Join(sp.command(), " ")
	if strings.Contains(cmd, "半分") || !strings.Contains(cmd, "--permission-mode manual -- ") || !strings.Contains(cmd, "in Japanese.") {
		t.Errorf("command %s", cmd)
	}
	if sp.flag("cwd") != e.layout.SuggestDir {
		t.Errorf("runs in %s", sp.flag("cwd"))
	}

	st = e.reply(sp, twoSuggestions)
	if len(st.Suggestions) != 2 || st.MadeAt == 0 || st.LastRun.Result != wire.RunSucceeded || st.LastRun.Summary != "" {
		t.Fatalf("state %+v, run %+v", st, st.LastRun)
	}
	first := st.Suggestions[0]
	if first.Title != "DB を選ぶ" || first.Prompt != "SQLite で進めて" || first.ConversationID != conversationID(2) || first.Cwd != "/repo" ||
		first.Harness != wire.HarnessClaude || st.Suggestions[1].ConversationID != conversationID(1) {
		t.Errorf("suggestions %+v", st.Suggestions)
	}
	if next := time.UnixMilli(st.NextAt); !next.Equal(suggestAt.Add(9*time.Hour + 30*time.Minute)) {
		t.Errorf("next at %v, want 18:30", next)
	}
	if left, _ := os.ReadDir(e.layout.SuggestDir); len(left) != 0 {
		t.Errorf("left after the run: %v", left)
	}

	var list wire.ScheduleListResult
	call(t, e.c, wire.MethodScheduleList, nil, &list)
	id := sp.flag("schedule")
	if err := e.c.Call(t.Context(), wire.MethodScheduleRemove, wire.ScheduleRemoveParams{ID: id}, nil); len(list.Schedules) != 0 || errCode(err) != wire.ErrNotFound {
		t.Errorf("schedule.list %+v, schedule.remove %v", list.Schedules, err)
	}
}

// A suggestion goes once the user wrote in its conversation, not when the
// harness did, or when it is dismissed; a dismissed one's conversation comes
// back only when the user wrote in it.
func TestSuggestionsGoWhenActedOnOrDismissed(t *testing.T) {
	e := startScheduleDaemon(t, suggestAt, nil, nil)
	at := suggestAt.Add(-time.Hour)
	one := e.writeConversation(1, at, "one", "reply one")
	e.writeConversation(2, at.Add(-time.Hour), "two", "reply two")
	e.configure(suggestSettings())
	e.runSuggestNow()
	st := e.reply(e.awaitSpawn(), twoSuggestions)
	if len(st.Suggestions) != 2 {
		t.Fatalf("%+v", st.Suggestions)
	}

	f, err := os.OpenFile(one, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.WriteString(`{"type":"ai-title","aiTitle":"One"}` + "\n")
	if st := e.suggestions(); len(st.Suggestions) != 2 {
		t.Errorf("a title took a suggestion away: %+v", st.Suggestions)
	}
	f.WriteString(`{"type":"user","timestamp":"2026-10-20T01:00:00Z","message":{"content":"go on"}}` + "\n")
	st = e.suggestions()
	if len(st.Suggestions) != 1 || st.Suggestions[0].ConversationID != conversationID(2) {
		t.Fatalf("after the user wrote: %+v", st.Suggestions)
	}
	call(t, e.c, wire.MethodSuggestionDismiss, wire.SuggestionRef{ID: st.Suggestions[0].ID}, &st)
	if len(st.Suggestions) != 0 {
		t.Fatalf("after dismissing: %+v", st.Suggestions)
	}
	if err := e.c.Call(t.Context(), wire.MethodSuggestionDismiss, wire.SuggestionRef{ID: "0123456789abcdef"}, nil); errCode(err) != wire.ErrNotFound {
		t.Errorf("dismissing none: %v", err)
	}

	e.runSuggestNow()
	sp := e.awaitSpawn()
	if doc := e.document(); !strings.Contains(doc, "go on") || strings.Contains(doc, "two") {
		t.Errorf("after dismissing two: %s", doc)
	}
	e.reply(sp, `{"suggestions":[]}`)
	e.writeConversation(2, at, "two", "reply two", "two again", "reply again")
	e.runSuggestNow()
	e.awaitSpawn()
	if doc := e.document(); !strings.Contains(doc, "two again") {
		t.Errorf("after the user wrote in two: %s", doc)
	}
}

// What the user does while a run runs counts: a conversation dismissed or
// written in meanwhile is not suggested about again.
func TestSuggestionsActedOnDuringARun(t *testing.T) {
	e := startScheduleDaemon(t, suggestAt, nil, nil)
	at := suggestAt.Add(-time.Hour)
	e.writeConversation(1, at, "one", "reply one")
	e.writeConversation(2, at.Add(-time.Hour), "two", "reply two")
	e.configure(suggestSettings())
	e.runSuggestNow()
	made := e.reply(e.awaitSpawn(), twoSuggestions)
	e.runSuggestNow()
	sp := e.awaitSpawn()
	call(t, e.c, wire.MethodSuggestionDismiss, wire.SuggestionRef{ID: made.Suggestions[0].ID}, nil)
	e.writeConversation(1, at, "one", "reply one", "go on", "done")
	if st := e.reply(sp, twoSuggestions); len(st.Suggestions) != 0 || st.LastRun.Result != wire.RunSucceeded {
		t.Errorf("%+v, run %+v", st.Suggestions, st.LastRun)
	}
}

// However a run ends, what its agent read is gone.
func TestSuggestionsDocumentOfALostRunIsRemoved(t *testing.T) {
	e := startScheduleDaemon(t, suggestAt, nil, nil)
	e.writeConversation(1, suggestAt.Add(-time.Hour), "one", "reply one")
	e.configure(suggestSettings())
	e.runSuggestNow()
	sp := e.awaitSpawn()
	e.document()
	e.holderOf(sp).Close() // the holder died: the session is lost
	e.awaitSuggestRun(func(r wire.ScheduleRun) bool { return r.Result == wire.RunFailed })
	if left, _ := os.ReadDir(e.layout.SuggestDir); len(left) != 0 {
		t.Errorf("left after the run: %v", left)
	}
}

// A time that came just before the settings are saved is not lost.
func TestSuggestionsConfiguredWhenDue(t *testing.T) {
	e := startScheduleDaemon(t, suggestAt.Add(-time.Minute), nil, nil)
	e.writeConversation(1, suggestAt.Add(-time.Hour), "one", "reply one")
	e.configure(suggestSettings())
	e.clock.Set(suggestAt.Add(time.Second))
	set := suggestSettings()
	set.Times = []string{"12:00"}
	if st := e.configure(set); st.LastRun == nil || st.LastRun.ScheduledAt != suggestAt.UnixMilli() {
		t.Errorf("last run %+v", st.LastRun)
	}
	e.awaitSpawn()
}

// watch brings the suggestions, tells when a session takes up or leaves the
// conversation of one, and once the agent of one's conversation
// goes to work the watchers hear that it is gone.
func TestSuggestionsAreWatched(t *testing.T) {
	e := startScheduleDaemon(t, suggestAt, nil, nil)
	e.writeConversation(1, suggestAt.Add(-time.Hour), "one", "reply one")
	e.configure(suggestSettings())
	e.runSuggestNow()
	made := e.reply(e.awaitSpawn(), `{"suggestions":[{"conversation":"c1","title":"t","prompt":"p"}]}`)

	watcher, events := e.client()
	var w wire.WatchResult
	call(t, watcher, wire.MethodWatch, wire.WatchParams{}, &w)
	if w.Suggestions == nil || len(w.Suggestions.Suggestions) != 1 || w.Suggestions.Suggestions[0].ID != made.Suggestions[0].ID ||
		w.Suggestions.Suggestions[0].LiveSessionID != "" {
		t.Fatalf("watch %+v", w.Suggestions)
	}
	changed := func(what string) (st wire.SuggestionState) {
		t.Helper()
		m := await(t, events, what, func(m *wire.Msg) bool { return m.Method == wire.NotifySuggestionChanged })
		if err := json.Unmarshal(m.Params, &st); err != nil {
			t.Fatal(err)
		}
		return st
	}
	const sid = "00000000000000c1"
	s := testSession(sid)
	s.Harness, s.ConversationID, s.State = wire.HarnessClaude, conversationID(1), wire.StateIdle
	holder := e.register(s)
	if st := changed("the conversation taken up"); len(st.Suggestions) != 1 || st.Suggestions[0].LiveSessionID != sid {
		t.Fatalf("taken up %+v", st.Suggestions)
	}
	holder.Notify(wire.MethodHolderEnded, wire.ClosedParams{ID: sid})
	if st := changed("the conversation left"); len(st.Suggestions) != 1 || st.Suggestions[0].LiveSessionID != "" {
		t.Fatalf("left %+v", st.Suggestions)
	}
	const again = "00000000000000c2"
	s.ID = again
	e.register(s)
	changed("the conversation taken up again")
	payload, _ := json.Marshal(map[string]any{"hook_event_name": "UserPromptSubmit", "session_id": conversationID(1), "prompt": "go on"})
	e.hook(wire.HookEventParams{Harness: wire.HarnessClaude, SessionID: again, Payload: payload})
	if st := changed("the agent at work"); len(st.Suggestions) != 0 || st.Settings == nil {
		t.Errorf("at work %+v", st)
	}
}

// With nothing to suggest from no agent runs: a conversation an agent works
// in now is none.
func TestSuggestionsWithNothingToSuggestFrom(t *testing.T) {
	e := startScheduleDaemon(t, suggestAt, nil, nil)
	e.writeConversation(1, suggestAt.Add(-time.Hour), "one", "reply one")
	s := testSession("00000000000000c1")
	s.Harness, s.ConversationID, s.State = wire.HarnessClaude, conversationID(1), wire.StateWorking
	e.register(s)
	e.configure(suggestSettings())
	e.runSuggestNow()
	st := e.awaitSuggestRun(func(r wire.ScheduleRun) bool { return r.Result != wire.RunRunning })
	if st.LastRun.Result != wire.RunSucceeded || len(st.Suggestions) != 0 || st.MadeAt == 0 {
		t.Errorf("%+v, run %+v", st, st.LastRun)
	}
	e.noSpawn(50 * time.Millisecond)
}

// A reply that is no list fails the run (it is tried again), keeps the
// suggestions there are and puts nothing of the reply in the record.
func TestSuggestionsUnreadableReply(t *testing.T) {
	e := startScheduleDaemon(t, suggestAt, nil, nil)
	e.writeConversation(1, suggestAt.Add(-time.Hour), "one", "reply one")
	e.configure(suggestSettings())
	e.runSuggestNow()
	e.reply(e.awaitSpawn(), `{"suggestions":[{"conversation":"c1","title":"t","prompt":"p"}]}`)
	e.runSuggestNow()
	st := e.reply(e.awaitSpawn(), "secret words")
	if st.LastRun.Result != wire.RunFailed || strings.Contains(st.LastRun.Error+st.LastRun.Summary, "secret") || st.LastRun.Error == "" ||
		st.RetryAt == 0 || len(st.Suggestions) != 1 {
		t.Errorf("%+v, run %+v", st, st.LastRun)
	}
}

func TestSuggestionsTurnedOff(t *testing.T) {
	e := startScheduleDaemon(t, suggestAt.Add(-time.Minute), nil, nil)
	e.writeConversation(1, suggestAt.Add(-time.Hour), "one", "reply one")
	e.configure(suggestSettings())
	e.runSuggestNow()
	e.reply(e.awaitSpawn(), `{"suggestions":[{"conversation":"c1","title":"t","prompt":"p"}]}`)
	set := suggestSettings()
	set.Enabled = false
	st := e.configure(set)
	if len(st.Suggestions) != 0 || st.NextAt != 0 || st.Settings.Enabled {
		t.Errorf("%+v", st)
	}
	if err := e.c.Call(t.Context(), wire.MethodSuggestionRunNow, nil, nil); errCode(err) != wire.ErrBadRequest {
		t.Errorf("run_now while off: %v", err)
	}
	e.clock.Set(suggestAt.Add(time.Second))
	e.noSpawn(50 * time.Millisecond)
}

func TestSuggestionsConfigureRefuses(t *testing.T) {
	e := startScheduleDaemon(t, suggestAt, nil, nil)
	for name, mod := range map[string]func(*wire.SuggestionSettings){
		"harness":  func(s *wire.SuggestionSettings) { s.Harness = wire.HarnessPi },
		"no times": func(s *wire.SuggestionSettings) { s.Times = nil },
		"time":     func(s *wire.SuggestionSettings) { s.Times = []string{"09:00", "24:00"} },
		"day":      func(s *wire.SuggestionSettings) { s.Days = []int{7} },
		"tz":       func(s *wire.SuggestionSettings) { s.TZ = "" },
		"13 times": func(s *wire.SuggestionSettings) {
			s.Times = nil
			for h := range 13 {
				s.Times = append(s.Times, fmt.Sprintf("%02d:00", h))
			}
		},
	} {
		set := suggestSettings()
		mod(&set)
		err := e.c.Call(t.Context(), wire.MethodSuggestionConfigure, wire.SuggestionConfigureParams{Settings: set}, nil)
		if errCode(err) != wire.ErrBadRequest {
			t.Errorf("%s: %v", name, err)
		}
	}
	if st := e.suggestions(); st.Settings != nil {
		t.Errorf("a refused setting was kept: %+v", st.Settings)
	}
}

// New suggestions push how many there are; none push nothing, and of
// failures in a row only the first.
func TestSuggestionsNotify(t *testing.T) {
	e, reqs := startScheduleNotifyDaemon(t, suggestAt, nil)
	e.writeConversation(1, suggestAt.Add(-time.Hour), "one", "reply one")
	e.configure(suggestSettings())
	run := func(reply string) {
		e.runSuggestNow()
		e.reply(e.awaitSpawn(), reply)
	}
	run(`{"suggestions":[{"conversation":"c1","title":"secret","prompt":"p"}]}`)
	select {
	case r := <-reqs:
		if r.title != "box · Suggested next steps" || r.body != "1 to look at" || r.seq != "suggestion" {
			t.Errorf("push %+v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no push of new suggestions")
	}
	run(`{"suggestions":[]}`)
	noReq(t, reqs, "no suggestions", quiet)
	// Only what stands after the retry counts as a failure.
	fail := func() {
		run("no list")
		noReq(t, reqs, "a failure to be tried again", quiet)
		e.clock.Set(e.clock.Now().Add(6 * time.Minute))
		e.reply(e.awaitSpawn(), "no list")
	}
	fail()
	select {
	case r := <-reqs:
		if r.title != "box · Suggested next steps" || r.body == "" || strings.Contains(r.body, "no list") {
			t.Errorf("push of a failure %+v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no push of a failure")
	}
	fail()
	noReq(t, reqs, "a second failure in a row", quiet)
	set := suggestSettings()
	set.Notify = false
	e.configure(set)
	run(`{"suggestions":[{"conversation":"c1","title":"secret","prompt":"p"}]}`)
	noReq(t, reqs, "notifications off", quiet)
}

// The suggestions, the settings and what was dismissed outlive the daemon.
func TestSuggestionsOutliveTheDaemon(t *testing.T) {
	e := startScheduleDaemon(t, suggestAt.Add(-time.Minute), nil, nil)
	e.writeConversation(1, suggestAt.Add(-time.Hour), "one", "reply one")
	e.writeConversation(2, suggestAt.Add(-2*time.Hour), "two", "reply two")
	want := e.configure(suggestSettings())
	e.runSuggestNow()
	made := e.reply(e.awaitSpawn(), twoSuggestions)
	call(t, e.c, wire.MethodSuggestionDismiss, wire.SuggestionRef{ID: made.Suggestions[0].ID}, nil)
	e.stop()

	spawns := make(chan spawned, 1)
	again := startDaemonAt(t, fastConfig(), Options{Now: e.clock.Now,
		SpawnHolder: func(exe string, args []string, dir string, env []string, logPath string) (int, bool, error) {
			spawns <- spawned{exe, args, dir, env}
			return 0, false, nil
		}})
	c, _ := again.client()
	e = &scheduleEnv{testEnv: again, clock: e.clock, spawns: spawns, c: c}
	st := e.suggestions()
	if len(st.Suggestions) != 1 || st.Suggestions[0] != made.Suggestions[1] || st.NextAt != want.NextAt || st.Settings.Lang != "ja" {
		t.Errorf("%+v", st)
	}
	e.runSuggestNow()
	e.awaitSpawn()
	if doc := e.document(); !strings.Contains(doc, "reply one") || strings.Contains(doc, "reply two") {
		t.Errorf("after dismissing two: %s", doc)
	}
}
