package daemon

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/obutora/stagent/internal/wire"
)

// factsDirs are a checkout on branch feature/x and a directory beside it,
// free of symlinks.
func factsDirs(t *testing.T) (proj, other string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	proj, other = filepath.Join(root, "proj"), filepath.Join(root, "other")
	writeFiles(t, map[string]string{
		filepath.Join(proj, ".git", "HEAD"): "ref: refs/heads/feature/x\n",
		filepath.Join(other, "keep"):        "",
	})
	return proj, other
}

func writeFiles(t *testing.T, files map[string]string) {
	t.Helper()
	for p, body := range files {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// approvalOf is the approval the hooks of one tool call register in a new
// session: its PermissionRequest, and for a harness that checks first the
// check and then what tells that its menu shows.
func approvalOf(t *testing.T, h string, payload map[string]any) wire.Approval {
	t.Helper()
	e := startDaemon(t, fastConfig(), Options{})
	app, events := e.client()
	call(t, app, wire.MethodWatch, wire.WatchParams{}, nil)
	holder, holderMsgs := e.client()
	s := testSession(sid)
	s.Harness = h
	call(t, holder, wire.MethodHolderRegister, s, nil)
	hook := func(event string, payload map[string]any) {
		b, _ := json.Marshal(payload)
		_, reply := e.hookAsync(wire.HookEventParams{Harness: h, Event: event, SessionID: sid, Payload: b})
		if h != wire.HarnessClaude {
			answered(t, reply, event)
		}
	}
	notification := map[string]any{"cwd": payload["cwd"], "notification_type": "permission_prompt", "message": "May I?"}
	switch h {
	case wire.HarnessCopilot:
		hook("PermissionRequest", payload)
		hook("Notification", notification)
	case wire.HarnessGrok:
		hook("PreToolUse", payload)
		hook("Notification", notification)
	case wire.HarnessAntigravity:
		hook("PreToolUse", payload)
		m := await(t, holderMsgs, "prompt watch", func(m *wire.Msg) bool { return m.Method == wire.MethodHolderPromptWatch })
		var w wire.HolderPromptWatchParams
		json.Unmarshal(m.Params, &w)
		holder.Notify(wire.MethodHolderPromptShown, wire.HolderPromptGoneParams{ID: sid, Gen: w.Gen})
	default:
		hook("PermissionRequest", payload)
	}
	m := await(t, events, "approval_requested", event(wire.EventApprovalRequested, nil))
	_, ap := decodeEvent[wire.Approval](t, m)
	return ap
}

// Whatever the harness calls its tools and their arguments, a command and
// a file edit come as the same facts.
func TestApprovalFactsAreAlikeForEveryHarness(t *testing.T) {
	proj, _ := factsDirs(t)
	const command = "printf hi > a.txt &&\n  cat a.txt"
	file := filepath.Join(proj, "src", "a.txt")
	tests := []struct {
		harness, shell, commandKey, edit string
		editInput                        map[string]any
	}{
		{wire.HarnessClaude, "Bash", "command", "Write", map[string]any{"file_path": file, "content": "hi"}},
		{wire.HarnessCodex, "Bash", "command", "apply_patch", map[string]any{"command": "*** Begin Patch\n*** Add File: src/a.txt\n+hi\n*** End Patch"}},
		{wire.HarnessCopilot, "bash", "command", "edit", map[string]any{"path": file, "old_str": "", "new_str": "hi"}},
		{wire.HarnessQwen, "run_shell_command", "command", "write_file", map[string]any{"file_path": file, "content": "hi"}},
		{wire.HarnessOpenCode, "shell", "command", "write", map[string]any{"path": "src/a.txt", "content": "hi"}},
		{wire.HarnessGrok, "run_terminal_command", "command", "write", map[string]any{"file_path": file, "content": "hi"}},
		{wire.HarnessAntigravity, "run_command", "CommandLine", "write_file", map[string]any{"Path": file, "Content": "hi"}},
	}
	for _, tc := range tests {
		t.Run(tc.harness, func(t *testing.T) {
			ap := approvalOf(t, tc.harness, map[string]any{"cwd": proj, "tool_name": tc.shell,
				"tool_input": map[string]any{tc.commandKey: command, "description": "make a file"}})
			want := wire.ApprovalFacts{Cwd: proj, Branch: "feature/x", Command: command}
			if ap.ToolName != tc.shell || ap.Facts == nil || !reflect.DeepEqual(*ap.Facts, want) {
				t.Errorf("command: tool %q facts %+v, want %+v", ap.ToolName, ap.Facts, want)
			}
			ap = approvalOf(t, tc.harness, map[string]any{"cwd": proj, "tool_name": tc.edit, "tool_input": tc.editInput})
			want = wire.ApprovalFacts{Cwd: proj, Branch: "feature/x", Files: []wire.ApprovalFile{{Path: file}}, Outside: ptr(false)}
			if ap.ToolName != tc.edit || ap.Facts == nil || !reflect.DeepEqual(*ap.Facts, want) {
				t.Errorf("edit: tool %q facts %+v, want %+v", ap.ToolName, ap.Facts, want)
			}
		})
	}
}

// Where the files are is judged past symlinks, which the facts show.
func TestApprovalFactsOutsideTheFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	proj, other := factsDirs(t)
	if err := os.Symlink(other, filepath.Join(proj, "link")); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, patch string
		files       []wire.ApprovalFile
		outside     bool
	}{
		{"inside", "*** Update File: b.txt", []wire.ApprovalFile{{Path: filepath.Join(proj, "b.txt")}}, false},
		{"up and out", "*** Update File: ../other/keep", []wire.ApprovalFile{{Path: filepath.Join(other, "keep")}}, true},
		{"a name that only starts alike", "*** Add File: ../proj2/x", []wire.ApprovalFile{{Path: proj + "2/x"}}, true},
		{"through a link, to a new directory", "*** Add File: link/new/x",
			[]wire.ApprovalFile{{Path: filepath.Join(proj, "link", "new", "x"), Real: filepath.Join(other, "new", "x")}}, true},
		{"one of two", "*** Update File: b.txt\n*** Update File: ../other/keep",
			[]wire.ApprovalFile{{Path: filepath.Join(proj, "b.txt")}, {Path: filepath.Join(other, "keep")}}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := approvalOf(t, wire.HarnessCodex, map[string]any{"cwd": proj, "tool_name": "apply_patch",
				"tool_input": map[string]any{"command": "*** Begin Patch\n" + tc.patch + "\n*** End Patch"}}).Facts
			if f == nil || !reflect.DeepEqual(f.Files, tc.files) || f.Outside == nil || *f.Outside != tc.outside {
				t.Fatalf("facts %+v, want files %+v outside %v", f, tc.files, tc.outside)
			}
		})
	}
}

