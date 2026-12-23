// Package hook is `stagent hook <harness> [event] [json]`, the command
// harness hooks run. It forwards the hook payload to the daemon and prints
// nothing but the answer that decides nothing, for a harness that reads one
// (hookHarness.output): approvals are answered on the program's own
// screen. It never breaks a harness: every path exits 0 and the daemon is
// never started from here. Waiting is bounded except for claude's
// PermissionRequest, which the daemon holds until its approval closes (the
// session's holder saw the prompt leave the screen, or claude stopped the
// hook, or the turn ended).
package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"runtime"
	"sync"
	"time"

	"golang.org/x/term"

	"github.com/obutora/stagent/internal/daemonclient"
	"github.com/obutora/stagent/internal/harness"
	"github.com/obutora/stagent/internal/paths"
	"github.com/obutora/stagent/internal/ptable"
	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/wire"
)

const (
	// maxPayload bounds the hook payload read from stdin.
	maxPayload = 1 << 20
	// stdinWait bounds reading stdin; harnesses write the payload at once.
	stdinWait = 2 * time.Second
	// dialTimeout: an absent daemon must not slow the harness down.
	dialTimeout = 500 * time.Millisecond
	// callTimeout bounds every call but claude's PermissionRequest.
	callTimeout = 3 * time.Second

	eventPermissionRequest = "PermissionRequest"
)

// procIO is the process environment, replaceable in tests.
type procIO struct {
	stdin     io.Reader
	stdinTTY  bool
	sessionID string
	// remoteControl: $CLAUDE_CODE_BRIDGE_SESSION_ID is set (claude is
	// connected to Remote Control).
	remoteControl bool
	// launch tells how the agent was started, for a hook outside any
	// stagent session (see wire.HookEventParams), given the payload.
	launch func(harness string, payload []byte) launchInfo
	// ranBy is the harness that runs the hook when it runs other
	// harnesses' hooks too (hookRunner): a hook of another harness is
	// not its own and is dropped.
	ranBy string
	// stdout receives the harness's answer (hookHarness.output).
	stdout io.Writer
}

// launchInfo is what a hook outside a stagent session tells the daemon
// about the agent's start (wire.HookEventParams).
type launchInfo struct {
	shellWrapper     bool
	entrypoint       string
	parentTTY        *bool
	parentBatch      bool
	ssh              bool
	terminalAncestor *bool
	originator       string
	subagent         bool
}

// hookHarness is what the hook command does its own way for one harness
// (claude.go, codex.go, omp.go, pi.go, copilot.go, qwen.go, opencode.go,
// grok.go, antigravity.go).
type hookHarness struct {
	// argv reads the event and payload of a harness that passes them as
	// arguments in a form of its own; ok is false for the usual form.
	argv func(rest []string) (event string, payload []byte, ok bool)
	// launch adds what the harness tells about its start to li.
	launch func(li *launchInfo, payload []byte)
	// payload rewrites the harness's payload into the form the daemon
	// reads; nil when it already is.
	payload func(payload []byte) []byte
	// event names an event of the harness's own, given its payload (as
	// payload rewrote it), by the one the daemon reads; nil when the
	// harness uses those names.
	event func(event string, payload []byte) string
	// local handles an event in the hook process: true when nothing is to
	// reach the daemon (an event of the harness's own, one of a run that
	// is not the user's session).
	local func(event string, payload []byte) bool
	// output is what the hook prints on stdout for the event argument (""
	// when none was given), for a harness that reads an answer there: one
	// that decides nothing; nil prints nothing.
	output func(event string) string
}

// hookHarnesses has an entry for every harness of the registry.
var hookHarnesses = map[string]hookHarness{
	wire.HarnessClaude:      claudeHook,
	wire.HarnessCodex:       codexHook,
	wire.HarnessOmp:         ompHook,
	wire.HarnessPi:          piHook,
	wire.HarnessCopilot:     copilotHook,
	wire.HarnessQwen:        qwenHook,
	wire.HarnessOpenCode:    openCodeHook,
	wire.HarnessGrok:        grokHook,
	wire.HarnessAntigravity: antigravityHook,
}

// Main runs the hook command. It always returns 0.
func Main(args []string) int {
	return run(args, procIO{
		stdin:         os.Stdin,
		stdinTTY:      term.IsTerminal(int(os.Stdin.Fd())),
		sessionID:     os.Getenv(wire.EnvSessionID),
		remoteControl: os.Getenv(wire.EnvClaudeBridgeSessionID) != "",
		launch:        osLaunch,
		ranBy:         hookRunner(os.Getenv),
		stdout:        os.Stdout,
	})
}

