package transcript

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/obutora/stagent/internal/wire"
)

// The records below are trimmed from real transcripts: Claude Code
// 2.1.330 (an Agent call in the background and its task-notification),
// Codex 0.160.1 (spawn_agent with multi_agent v2) and omp 19.4.2 (task in
// the background, its async-result).

func writeLines(t *testing.T, path string, lines ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func appendLines(t *testing.T, path string, lines ...string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
		t.Fatal(err)
	}
}

// row is the tool row of call id in ms.
func row(t *testing.T, ms []wire.Message, id string) wire.Message {
	t.Helper()
	for _, m := range ms {
		if m.CallID == id {
			return m
		}
	}
	t.Fatalf("no row %s in %+v", id, ms)
	return wire.Message{}
}

func ms(s string) int64 { return parseTime(s) }

// Claude Code: a background Agent call is tied to its subagent by its
// tool_result (agentId) and ends with the task-notification; a call that
// waits for its subagent records nothing of it until it ends, so the
// subagent's meta file ties them while it runs. Each row shows the
// subagent's newest row; its conversation reads as a chat.
func TestSubagentsClaude(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "projects", "-w")
	parent := filepath.Join(dir, "e4978557-3195-4fed-a1a6-c5ded7bbe5af.jsonl")
	subs := filepath.Join(dir, "e4978557-3195-4fed-a1a6-c5ded7bbe5af", "subagents")
	writeLines(t, parent,
		`{"type":"user","isSidechain":false,"message":{"role":"user","content":"start two agents"},"timestamp":"2026-12-05T10:17:17.105Z"}`,
		`{"type":"assistant","isSidechain":false,"message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_bg","name":"Agent","input":{"description":"Run sleep 15 and reply DONE","prompt":"Run sleep 15, then reply DONE.","subagent_type":"general-purpose","run_in_background":true}}]},"timestamp":"2026-12-05T10:17:18.616Z"}`,
		`{"type":"user","isSidechain":false,"message":{"role":"user","content":[{"tool_use_id":"toolu_bg","type":"tool_result","content":[{"type":"text","text":"Async agent launched successfully.\nagentId: a692119781b11fbc5"}]}]},"toolUseResult":{"isAsync":true,"status":"async_launched","agentId":"a692119781b11fbc5","description":"Run sleep 15 and reply DONE"},"timestamp":"2026-12-05T10:17:18.662Z"}`,
		`{"type":"assistant","isSidechain":false,"message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_fg","name":"Task","input":{"description":"Run the tests","prompt":"Run go test.","subagent_type":"general-purpose"}}]},"timestamp":"2026-12-05T10:17:19.000Z"}`,
	)
	writeLines(t, filepath.Join(subs, "agent-a692119781b11fbc5.meta.json"),
		`{"agentType":"general-purpose","description":"Run sleep 15 and reply DONE","toolUseId":"toolu_bg","requestShape":"background"}`)
	writeLines(t, filepath.Join(subs, "agent-a692119781b11fbc5.jsonl"),
		`{"parentUuid":null,"isSidechain":true,"agentId":"a692119781b11fbc5","type":"user","message":{"role":"user","content":"Run sleep 15, then reply DONE."},"timestamp":"2026-12-05T10:17:18.629Z"}`,
		`{"isSidechain":true,"agentId":"a692119781b11fbc5","type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_s1","name":"Bash","input":{"command":"sleep 15","description":"Pause for 15 seconds"}}]},"timestamp":"2026-12-05T10:17:19.745Z"}`,
	)
	writeLines(t, filepath.Join(subs, "agent-a0fg.meta.json"),
		`{"agentType":"general-purpose","description":"Run the tests","toolUseId":"toolu_fg"}`)
	child := filepath.Join(subs, "agent-a0fg.jsonl")
	writeLines(t, child,
		`{"parentUuid":null,"isSidechain":true,"agentId":"a0fg","type":"user","message":{"role":"user","content":"Run go test."},"timestamp":"2026-12-05T10:17:19.100Z"}`,
		`{"isSidechain":true,"agentId":"a0fg","type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Running them.\nAll packages pass."}]},"timestamp":"2026-12-05T10:17:25.000Z"}`,
	)

	// The chat view of transcript.get stays as it was.
	plain, err := ReadPage(parent, wire.HarnessClaude, 0, maxLimit)
	if err != nil {
		t.Fatal(err)
	}
	if r := row(t, plain.Messages, "toolu_bg"); r.Subagents != nil {
		t.Fatalf("plain page links subagents: %+v", r)
	}

	s := NewSubagents(parent, wire.HarnessClaude, 0)
	p, err := s.ReadPage(0, maxLimit)
	if err != nil {
		t.Fatal(err)
	}
	bg := wire.Subagent{ID: "a692119781b11fbc5", Name: "Run sleep 15 and reply DONE", Status: wire.SubagentRunning,
		Started: ms("2026-12-05T10:17:18.629Z"), Last: "Bash sleep 15"}
	fg := wire.Subagent{ID: "a0fg", Name: "Run the tests", Status: wire.SubagentRunning,
		Started: ms("2026-12-05T10:17:19.100Z"), Last: "All packages pass."}
	if got := row(t, p.Messages, "toolu_bg").Subagents; !reflect.DeepEqual(got, []wire.Subagent{bg}) {
		t.Fatalf("background row %+v", got)
	}
	if got := row(t, p.Messages, "toolu_fg").Subagents; !reflect.DeepEqual(got, []wire.Subagent{fg}) {
		t.Fatalf("waiting row %+v", got)
	}
	if u := s.Updates(); len(u) != 0 {
		t.Fatalf("updates before any change %+v", u)
	}

	// The background agent ends; the waiting call returns.
	appendLines(t, parent,
		`{"type":"user","isSidechain":false,"origin":{"kind":"task-notification"},"message":{"role":"user","content":"<task-notification>\n<task-id>a692119781b11fbc5</task-id>\n<tool-use-id>toolu_bg</tool-use-id>\n<status>completed</status>\n<summary>Agent \"Run sleep 15 and reply DONE\" finished</summary>\n<result>DONE</result>\n</task-notification>"},"timestamp":"2026-12-05T10:17:36.335Z"}`,
		`{"type":"user","isSidechain":false,"message":{"role":"user","content":[{"tool_use_id":"toolu_fg","type":"tool_result","content":[{"type":"text","text":"All packages pass."}]}]},"toolUseResult":{"status":"completed","agentId":"a0fg","content":[{"type":"text","text":"All packages pass."}]},"timestamp":"2026-12-05T10:17:40.000Z"}`,
	)
	tail, _, err := s.ReadFrom(p.End)
	if err != nil || len(tail) != 0 {
		t.Fatalf("tail %+v %v", tail, err)
	}
	bg.Status, bg.Ended = wire.SubagentCompleted, ms("2026-12-05T10:17:36.335Z")
	fg.Status, fg.Ended = wire.SubagentCompleted, ms("2026-12-05T10:17:40.000Z")
	want := []SubagentUpdate{{CallID: "toolu_bg", Subagents: []wire.Subagent{bg}}, {CallID: "toolu_fg", Subagents: []wire.Subagent{fg}}}
	if u := s.Updates(); !reflect.DeepEqual(u, want) {
		t.Fatalf("updates %+v, want %+v", u, want)
	}

	// What it wrote last before its end is read once more.
	appendLines(t, child, `{"isSidechain":true,"agentId":"a0fg","type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Done: 12 packages."}]},"timestamp":"2026-12-05T10:17:39.000Z"}`)
	s.Refresh()
	fg.Last = "Done: 12 packages."
	if u := s.Updates(); !reflect.DeepEqual(u, []SubagentUpdate{{CallID: "toolu_fg", Subagents: []wire.Subagent{fg}}}) {
		t.Fatalf("updates after refresh %+v", u)
	}

	conv, ok := s.Conversation("toolu_bg", "a692119781b11fbc5", 0)
	if !ok || conv.Subagent != bg || len(conv.Messages) != 2 || conv.Cursor != 0 {
		t.Fatalf("conversation %+v %v", conv, ok)
	}
	if m := conv.Messages[0]; m.Role != RoleUser || m.Text != "Run sleep 15, then reply DONE." {
		t.Fatalf("prompt row %+v", m)
	}
	if m := conv.Messages[1]; m.Role != RoleTool || m.ToolName != "Bash" || m.Text != "sleep 15" || m.CallID != "" {
		t.Fatalf("tool row %+v", m)
	}
	if _, ok := s.Conversation("toolu_fg", "a692119781b11fbc5", 0); ok {
		t.Fatal("conversation of another call's subagent")
	}
	if cs := s.Conversations("toolu_fg"); len(cs) != 1 || cs[0].Subagent != fg || len(cs[0].Messages) != 3 {
		t.Fatalf("conversations %+v", cs)
	}
}

