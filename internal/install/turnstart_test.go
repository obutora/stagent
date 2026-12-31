package install

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// turnStart runs script with node in a directory of its own. The script
// loads the extension there (ext) with a stand-in for stagent's binary that
// reports a prompt only after hookTakes, making the file reported. It
// prints what it saw as JSON.
func turnStart(t *testing.T, ext, source, hookTakes, script string) map[string]bool {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("node or sh not available")
	}
	home := t.TempDir()
	bin := filepath.Join(home, ".ssh-term", "agent", "bin", "stagent")
	reported := filepath.Join(home, "reported")
	writeFile(t, bin, "#!/bin/sh\np=$(cat)\ncase \"$p\" in *UserPromptSubmit*) sleep "+hookTakes+"; : > "+shellQuote(reported)+";; esac\n")
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(home, ext), strings.Replace(source, "@BIN@", jsString(bin), 1))
	writeFile(t, filepath.Join(home, "run.mjs"), `import fs from "node:fs";
const reported = () => fs.existsSync(`+jsString(reported)+`);
`+script)
	cmd := exec.Command(node, "run.mjs")
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
	out, err := cmd.CombinedOutput()
	if err != nil {
		if strings.Contains(string(out), "ERR_UNKNOWN_FILE_EXTENSION") || strings.Contains(string(out), "ERR_UNSUPPORTED_NODE_MODULES_TYPE_STRIPPING") {
			t.Skip("this node does not strip TypeScript types")
		}
		t.Fatalf("node: %v\n%s", err, out)
	}
	line := strings.TrimSpace(string(out))
	var saw map[string]bool
	if err := json.Unmarshal([]byte(line[strings.LastIndexByte(line, '\n')+1:]), &saw); err != nil {
		t.Fatalf("node printed %q: %v", out, err)
	}
	return saw
}

// hurried makes a script's timers a hundred times as fast: the limit of a
// wait comes at a tenth of a second.
const hurried = `const real = setTimeout;
globalThis.setTimeout = (f, ms) => real(f, ms / 100);
`

// The daemon records the files before the hook that told of a prompt
// returns, so the agent must not go on before that hook ended, and not wait
// for ever on one that hangs.
func TestAgentsWaitForTheHookOfAPrompt(t *testing.T) {
	const pi = `const { default: load } = await import("./ext.ts");
const handlers = {};
load({ on: (ev, fn) => (handlers[ev] ??= []).push(fn) });
const ctx = { cwd: "/w", hasUI: true, sessionManager: { getSessionId: () => "s", getSessionFile: () => "/t/s.jsonl", getHeader: () => ({}) } };
for (const fn of handlers.before_agent_start) await fn({ prompt: "p" }, ctx);
console.log(JSON.stringify({ reported: reported() }));
`
	const openCode = `const { default: plugin } = await import("./ext.mjs");
process.argv = [process.argv[0], "opencode", "serve", "--stdio"];
const before = [];
let handled;
const taken = new Promise((r) => (handled = r));
await plugin.setup({
  tool: { hook: async (name, fn) => { if (name === "execute.before") before.push(fn); } },
  event: {
    subscribe: () => (async function* () {
      yield { type: "session.execution.started", data: { sessionID: "ses_1" } };
      handled();
      await new Promise(() => {});
    })(),
  },
});
await taken;
for (const fn of before) await fn({ tool: "write", sessionID: "ses_1", input: {} });
console.log(JSON.stringify({ reported: reported() }));
process.exit(0);
`
	for _, c := range []struct{ name, file, source, script string }{
		{"omp", "ext.ts", ompExtensionSource, pi},
		{"pi", "ext.ts", piExtensionSource, pi},
		{"opencode", "ext.mjs", openCodePlugin, openCode},
	} {
		t.Run(c.name, func(t *testing.T) {
			if saw := turnStart(t, c.file, c.source, "0.4", c.script); !saw["reported"] {
				t.Error("the agent went on before the hook ended")
			}
			if saw := turnStart(t, c.file, c.source, "4", hurried+c.script); saw["reported"] {
				t.Error("the agent waited for a hook that hangs")
			}
		})
	}
}