// osLaunch reads the launch facts from the environment, the harness that
// runs the hook (harnessPID; on Windows winAncestry) and what the harness
// tells of its own (hookHarness.launch).
func osLaunch(harnessID string, payload []byte) launchInfo {
	li := launchInfo{
		shellWrapper: os.Getenv(wire.EnvShellWrapper) != "",
		ssh:          os.Getenv("SSH_CONNECTION") != "",
	}
	pid := 0
	if runtime.GOOS == "windows" {
		if s, err := ptable.Take(); err == nil {
			var terminal bool
			if pid, terminal = winAncestry(s, os.Getpid()); pid != 0 {
				li.terminalAncestor = &terminal
			}
		}
	} else {
		pid = harnessPID()
		if tty, known := ptable.ReadsTerminal(pid); known {
			li.parentTTY = &tty
		}
	}
	if pid != 0 {
		if argv, err := ptable.Argv(pid); err == nil {
			li.parentBatch = harness.BatchArgs(harnessID, argv)
		}
	}
	if h := hookHarnesses[harnessID]; h.launch != nil {
		h.launch(&li, payload)
	}
	return li
}

// hookShells are the shells harnesses run hook commands with. The
// installed codex command (`[ -x … ] && … hook codex || true`) keeps `sh -c`
// as the hook's parent, its stdin the payload pipe.
var hookShells = map[string]bool{"sh": true, "bash": true, "dash": true, "zsh": true, "ash": true, "ksh": true, "busybox": true}

// harnessPID is the hook's nearest ancestor that is not one of hookShells.
func harnessPID() int {
	pid := os.Getppid()
	for range 3 {
		p, ok := ptable.Process(pid)
		if !ok || !hookShells[p.Name] || p.PPID <= 1 {
			break
		}
		pid = p.PPID
	}
	return pid
}

func run(args []string, pio procIO) (code int) {
	defer func() {
		if recover() != nil {
			code = 0
		}
	}()
	if len(args) == 0 {
		return 0
	}
	harnessID, rest := args[0], args[1:]
	if h := hookHarnesses[harnessID]; h.output != nil && pio.stdout != nil {
		event := ""
		if len(rest) > 0 {
			event = rest[0]
		}
		defer io.WriteString(pio.stdout, h.output(event)+"\n")
	}
	if pio.ranBy != "" && pio.ranBy != harnessID {
		return 0
	}
	var (
		event   string
		payload []byte
		own     bool
	)
	if h := hookHarnesses[harnessID]; h.argv != nil {
		event, payload, own = h.argv(rest)
	}
	if !own {
		if len(rest) > 0 {
			event = rest[0]
		}
		if len(rest) > 1 && json.Valid([]byte(rest[len(rest)-1])) {
			payload = []byte(rest[len(rest)-1])
		} else if !pio.stdinTTY && pio.stdin != nil {
			payload = readPayload(pio.stdin)
		}
	}
	payload = normalizePayload(payload)
	if h := hookHarnesses[harnessID]; h.payload != nil && payload != nil {
		payload = h.payload(payload)
	}
	if event == "" {
		event = eventName(payload)
	}
	if h := hookHarnesses[harnessID]; h.event != nil {
		event = h.event(event, payload)
	}
	if h := hookHarnesses[harnessID]; h.local != nil && h.local(event, payload) {
		return 0
	}

	l, err := paths.Resolve()
	if err != nil {
		return 0
	}
	keepDraft(l, harnessID, event, payload)
	if event == eventMessageDisplay {
		return 0
	}
	conn, err := daemonclient.Dial(l, dialTimeout)
	if err != nil {
		return 0
	}
	client := rpc.NewClient(conn, nil)
	defer client.Close()

	// A harness that shows its prompt while the hook runs (claude) may be
	// held until the prompt is answered (the daemon answers at once
	// outside stagent sessions); the others' calls are bounded.
	ctx := context.Background()
	if h, _ := harness.Lookup(harnessID); !h.HookHeldForPrompt || event != eventPermissionRequest {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, callTimeout)
		defer cancel()
	}
	params := wire.HookEventParams{
		Harness:       harnessID,
		Event:         event,
		SessionID:     pio.sessionID,
		Payload:       payload,
		RemoteControl: pio.remoteControl,
	}
	if pio.sessionID == "" && pio.launch != nil {
		li := pio.launch(harnessID, payload)
		params.ShellWrapper, params.Entrypoint = li.shellWrapper, li.entrypoint
		params.ParentTTY, params.ParentBatch = li.parentTTY, li.parentBatch
		params.SSH, params.TerminalAncestor = li.ssh, li.terminalAncestor
		params.Originator, params.Subagent = li.originator, li.subagent
	}
	client.Call(ctx, wire.MethodHookEvent, params, nil)
	return 0
}

