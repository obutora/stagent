package transcript

import (
	"path/filepath"
	"testing"

	"github.com/obutora/stagent/internal/wire"
)

// Claude Code records trimmed to what the parser reads: a Bash call, an
// Edit call, its result and the assistant's text after it.
const (
	lastToolBash   = `{"type":"assistant","isSidechain":false,"timestamp":"2026-12-01T10:00:00.000Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"npm test"}}]}}`
	lastToolEdit   = `{"type":"assistant","isSidechain":false,"timestamp":"2026-12-01T10:00:05.000Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_2","name":"Edit","input":{"file_path":"/repo/src/Pricing.svelte","old_string":"a","new_string":"b"}}]}}`
	lastToolResult = `{"type":"user","isSidechain":false,"timestamp":"2026-12-01T10:00:06.000Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_2","content":"The file has been updated."}]}}`
	lastToolText   = `{"type":"assistant","isSidechain":false,"timestamp":"2026-12-01T10:00:07.000Z","message":{"role":"assistant","content":[{"type":"text","text":"Updated the price table."}]}}`
)

// LastTool is the newest tool call as one line (tool and summary), past
// its output and the text after it; "" for a transcript without a call
// since the time asked (the last turn's calls before a new prompt).
func TestLastTool(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.jsonl")
	writeLines(t, path, lastToolText)
	if got, err := LastTool(path, wire.HarnessClaude, 0); err != nil || got != "" {
		t.Fatalf("no call: %q, %v", got, err)
	}
	appendLines(t, path, lastToolBash, lastToolEdit, lastToolResult, lastToolText)
	if got, err := LastTool(path, wire.HarnessClaude, 0); err != nil || got != "Edit /repo/src/Pricing.svelte" {
		t.Fatalf("got %q, %v; want the Edit call", got, err)
	}
	// 2026-12-01T10:00:06Z: after the Edit call.
	if got, err := LastTool(path, wire.HarnessClaude, 1796119206000); err != nil || got != "" {
		t.Fatalf("since after the calls: %q, %v", got, err)
	}
}
