package transcript

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/obutora/stagent/internal/wire"
)

// The file-changing calls of each fixture by call id, with the lines each
// adds and removes as its input tells (Copilot CLI's fixture has none: see
// TestCopilotChanges).
var changeFixtureWant = map[string]map[string][]wire.FileChange{
	// Edit "a := 1" → "a := 2".
	wire.HarnessClaude: {"toolu_edit00000001": {{Path: "/home/user/proj/main.go", Added: 1, Removed: 1}}},
	// apply_patch "-a = 1" "+a = 2".
	wire.HarnessCodex: {"call_wUXc9SdtJ6vy3seiptISEhmV": {{Path: "/home/user/proj/config.toml", Added: 1, Removed: 1}}},
	// write "content 2", "content 3", "content 5", "content 6", "content 7".
	wire.HarnessOmp: {
		"toolu_015DdXLszoJMbdaBBSvaGoB7": {{Path: "src/file2.ts", Added: 1}},
		"toolu_01HBv4dQLzCh3TyfApwKLrEd": {{Path: "src/file3.ts", Added: 1}},
		"toolu_01E4rVU6N8SWCSiBMJrg5Ndp": {{Path: "src/file5.ts", Added: 1}},
		"toolu_01KSkQCLqdCtTGntkWTYsQ8C": {{Path: "src/file6.ts", Added: 1}},
		"toolu_01V7jQaZ1Qdkt3j6WLmkUmf3": {{Path: "src/file7.ts", Added: 1}},
	},
	// edit, one edit "retries: undefined" → "retries: 3".
	wire.HarnessPi: {"toolu_04": {{Path: "src/config.ts", Added: 1, Removed: 1}}},
	// write_file / write of "written by the mock model\n".
	wire.HarnessQwen:     {"call_mwjh5e9f7": {{Path: "/home/user/proj/mock_write.txt", Added: 1}}},
	wire.HarnessOpenCode: {"call_mwjh4h7u9": {{Path: "mock_write.txt", Added: 1}}},
	wire.HarnessGrok:     {"call_mwjh2ncc9": {{Path: "/home/u/proj/mock_write.txt", Added: 1}}},
	// write_file of "hi\n".
	wire.HarnessAntigravity: {"23": {{Path: "/tmp/outside.txt", Added: 1}}},
}

// Every tool row of every fixture carries its call id, and the
// file-changing calls their changes; no other row has changes.
func TestCallIDsAndChanges(t *testing.T) {
	for h := range fixtureWant {
		t.Run(h, func(t *testing.T) {
			p, err := ReadPage(fixture(h), h, 0, maxLimit)
			if err != nil {
				t.Fatal(err)
			}
			want := changeFixtureWant[h]
			got := map[string][]wire.FileChange{}
			for _, m := range p.Messages {
				if (m.CallID != "") != (m.Role == RoleTool) {
					t.Errorf("call_id %q on a %s row: %+v", m.CallID, m.Role, m)
				}
				if m.Changes != nil {
					got[m.CallID] = m.Changes
				}
			}
			if len(want) == 0 {
				want = map[string][]wire.FileChange{}
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("changes by call id = %+v, want %+v", got, want)
			}
		})
	}
}

// Copilot CLI's edit (old_str → new_str) and create (file_text).
func TestCopilotChanges(t *testing.T) {
	p := filepath.Join(t.TempDir(), "events.jsonl")
	rec := `{"type":"assistant.message","id":"e1","timestamp":"2026-10-19T15:20:07.000Z","data":{"messageId":"m1","content":"","toolRequests":[` +
		`{"toolCallId":"t1","name":"edit","arguments":{"path":"/p/config.go","old_str":"a\nb\nc","new_str":"a\nB\nc\nd"}},` +
		`{"toolCallId":"t2","name":"create","arguments":{"path":"/p/new.go","file_text":"package p\n\nfunc F() {}\n"}}]}}` + "\n"
	if err := os.WriteFile(p, []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	page, err := ReadPage(p, wire.HarnessCopilot, 0, maxLimit)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]wire.FileChange{}
	for _, m := range page.Messages {
		got[m.CallID] = m.Changes
	}
	want := map[string][]wire.FileChange{
		"t1": {{Path: "/p/config.go", Added: 2, Removed: 1}},
		"t2": {{Path: "/p/new.go", Added: 3}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("changes %+v, want %+v", got, want)
	}
}

// What each input shape of a file-changing tool counts as.
func TestToolChanges(t *testing.T) {
	cases := []struct {
		name, input string
		want        []wire.FileChange
	}{
		// Claude Code's MultiEdit: every edit counts.
		{"MultiEdit", `{"file_path":"/p/a.go","edits":[{"old_string":"x","new_string":"y"},{"old_string":"m","new_string":"m\nn"}]}`,
			[]wire.FileChange{{Path: "/p/a.go", Added: 2, Removed: 1}}},
		// OpenCode's edit.
		{"edit", `{"filePath":"/p/b.go","oldString":"1\n2\n3\n","newString":"1\n3\n"}`,
			[]wire.FileChange{{Path: "/p/b.go", Removed: 1}}},
		// Antigravity CLI's edit_file, replace_file_content,
		// multi_replace_file_content, write_to_file.
		{"edit_file", `{"Path":"/p/c.go","Target":"x","Replacement":"y\nz"}`,
			[]wire.FileChange{{Path: "/p/c.go", Added: 2, Removed: 1}}},
		{"replace_file_content", `{"TargetFile":"/p/d.go","TargetContent":"x","ReplacementContent":"y"}`,
			[]wire.FileChange{{Path: "/p/d.go", Added: 1, Removed: 1}}},
		{"multi_replace_file_content", `{"TargetFile":"/p/e.go","ReplacementChunks":[{"TargetContent":"a","ReplacementContent":"b"},{"TargetContent":"c\nd","ReplacementContent":""}]}`,
			[]wire.FileChange{{Path: "/p/e.go", Added: 1, Removed: 3}}},
		{"write_to_file", `{"TargetFile":"/p/f.go","CodeContent":"1\n2"}`,
			[]wire.FileChange{{Path: "/p/f.go", Added: 2}}},
		// A patch: every file of it, a move under its new path; a deleted
		// file's text is not in the patch.
		{"apply_patch", "*** Begin Patch\n*** Update File: a.go\n*** Move to: b.go\n@@ func f\n ctx\n-x\n+y\n+z\n*** Add File: c.go\n+1\n+2\n*** Delete File: d.go\n*** End Patch",
			[]wire.FileChange{{Path: "b.go", Added: 2, Removed: 1}, {Path: "c.go", Added: 2}, {Path: "d.go"}}},
		// A patch in a shell command's heredoc.
		{"exec_command", `{"cmd":"apply_patch <<'EOF'\n*** Begin Patch\n*** Add File: y.go\n+package y\n*** End Patch\nEOF"}`,
			[]wire.FileChange{{Path: "y.go", Added: 1}}},
		// A notebook cell, an AST rewrite: the file, its lines unknown.
		{"NotebookEdit", `{"notebook_path":"/p/n.ipynb","new_source":"print(1)"}`,
			[]wire.FileChange{{Path: "/p/n.ipynb"}}},
		{"Bash", `{"command":"ls"}`, nil},
	}
	for _, c := range cases {
		m, _ := toolCall(c.name, "id", c.input, "", 0).message()
		if !reflect.DeepEqual(m.Changes, c.want) {
			t.Errorf("%s %s: %+v, want %+v", c.name, c.input, m.Changes, c.want)
		}
	}
}