// Codex: the SubAgentActivity events tie the spawned thread to the
// spawn_agent call and report its end; the thread's rollout may be under
// another day.
func TestSubagentsCodex(t *testing.T) {
	sessions := filepath.Join(t.TempDir(), "sessions")
	parent := filepath.Join(sessions, "2026", "12", "05", "rollout-2026-12-05T19-18-12-01a245b6-1d0a-7372-b639-400ef920c531.jsonl")
	writeLines(t, parent,
		`{"timestamp":"2026-12-05T10:18:12.619Z","type":"session_meta","payload":{"id":"01a245b6-1d0a-7372-b639-400ef920c531","cwd":"/w","originator":"codex-tui","source":"cli"}}`,
		`{"timestamp":"2026-12-05T10:18:14.550Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Spawn one sub-agent that replies PONG."}]}}`,
		`{"timestamp":"2026-12-05T10:18:15.792Z","type":"response_item","payload":{"type":"function_call","name":"spawn_agent","namespace":"collaboration","arguments":"{\"task_name\":\"pong\",\"message\":\"gAAAA\",\"fork_turns\":\"none\"}","call_id":"call_d0d3"}}`,
		`{"timestamp":"2026-12-05T10:18:15.964Z","type":"event_msg","payload":{"type":"item_completed","thread_id":"01a245b6-1d0a-7372-b639-400ef920c531","item":{"type":"SubAgentActivity","id":"call_d0d3","kind":"started","agent_thread_id":"01a245b6-2998-71c0-a922-8384e26b4219","agent_path":"/root/pong"}}}`,
		`{"timestamp":"2026-12-05T10:18:15.997Z","type":"response_item","payload":{"type":"function_call_output","call_id":"call_d0d3","output":"{\"task_name\":\"/root/pong\"}"}}`,
	)
	child := filepath.Join(sessions, "2026", "12", "06", "rollout-2026-12-06T00-00-01-01a245b6-2998-71c0-a922-8384e26b4219.jsonl")
	writeLines(t, child,
		`{"timestamp":"2026-12-05T10:18:15.832Z","type":"session_meta","payload":{"id":"01a245b6-2998-71c0-a922-8384e26b4219","parent_thread_id":"01a245b6-1d0a-7372-b639-400ef920c531","source":{"subagent":{"thread_spawn":{"parent_thread_id":"01a245b6-1d0a-7372-b639-400ef920c531","depth":1,"agent_path":"/root/pong","agent_nickname":"Linnaeus"}}}}}`,
		`{"timestamp":"2026-12-05T10:18:17.769Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"PONG"}],"phase":"final_answer"}}`,
	)

	s := NewSubagents(parent, wire.HarnessCodex, 0)
	p, err := s.ReadPage(0, maxLimit)
	if err != nil {
		t.Fatal(err)
	}
	sub := wire.Subagent{ID: "01a245b6-2998-71c0-a922-8384e26b4219", Name: "/root/pong", Status: wire.SubagentRunning,
		Started: ms("2026-12-05T10:18:15.832Z"), Last: "PONG"}
	if got := row(t, p.Messages, "call_d0d3").Subagents; !reflect.DeepEqual(got, []wire.Subagent{sub}) {
		t.Fatalf("spawn row %+v", got)
	}

	appendLines(t, parent,
		`{"timestamp":"2026-12-05T10:18:17.814Z","type":"event_msg","payload":{"type":"item_completed","thread_id":"01a245b6-1d0a-7372-b639-400ef920c531","item":{"type":"SubAgentActivity","id":"subagent-completed-01a245b6","kind":"completed","agent_thread_id":"01a245b6-2998-71c0-a922-8384e26b4219","agent_path":"/root/pong"}}}`)
	if _, _, err := s.ReadFrom(p.End); err != nil {
		t.Fatal(err)
	}
	sub.Status, sub.Ended = wire.SubagentCompleted, ms("2026-12-05T10:18:17.814Z")
	if u := s.Updates(); !reflect.DeepEqual(u, []SubagentUpdate{{CallID: "call_d0d3", Subagents: []wire.Subagent{sub}}}) {
		t.Fatalf("updates %+v", u)
	}
}

