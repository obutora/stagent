package transcript

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/obutora/stagent/internal/wire"
)

// A call's detail: its whole input as recorded, its output, the patch of a
// file-changing call.
func TestReadDetail(t *testing.T) {
	cases := []struct {
		harness, callID string
		want            Detail
	}{
		{wire.HarnessClaude, "toolu_edit00000001", Detail{Found: true,
			Input:  `{"file_path":"/home/user/proj/main.go","old_string":"a := 1","new_string":"a := 2"}`,
			Output: "The file /home/user/proj/main.go has been updated.",
			Patch:  "--- /home/user/proj/main.go\n+++ /home/user/proj/main.go\n@@ -1 +1 @@\n-a := 1\n+a := 2\n"}},
		// An image output.
		{wire.HarnessClaude, "toolu_read00000001", Detail{Found: true,
			Input: `{"file_path":"/home/user/proj/logo.png"}`, Output: "[image]"}},
		// A free-form patch, no output recorded.
		{wire.HarnessCodex, "call_wUXc9SdtJ6vy3seiptISEhmV", Detail{Found: true,
			Input: "*** Begin Patch\n*** Update File: /home/user/proj/config.toml\n@@\n-a = 1\n+a = 2\n*** End Patch\n",
			Patch: "--- /home/user/proj/config.toml\n+++ /home/user/proj/config.toml\n@@ -1 +1 @@\n-a = 1\n+a = 2\n"}},
		// A whole-file write: every line added. Turned down: the output is
		// its refusal.
		{wire.HarnessQwen, "call_mwjh5e9f7", Detail{Found: true,
			Input:  `{"file_path":"/home/user/proj/mock_write.txt","content":"written by the mock model\n"}`,
			Output: "[Operation Cancelled] Reason: User did not allow tool call",
			Patch:  "--- /dev/null\n+++ /home/user/proj/mock_write.txt\n@@ -0,0 +1 @@\n+written by the mock model\n"}},
		{wire.HarnessClaude, "toolu_unknown", Detail{}},
		{wire.HarnessClaude, "", Detail{}},
	}
	for _, c := range cases {
		got, err := ReadDetail(fixture(c.harness), c.harness, c.callID)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("%s %q:\n got %+v\nwant %+v", c.harness, c.callID, got, c.want)
		}
	}
}

// A question's output is its answer row: the answers, or its dismissal.
func TestReadDetailQuestion(t *testing.T) {
	for _, c := range []struct{ file, harness, callID, output string }{
		{"claude-ask", wire.HarnessClaude, "toolu_01XWZsjyAfwQh2SEHLta6WaC", "label 2"},
		{"omp-ask", wire.HarnessOmp, "toolu_018YLw9C28uDSi3EbpBfdXrY", "Question dismissed"},
	} {
		got, err := ReadDetail(filepath.Join("testdata", c.file+".jsonl"), c.harness, c.callID)
		if err != nil || !got.Found || got.Output != c.output {
			t.Errorf("%s %s: %+v %v, want output %q", c.file, c.callID, got, err, c.output)
		}
	}
}

// Antigravity CLI's call ids are not in its records (a result's step): its
// call and its result are found all the same.
func TestReadDetailAntigravity(t *testing.T) {
	got, err := ReadDetail(fixture(wire.HarnessAntigravity), wire.HarnessAntigravity, "23")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Found || got.Input != `{"Content": "hi\n", "Overwrite": true, "Path": "/tmp/outside.txt"}` ||
		!strings.Contains(got.Output, "user denied permission for write_file") ||
		got.Patch != "--- /dev/null\n+++ /tmp/outside.txt\n@@ -0,0 +1 @@\n+hi\n" {
		t.Fatalf("detail %+v", got)
	}
}

// Input, output and patch are each cut to their limit: the input and output
// on a character, the patch after its last whole line.
func TestReadDetailTruncates(t *testing.T) {
	big := strings.Repeat("é", maxDetailInput) // 2 bytes each: twice the limit
	var content strings.Builder
	for content.Len() <= maxDetailPatch {
		content.WriteString("a line of the written file\n")
	}
	input, _ := json.Marshal(map[string]string{"file_path": "/p/big.txt", "content": content.String(), "note": big})
	output, _ := json.Marshal(strings.Repeat("o", maxDetailOutput+10))
	p := filepath.Join(t.TempDir(), "s.jsonl")
	data := `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_big","name":"Write","input":` + string(input) + `}]},"timestamp":"2026-09-30T00:00:00Z"}` + "\n" +
		`{"type":"user","message":{"role":"user","content":[{"tool_use_id":"toolu_big","type":"tool_result","content":` + string(output) + `}]},"timestamp":"2026-09-30T00:00:01Z"}` + "\n"
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadDetail(p, wire.HarnessClaude, "toolu_big")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Found || !got.Truncated {
		t.Fatalf("found %v truncated %v", got.Found, got.Truncated)
	}
	for name, s := range map[string]struct {
		text  string
		limit int
	}{"input": {got.Input, maxDetailInput}, "output": {got.Output, maxDetailOutput}, "patch": {got.Patch, maxDetailPatch}} {
		if len(s.text) > s.limit || len(s.text) < s.limit-100 || !utf8.ValidString(s.text) {
			t.Errorf("%s: %d bytes (limit %d), valid UTF-8 %v", name, len(s.text), s.limit, utf8.ValidString(s.text))
		}
	}
	if !strings.HasSuffix(got.Patch, "\n+a line of the written file\n") {
		t.Errorf("patch not cut after a whole line: …%q", got.Patch[len(got.Patch)-40:])
	}

	// Under the limits nothing is cut.
	small, err := ReadDetail(fixture(wire.HarnessClaude), wire.HarnessClaude, "toolu_edit00000001")
	if err != nil || small.Truncated {
		t.Fatalf("small detail truncated: %+v %v", small, err)
	}
}