// A folder reached through a symlink (/tmp on a Mac) holds its files: only
// a file elsewhere says where it really is.
func TestApprovalFactsInALinkedFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	proj, _ := factsDirs(t)
	root := filepath.Dir(proj)
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	cwd := filepath.Join(alias, "proj")
	f := approvalOf(t, wire.HarnessAntigravity, map[string]any{"cwd": cwd, "tool_name": "write_file",
		"tool_input": map[string]any{"Path": filepath.Join(cwd, "a.txt")}}).Facts
	if want := []wire.ApprovalFile{{Path: filepath.Join(cwd, "a.txt")}}; !reflect.DeepEqual(f.Files, want) || *f.Outside {
		t.Errorf("inside: %+v", f)
	}
	f = approvalOf(t, wire.HarnessAntigravity, map[string]any{"cwd": cwd, "tool_name": "write_file",
		"tool_input": map[string]any{"Path": filepath.Join(alias, "b.txt")}}).Facts
	if want := []wire.ApprovalFile{{Path: filepath.Join(alias, "b.txt"), Real: filepath.Join(root, "b.txt")}}; !reflect.DeepEqual(f.Files, want) || !*f.Outside {
		t.Errorf("outside: %+v", f)
	}
}

// A dangling symlink writes where it points, which is not looked into: the
// facts do not call it inside.
func TestApprovalFactsOfADanglingLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	proj, other := factsDirs(t)
	if err := os.Symlink(filepath.Join(other, "new"), filepath.Join(proj, "a.txt")); err != nil {
		t.Fatal(err)
	}
	f := approvalOf(t, wire.HarnessClaude, map[string]any{"cwd": proj, "tool_name": "Write",
		"tool_input": map[string]any{"file_path": filepath.Join(proj, "a.txt")}}).Facts
	if len(f.Files) != 1 || f.Outside != nil {
		t.Fatalf("facts %+v", f)
	}
}

