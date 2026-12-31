package install

import (
	"bytes"
	"strconv"
	"strings"
)

// The harnesses of the Pi family (omp, Pi) load a TypeScript extension of
// stagent's that runs `stagent hook <id>` itself. The extensions share
// their header, helpers and the way they send an event; each harness adds
// how it tells a session that is not the user's and which of its events it
// reports. The harness waits on none of the hooks but the one of a prompt
// (hookEnd): the daemon records the files before the turn until it returns.

// extensionTarget is the extension file of stagent's at path that harness
// id (omp, Pi) loads, written as source.
func (e *env) extensionTarget(id, path, source string) *target {
	return &target{
		id: id, path: path, owned: true, mode: 0o644,
		identify: "whole file (first line " + extensionMarker + ")",
		add: func(cur []byte) (addResult, error) {
			if cur != nil && !isOurExtension(cur) {
				return addResult{}, unmanagedFile(path + " exists and is not managed by stagent; left unchanged")
			}
			return addResult{after: []byte(source), summary: "install the " + id + " extension that reports session events to stagent"}, nil
		},
		remove: func(cur []byte, _ *ConfigEntry) ([]byte, error) {
			if !isOurExtension(cur) {
				return cur, nil
			}
			return nil, nil
		},
		present: func(cur []byte) string {
			if isOurExtension(cur) {
				return "stagent " + id + " extension"
			}
			return ""
		},
	}
}

// extensionMarker is the first line of an extension of stagent's; it
// identifies the file as ours.
const extensionMarker = "// installed by ssh-term (stagent integrate); managed file"

func isOurExtension(b []byte) bool {
	return bytes.HasPrefix(b, []byte(extensionMarker))
}

// extension is the source of a harness's extension, composed by source.
type extension struct {
	// id is the harness id, the argument of `stagent hook`; name is how the
	// comments call the harness.
	id, name string
	// nested declares the constant nested: the harness runs as a session
	// that is not the user's.
	nested string
	// local declares what the harness's send and handlers use besides the
	// shared helpers.
	local string
	// skip is the expression of ctx that makes send report nothing.
	skip string
	// payload adds fields to the payload, one per line.
	payload string
	// handlers is the body of the default export: the handlers of the
	// harness's events.
	handlers string
}

// source is the extension's file: the marker, the header, nested, the
// shared helpers, local, send, and the default export.
func (x extension) source() string {
	var b strings.Builder
	b.WriteString(extensionMarker + "\n")
	b.WriteString("// SSH Term Agent Mode: reports " + x.name + " session events to the local stagent daemon.\n")
	b.WriteString("// Removed by `stagent uninstall --level unhook` (or `stagent integrate --remove " + x.id + "`).\n")
	b.WriteString("// @ts-nocheck\n\n")
	b.WriteString("import { spawn } from \"node:child_process\";\nimport fs from \"node:fs\";\nimport path from \"node:path\";\n\n")
	b.WriteString(x.nested + "\n")
	b.WriteString(extensionHelpers + "\n")
	b.WriteString(extensionDraft + "\n")
	b.WriteString("const HARNESS = \"" + x.id + "\";\n" + extensionReply + "\n")
	if x.local != "" {
		b.WriteString(x.local + "\n")
	}
	b.WriteString(extensionRemember + "\n")
	b.WriteString(extensionHookEnd + "\n")
	b.WriteString("function send(event: string, ctx: any, message?: string, tool?: { name: string; input: unknown }): any {\n")
	b.WriteString("  if (" + x.skip + ") return;\n")
	b.WriteString(`  remember(ctx);
  const bin = stagentBin();
  if (!bin) return;
  const payload: Record<string, unknown> = {
    hook_event_name: event,
    session_id: last.sessionId,
    transcript_path: last.transcriptPath,
    cwd: last.cwd || process.cwd(),
`)
	b.WriteString(x.payload)
	b.WriteString(`  };
  if (message) payload.message = message;
  if (tool) {
    payload.tool_name = tool.name;
    payload.tool_input = tool.input;
  }
  try {
    const child = spawn(bin, ["hook", "` + x.id + `"], {
      stdio: ["pipe", "ignore", "ignore"],
      detached: true,
      windowsHide: true,
    });
    child.on("error", () => {});
    child.stdin.on("error", () => {});
    child.stdin.end(JSON.stringify(payload));
    child.unref();
    return child;
  } catch {}
}

export default function (pi) {
  if (nested) return;
`)
	b.WriteString(x.handlers)
	b.WriteString(`  // The reply as it streams.
  pi.on("message_start", (event, ctx) => {
    if (event?.message?.role === "assistant") replies += 1;
  });
  pi.on("message_update", (event, ctx) => {
    if (!(` + x.skip + `)) keepReply(ctx, event?.message, false);
  });
  pi.on("message_end", (event, ctx) => {
    if (!(` + x.skip + `)) keepReply(ctx, event?.message, true);
  });
`)
	b.WriteString("}\n")
	return b.String()
}