// omp: a task call starts several subagents, listed by its result; omp
// reports each one's end as it delivers its result. A subagent whose
// conversation is not written shows without its newest row.
func TestSubagentsOmp(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "--w--")
	parent := filepath.Join(dir, "2026-10-21T13-16-35-469Z_01a15e9b.jsonl")
	writeLines(t, parent,
		`{"type":"session","version":3,"id":"01a15e9b","timestamp":"2026-10-21T13:16:35.469Z","cwd":"/w"}`,
		`{"type":"message","id":"a1","timestamp":"2026-10-21T13:27:39.000Z","message":{"role":"assistant","content":[{"type":"toolCall","id":"toolu_task","name":"task","arguments":{"tasks":[{"name":"Vi00","task":"translate chunk 0"},{"name":"Vi01","task":"translate chunk 1"}]}}]}}`,
		`{"type":"message","id":"d5ece797","timestamp":"2026-10-21T13:27:40.415Z","message":{"role":"toolResult","toolCallId":"toolu_task","toolName":"task","content":[{"type":"text","text":"Spawned 2 background agents using task."}],"details":{"async":{"state":"running","jobId":"Vi00","type":"task"},"progress":[{"index":0,"id":"Vi00","agent":"task","status":"pending"},{"index":1,"id":"Vi01","agent":"task","status":"pending"}],"results":[]}}}`,
		`{"type":"custom_message","customType":"async-result","content":"<system-notice>\nBackground job Vi00 has completed.\n<task-result id=\"Vi00\" agent=\"task\" status=\"completed\" duration=\"26.9s\">\n<output>done</output>\n</task-result>\n</system-notice>","display":true,"timestamp":"2026-10-21T13:28:14.995Z"}`,
		`{"type":"message","id":"w1","timestamp":"2026-10-21T13:28:50.640Z","message":{"role":"toolResult","toolCallId":"toolu_wait","toolName":"wait","content":[{"type":"text","text":"## Completed (1)\n<task-result id=\"Vi01\" agent=\"task\" status=\"failed\" duration=\"3s\">\n</task-result>"}]}}`,
	)
	writeLines(t, filepath.Join(dir, "2026-10-21T13-16-35-469Z_01a15e9b", "Vi00.jsonl"),
		`{"type":"title","v":1,"title":"","updatedAt":"2026-10-21T13:27:41.000Z"}`,
		`{"type":"session","version":3,"id":"c0","timestamp":"2026-10-21T13:27:40.500Z","cwd":"/w"}`,
		`{"type":"message","id":"m1","timestamp":"2026-10-21T13:28:10.000Z","message":{"role":"assistant","content":[{"type":"text","text":"Wrote out_00.json"}]}}`,
	)

	p, err := NewSubagents(parent, wire.HarnessOmp, 0).ReadPage(0, maxLimit)
	if err != nil {
		t.Fatal(err)
	}
	want := []wire.Subagent{
		{ID: "Vi00", Status: wire.SubagentCompleted, Started: ms("2026-10-21T13:27:40.500Z"), Ended: ms("2026-10-21T13:28:14.995Z"), Last: "Wrote out_00.json"},
		{ID: "Vi01", Status: wire.SubagentFailed, Started: ms("2026-10-21T13:27:40.415Z"), Ended: ms("2026-10-21T13:28:50.640Z")},
	}
	if got := row(t, p.Messages, "toolu_task").Subagents; !reflect.DeepEqual(got, want) {
		t.Fatalf("task row %+v, want %+v", got, want)
	}
}

