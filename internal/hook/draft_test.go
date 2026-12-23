package hook

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/obutora/stagent/internal/draft"
	"github.com/obutora/stagent/internal/pathstest"
)

// Claude Code's batches add up to the message's text, Qwen Code's calls
// each carry the whole; no daemon is needed. The end of the turn completes
// the draft and the next prompt removes it, a subagent's text never enters it, and a message whose start
// was missed is not kept from its middle.
func TestMessageDisplayKeepsTheDraft(t *testing.T) {
	l := pathstest.SetHome(t, t.TempDir())
	const transcript = "/t/projects/-w/abc.jsonl"
	call := func(harness string, fields map[string]any) {
		t.Helper()
		pl := map[string]any{"hook_event_name": "MessageDisplay", "transcript_path": transcript}
		for k, v := range fields {
			pl[k] = v
		}
		b, _ := json.Marshal(pl)
		if code := runHook([]string{harness}, string(b), ""); code != 0 {
			t.Fatalf("exit %d", code)
		}
	}
	read := func(harness string) string {
		d, err := draft.Read(draft.Path(l.Drafts, harness, transcript))
		if os.IsNotExist(err) {
			return "none"
		}
		return fmt.Sprintf("%s %q %v", d.ID, d.Text, d.Final)
	}
	claude := func(id string, index int, delta string, final bool) map[string]any {
		return map[string]any{"message_id": id, "index": index, "delta": delta, "final": final}
	}
	for _, step := range []struct {
		harness string
		fields  map[string]any
		want    string
	}{
		{"claude", claude("m1", 1, "middle\n", false), "none"},
		{"claude", claude("m1", 0, "日本語\n", false), `m1 "日本語\n" false`},
		{"claude", claude("m1", 1, "two", true), `m1 "日本語\ntwo" true`},
		{"claude", map[string]any{"message_id": "s", "index": 0, "delta": "sub", "agent_id": "a1"}, `m1 "日本語\ntwo" true`},
		{"claude", claude("m2", 0, "next\n", false), `m2 "next\n" false`},
		{"claude", map[string]any{"hook_event_name": "Stop"}, `m2 "next\n" true`},
		{"claude", map[string]any{"hook_event_name": "UserPromptSubmit"}, "none"},
		{"claude", map[string]any{"hook_event_name": "Stop"}, "none"},
		{"opencode", map[string]any{"message_id": "o", "displayed_text": "new"}, `o "new" false`},
		{"opencode", map[string]any{"hook_event_name": "UserPromptSubmit"}, `o "new" false`},
		{"qwen", map[string]any{"message_id": "q", "displayed_text": "ab"}, `q "ab" false`},
		{"qwen", map[string]any{"message_id": "q", "displayed_text": "abcd", "is_final": true}, `q "abcd" true`},
		{"qwen", map[string]any{"message_id": "q", "displayed_text": "abc"}, `q "abcd" true`},
	} {
		call(step.harness, step.fields)
		if got := read(step.harness); got != step.want {
			t.Fatalf("after %v: %s, want %s", step.fields, got, step.want)
		}
	}
	runHook([]string{"../x"}, `{"hook_event_name":"MessageDisplay","transcript_path":"/t/a.jsonl","message_id":"m","delta":"x"}`, "")
	if _, err := os.Stat(draft.Path(l.Drafts, "../x", "/t/a.jsonl")); err == nil {
		t.Fatal("an unknown harness wrote a draft")
	}
}