// A branch that is not there is told apart from one that cannot be read.
func TestApprovalFactsBranch(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const commit = "0123456789012345678901234567890123456789\n"
	writeFiles(t, map[string]string{
		filepath.Join(root, "detached", ".git", "HEAD"):               commit,
		filepath.Join(root, "broken", ".git", "config"):               "",
		filepath.Join(root, "main", ".git", "worktrees", "w", "HEAD"): "ref: refs/heads/task/1\n",
		filepath.Join(root, "w", "deep", "keep"):                      "",
		filepath.Join(root, "w", ".git"):                              "gitdir: ../main/.git/worktrees/w\n",
		filepath.Join(root, "plain", "keep"):                          "",
	})
	for dir, want := range map[string][2]string{
		"detached": {"", wire.NoBranchDetached},
		"broken":   {"", ""},
		"w/deep":   {"task/1", ""},
		"plain":    {"", wire.NoBranchNoGit},
	} {
		f := approvalOf(t, wire.HarnessCodex, map[string]any{"cwd": filepath.Join(root, dir), "tool_name": "Bash",
			"tool_input": map[string]any{"command": "ls"}}).Facts
		if f == nil || f.Branch != want[0] || f.NoBranch != want[1] {
			t.Errorf("%s: %+v, want %v", dir, f, want)
		}
	}
}

// A command or a list of files too long to send is cut, and says by how
// much; an input the harness cut itself tells no command.
func TestApprovalFactsAreCut(t *testing.T) {
	proj, _ := factsDirs(t)
	long := "echo あ" + strings.Repeat("い", 10_000) // 8 + 30,000 bytes
	f := approvalOf(t, wire.HarnessCodex, map[string]any{"cwd": proj, "tool_name": "Bash",
		"tool_input": map[string]any{"command": long}}).Facts
	if f == nil || !strings.HasPrefix(long, f.Command) || len(f.Command) > 16<<10 || len(f.Command) < 16<<10-3 ||
		f.CommandCut != len(long)-len(f.Command) {
		t.Fatalf("long command: %d bytes, cut %d", len(f.Command), f.CommandCut)
	}
	patch := "*** Begin Patch"
	for i := range 60 {
		patch += "\n*** Delete File: f" + string(rune('A'+i%26)) + string(rune('0'+i/26))
	}
	f = approvalOf(t, wire.HarnessCodex, map[string]any{"cwd": proj, "tool_name": "apply_patch",
		"tool_input": map[string]any{"command": patch}}).Facts
	if f == nil || len(f.Files) != 50 || f.FilesCut != 10 {
		t.Fatalf("many files: %+v", f)
	}
	f = approvalOf(t, wire.HarnessGrok, map[string]any{"cwd": proj, "tool_name": "run_terminal_command",
		"toolInputTruncated": true, "tool_input": map[string]any{"command": "echo hi"}}).Facts
	if f == nil || f.Command != "" || f.Cwd != proj {
		t.Fatalf("cut by the harness: %+v", f)
	}
}

// The facts may hold a secret typed on a command line: they go to the
// connected apps only, not into the event log the host keeps.
func TestApprovalFactsStayOutOfTheEventLog(t *testing.T) {
	proj, _ := factsDirs(t)
	e := startDaemon(t, fastConfig(), Options{})
	app, events := e.client()
	call(t, app, wire.MethodWatch, wire.WatchParams{}, nil)
	holder, _ := e.client()
	call(t, holder, wire.MethodHolderRegister, testSession(sid), nil)
	// The secret is past what the one-line summary keeps.
	command := "true " + strings.Repeat("x", 300) + "\ncurl -H 'Authorization: s3cr3t'"
	payload, _ := json.Marshal(map[string]any{"cwd": proj, "tool_name": "Bash", "tool_input": map[string]any{"command": command}})
	_, reply := e.hookAsync(wire.HookEventParams{Harness: wire.HarnessCodex, Event: "PermissionRequest", SessionID: sid, Payload: payload})
	answered(t, reply, "PermissionRequest")
	m := await(t, events, "approval_requested", event(wire.EventApprovalRequested, nil))
	if _, ap := decodeEvent[wire.Approval](t, m); ap.Facts == nil || ap.Facts.Command != command {
		t.Fatalf("the watching app got %+v", ap.Facts)
	}
	var w wire.WatchResult
	call(t, app, wire.MethodWatch, wire.WatchParams{Since: 1}, &w)
	if len(w.Approvals) != 1 || w.Approvals[0].Facts == nil || w.Approvals[0].Facts.Command != command {
		t.Fatalf("watch's approvals: %+v", w.Approvals)
	}
	logged := false
	for _, ev := range w.Missed {
		logged = logged || ev.Kind == wire.EventApprovalRequested
		if strings.Contains(string(ev.Data), "s3cr3t") {
			t.Fatalf("missed event %s", ev.Data)
		}
	}
	if !logged {
		t.Fatal("the event log has no approval_requested")
	}
	filepath.WalkDir(e.layout.Root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if b, _ := os.ReadFile(p); strings.Contains(string(b), "s3cr3t") {
			t.Errorf("%s holds the command", p)
		}
		return nil
	})
}