// A Codex subagent whose parent's turn ended before it (the parent did not
// wait) reports nothing to the parent: its own rollout tells that its turn
// was aborted.
func TestSubagentsCodexEndedWithoutReport(t *testing.T) {
	day := filepath.Join(t.TempDir(), "sessions", "2026", "12", "05")
	parent := filepath.Join(day, "rollout-2026-12-05T19-18-09-01a245b6-0ea7.jsonl")
	writeLines(t, parent,
		`{"timestamp":"2026-12-05T10:18:14.400Z","type":"response_item","payload":{"type":"function_call","name":"spawn_agent","arguments":"{\"task_name\":\"sleep_then_done\"}","call_id":"call_e7ca"}}`,
		`{"timestamp":"2026-12-05T10:18:14.503Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"SubAgentActivity","id":"call_e7ca","kind":"started","agent_thread_id":"01a245b6-2466","agent_path":"/root/sleep_then_done"}}}`,
		`{"timestamp":"2026-12-05T10:18:16.176Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t0"}}`,
	)
	writeLines(t, filepath.Join(day, "rollout-2026-12-05T19-18-14-01a245b6-2466.jsonl"),
		`{"timestamp":"2026-12-05T10:18:14.503Z","type":"session_meta","payload":{"id":"01a245b6-2466","source":{"subagent":{"thread_spawn":{"parent_thread_id":"01a245b6-0ea7","depth":1}}}}}`,
		`{"timestamp":"2026-12-05T10:18:14.600Z","type":"event_msg","payload":{"type":"task_started","turn_id":"t1"}}`,
		`{"timestamp":"2026-12-05T10:18:16.181Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Starting the sleep."}]}}`,
		`{"timestamp":"2026-12-05T10:18:16.182Z","type":"event_msg","payload":{"type":"turn_aborted","turn_id":"t1","reason":"interrupted"}}`,
	)
	p, err := NewSubagents(parent, wire.HarnessCodex, 0).ReadPage(0, maxLimit)
	if err != nil {
		t.Fatal(err)
	}
	want := []wire.Subagent{{ID: "01a245b6-2466", Name: "/root/sleep_then_done", Status: wire.SubagentFailed,
		Started: ms("2026-12-05T10:18:14.503Z"), Ended: ms("2026-12-05T10:18:16.182Z"), Last: "Starting the sleep."}}
	if got := row(t, p.Messages, "call_e7ca").Subagents; !reflect.DeepEqual(got, want) {
		t.Fatalf("spawn row %+v, want %+v", got, want)
	}
}