// lockedBuf collects what the stdin reader saw, up to maxPayload+1 bytes.
type lockedBuf struct {
	mu sync.Mutex
	b  []byte
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if room := maxPayload + 1 - len(l.b); room > 0 {
		l.b = append(l.b, p[:min(len(p), room)]...)
	}
	return len(p), nil
}

func (l *lockedBuf) bytes() []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]byte(nil), l.b...)
}

// readPayload reads one JSON value from r, returning as soon as it is
// complete (stdin need not be closed) or after stdinWait with whatever
// arrived. Oversized or truncated payloads come back as they are and are
// reduced by normalizePayload.
func readPayload(r io.Reader) []byte {
	var seen lockedBuf
	type result struct {
		raw json.RawMessage
		err error
	}
	ch := make(chan result, 1)
	go func() {
		var raw json.RawMessage
		err := json.NewDecoder(io.TeeReader(io.LimitReader(r, maxPayload+1), &seen)).Decode(&raw)
		ch <- result{raw, err}
	}()
	select {
	case res := <-ch:
		if res.err == nil {
			return res.raw
		}
	case <-time.After(stdinWait):
	}
	return seen.bytes()
}

// Fields kept from a payload too large (or too broken) to forward whole;
// the camelCase ones are Antigravity CLI's (hook/antigravity.go).
var salvageFields = []string{
	"hook_event_name", "session_id", "transcript_path", "cwd", "tool_name",
	"notification_type", "permission_mode", "type", "thread-id", "agent_id",
	"hookEventName", "conversationId", "transcriptPath",
}

var salvageInputFields = []string{"command", "file_path", "path", "url", "pattern", "description"}

// normalizePayload returns payload when it is valid JSON of at most
// maxPayload bytes; otherwise a small object with the fields stagent needs,
// scraped from the bytes that were read (nil when nothing is left).
func normalizePayload(payload []byte) []byte {
	payload = bytes.TrimSpace(payload)
	if len(payload) == 0 {
		return nil
	}
	if len(payload) <= maxPayload && json.Valid(payload) {
		return payload
	}
	obj := map[string]any{}
	for _, f := range salvageFields {
		if v, ok := scrapeString(payload, f); ok {
			obj[f] = v
		}
	}
	in := map[string]string{}
	for _, f := range salvageInputFields {
		if v, ok := scrapeString(payload, f); ok {
			in[f] = v
		}
	}
	if len(in) > 0 {
		obj["tool_input"] = in
	}
	if len(obj) == 0 {
		return nil
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return nil
	}
	return b
}

// maxScraped bounds a scraped string value.
const maxScraped = 4096

// scrapeString finds the first "field": "value" pair in raw (possibly
// truncated) JSON text.
func scrapeString(raw []byte, field string) (string, bool) {
	key := []byte(`"` + field + `"`)
	for from := 0; ; {
		i := bytes.Index(raw[from:], key)
		if i < 0 {
			return "", false
		}
		j := skipSpace(raw, from+i+len(key))
		from += i + len(key)
		if j >= len(raw) || raw[j] != ':' {
			continue // the name appeared as a value
		}
		j = skipSpace(raw, j+1)
		if j >= len(raw) || raw[j] != '"' {
			return "", false
		}
		for k := j + 1; k < len(raw) && k-j <= maxScraped; k++ {
			switch raw[k] {
			case '\\':
				k++
			case '"':
				var s string
				if json.Unmarshal(raw[j:k+1], &s) != nil {
					return "", false
				}
				return s, true
			}
		}
		return "", false
	}
}

func skipSpace(b []byte, i int) int {
	for i < len(b) && (b[i] == ' ' || b[i] == '\t' || b[i] == '\n' || b[i] == '\r') {
		i++
	}
	return i
}

// eventName reads hook_event_name from a payload.
func eventName(payload []byte) string {
	var p struct {
		Name string `json:"hook_event_name"`
	}
	if json.Unmarshal(payload, &p) != nil {
		return ""
	}
	return p.Name
}