// extensionHookEnd waits for a hook that send started, no longer than the
// harnesses with hooks of their own wait for theirs (hookTimeoutSec).
var extensionHookEnd = `// Resolves when the hook ended, or after a while.
function hookEnd(child: any): Promise<void> | undefined {
  if (!child) return undefined;
  return new Promise((resolve) => {
    const timer = setTimeout(resolve, ` + strconv.Itoa(hookTimeoutSec*1000) + `);
    const end = () => {
      clearTimeout(timer);
      resolve();
    };
    child.on("error", end);
    child.on("exit", end);
  });
}
`

// extensionHelpers finds stagent's binary (none when it is missing) and
// takes the text of a prompt and of the assistant's last message.
const extensionHelpers = `function stagentBin(): string | undefined {
  const home = process.env.HOME || process.env.USERPROFILE;
  if (!home) return undefined;
  const exe = process.platform === "win32" ? "stagent.exe" : "stagent";
  const bin = path.join(home, ".ssh-term", "agent", "bin", exe);
  try {
    return fs.existsSync(bin) ? bin : undefined;
  } catch {
    return undefined;
  }
}

function text(v: unknown, max = 2000): string | undefined {
  if (typeof v !== "string" || v.length === 0) return undefined;
  return v.length > max ? v.slice(0, max) : v;
}

function assistantText(messages: unknown): string | undefined {
  if (!Array.isArray(messages)) return undefined;
  for (let i = messages.length - 1; i >= 0; i -= 1) {
    const m = messages[i] as any;
    if (m?.role !== "assistant") continue;
    if (typeof m.content === "string") return text(m.content);
    if (!Array.isArray(m.content)) return undefined;
    let out = "";
    for (const part of m.content) {
      if (part?.type === "text" && typeof part.text === "string") out += part.text;
    }
    return text(out);
  }
  return undefined;
}
`

// extensionDraft writes the reply being written where `stagent follow`
// reads it (package draft: <state>/drafts/<harness>/<transcript's file
// name>, {id, text, final}), at most every 150 ms and at once when it is
// final. text is called only when it is written: it comes with every token.
// Plain JavaScript, shared with OpenCode's plugin.
const extensionDraft = `// The reply being written, for the chat view: a small file, replaced as the
// text grows and removed by the hook of the next prompt.
let draftNext;
let draftTimer;
let draftAt = 0;

function flushDraft() {
  clearTimeout(draftTimer);
  draftTimer = undefined;
  const d = draftNext;
  draftNext = undefined;
  if (!d) return;
  draftAt = Date.now();
  try {
    const text = d.text();
    if (!text) return;
    fs.mkdirSync(path.dirname(d.file), { recursive: true, mode: 0o700 });
    const tmp = d.file + ".tmp" + process.pid;
    fs.writeFileSync(tmp, JSON.stringify({ id: d.id, text, final: d.final }), { mode: 0o600 });
    fs.renameSync(tmp, d.file);
  } catch {}
}

function keepDraft(bin, harness, transcript, id, text, final) {
  const file = path.join(path.dirname(path.dirname(bin)), "state", "drafts", harness, path.basename(transcript));
  draftNext = { file, id, text, final };
  if (final) {
    flushDraft();
  } else if (!draftTimer) {
    draftTimer = setTimeout(flushDraft, Math.max(0, draftAt + 150 - Date.now()));
    draftTimer.unref?.();
  }
}
`

// extensionReply reads the reply out of the Pi family's message events; its
// texts are joined as the transcript's reader joins them.
const extensionReply = `let replies = 0;

function replyText(message: any): string {
  if (!Array.isArray(message?.content)) return "";
  const texts: string[] = [];
  for (const part of message.content) {
    if (part?.type === "text" && typeof part.text === "string" && part.text.trim()) texts.push(part.text.trim());
  }
  return texts.join("\n\n");
}

function keepReply(ctx: any, message: any, final: boolean): void {
  if (message?.role !== "assistant") return;
  const bin = stagentBin();
  remember(ctx);
  if (!bin || !last.transcriptPath) return;
  keepDraft(bin, HARNESS, last.transcriptPath, process.pid + "-" + replies, () => replyText(message), final);
}
`

// extensionRemember keeps the session of the last event, which send
// reports.
const extensionRemember = `// The last session seen; session_shutdown may arrive without a context.
const last = { sessionId: "", transcriptPath: "", cwd: "" };

function remember(ctx: any): void {
  try {
    const id = ctx?.sessionManager?.getSessionId?.();
    const file = ctx?.sessionManager?.getSessionFile?.();
    if (typeof id === "string" && id) last.sessionId = id;
    if (typeof file === "string" && file) last.transcriptPath = file;
  } catch {}
  if (typeof ctx?.cwd === "string" && ctx.cwd) last.cwd = ctx.cwd;
}
`