// A subagent whose end the transcript never reports, and that started
// before the agent's process did (the process before it died under it, and
// `claude --resume` writes on), failed when that process began; one the
// process started runs.
func TestSubagentsOfAnEarlierProcessFailed(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "projects", "-w")
	parent := filepath.Join(dir, "e4978557.jsonl")
	writeLines(t, parent,
		`{"type":"assistant","isSidechain":false,"message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_old","name":"Agent","input":{"description":"Old work","prompt":"p","run_in_background":true}}]},"timestamp":"2026-12-05T10:17:18.616Z"}`,
		`{"type":"user","isSidechain":false,"message":{"role":"user","content":[{"tool_use_id":"toolu_old","type":"tool_result","content":[{"type":"text","text":"Async agent launched successfully.\nagentId: aold"}]}]},"toolUseResult":{"isAsync":true,"status":"async_launched","agentId":"aold"},"timestamp":"2026-12-05T10:17:18.662Z"}`,
		`{"type":"assistant","isSidechain":false,"message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_new","name":"Agent","input":{"description":"New work","prompt":"p","run_in_background":true}}]},"timestamp":"2026-12-05T10:30:00.000Z"}`,
		`{"type":"user","isSidechain":false,"message":{"role":"user","content":[{"tool_use_id":"toolu_new","type":"tool_result","content":[{"type":"text","text":"Async agent launched successfully.\nagentId: anew"}]}]},"toolUseResult":{"isAsync":true,"status":"async_launched","agentId":"anew"},"timestamp":"2026-12-05T10:30:00.100Z"}`,
	)
	restart := ms("2026-12-05T10:29:00.000Z")
	p, err := NewSubagents(parent, wire.HarnessClaude, restart).ReadPage(0, maxLimit)
	if err != nil {
		t.Fatal(err)
	}
	old := []wire.Subagent{{ID: "aold", Status: wire.SubagentFailed, Started: ms("2026-12-05T10:17:18.662Z"), Ended: restart}}
	if got := row(t, p.Messages, "toolu_old").Subagents; !reflect.DeepEqual(got, old) {
		t.Fatalf("earlier process's row %+v, want %+v", got, old)
	}
	running := []wire.Subagent{{ID: "anew", Status: wire.SubagentRunning, Started: ms("2026-12-05T10:30:00.100Z")}}
	if got := row(t, p.Messages, "toolu_new").Subagents; !reflect.DeepEqual(got, running) {
		t.Fatalf("this process's row %+v, want %+v", got, running)
	}
}
