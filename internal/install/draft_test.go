package install

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/obutora/stagent/internal/draft"
)

// omp's and Pi's extensions write the reply as it streams where `stagent
// follow` reads it, not that of a user or tool message.
func TestExtensionsWriteTheDraft(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in stagent is a shell script")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available")
	}
	for id, source := range map[string]string{"omp": ompExtensionSource, "pi": piExtensionSource} {
		home := t.TempDir()
		root := filepath.Join(home, ".ssh-term", "agent")
		writeFile(t, filepath.Join(root, "bin", "stagent"), "#!/bin/sh\n")
		ext := filepath.Join(home, "ext.ts")
		writeFile(t, ext, source)
		file := draft.Path(filepath.Join(root, "state", "drafts"), id, "/t/s-1.jsonl")
		runner := `
import fs from "node:fs";
const [ext, file] = process.argv.slice(1);
process.argv.length = 2;
const mod = await import(ext);
const handlers = {};
mod.default({ on: (ev, fn) => (handlers[ev] ??= []).push(fn) });
const ctx = { cwd: "/w", hasUI: true, sessionManager: { getSessionId: () => "s-1", getSessionFile: () => "/t/s-1.jsonl", getHeader: () => ({}) } };
const emit = (type, role, ...texts) => { for (const fn of handlers[type] ?? []) fn({ type, message: { role, content: texts.map((text) => ({ type: "text", text })) } }, ctx); };
const show = () => { const d = JSON.parse(fs.readFileSync(file, "utf8")); console.log(JSON.stringify(d.text), d.final); return d.id; };
emit("message_start", "assistant");
emit("message_update", "assistant", "He");
emit("message_update", "assistant", "Hello");
await new Promise((r) => setTimeout(r, 250));
const first = show();
emit("message_end", "user", "a prompt");
emit("message_end", "toolResult", "an output");
show();
emit("message_end", "assistant", "Hello", "world\n");
if (show() !== first) console.log("id changed");
emit("message_start", "assistant");
emit("message_end", "assistant", "Next");
if (show() === first) console.log("id kept");
`
		cmd := exec.Command(node, "--input-type=module", "-e", runner, ext, file)
		cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
		b, err := cmd.CombinedOutput()
		if strings.Contains(string(b), "ERR_UNKNOWN_FILE_EXTENSION") || strings.Contains(string(b), "ERR_UNSUPPORTED_NODE_MODULES_TYPE_STRIPPING") {
			t.Skip("this node does not strip TypeScript types")
		}
		want := "\"Hello\" false\n\"Hello\" false\n\"Hello\\n\\nworld\" true\n\"Next\" true\n"
		// Node may warn about type stripping on stderr.
		if err != nil || !strings.Contains(string(b), want) || strings.Contains(string(b), "id ") {
			t.Errorf("%s: %v\n%s\nwant\n%s", id, err, b, want)
		}
	}
}

// OpenCode's plugin writes the texts of the message being written, without
// a hook for them.
func TestOpenCodePluginWritesTheDraft(t *testing.T) {
	const sid = "ses_1"
	text := func(typ string, ordinal int, field, s string) pluginStep {
		return pluginStep{event: ev("session.text."+typ, map[string]any{"sessionID": sid, "assistantMessageID": "msg_1", "ordinal": ordinal, field: s})}
	}
	started := pluginStep{ev("session.execution.started", map[string]any{"sessionID": sid}), []string{"UserPromptSubmit", "Transcript"}}
	for _, c := range []struct {
		steps []pluginStep
		want  draft.Draft
	}{
		// The hooks after the texts keep node alive until they are written.
		{[]pluginStep{started, text("delta", 0, "delta", "Hel"), text("delta", 0, "delta", "lo"),
			{ev("session.step.ended", map[string]any{"sessionID": sid}), []string{"Transcript"}},
			{ev("permission.replied", map[string]any{"sessionID": sid}), []string{"PermissionReplied"}}},
			draft.Draft{ID: "msg_1", Text: "Hello"}},
		{[]pluginStep{started, text("delta", 0, "delta", "Hel"), text("ended", 0, "text", "Hello"),
			text("delta", 1, "delta", "wor"), text("ended", 1, "text", "world")},
			draft.Draft{ID: "msg_1", Text: "Hello\n\nworld", Final: true}},
	} {
		calls, state := runOpenCodePluginIn(t, t.TempDir(), []string{"serve", "--stdio"}, c.steps, false)
		if got, want := hookNames(t, calls), stepHooks(c.steps); !slices.Equal(got, want) {
			t.Errorf("hooks %v, want %v", got, want)
		}
		d, err := draft.Read(draft.Path(filepath.Join(state, "drafts"), "opencode", sid+".jsonl"))
		if err != nil || d != c.want {
			t.Errorf("draft %+v, %v, want %+v", d, err, c.want)
		}
	}
}
