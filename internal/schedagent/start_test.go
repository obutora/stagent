package schedagent

import (
	"testing"

	"github.com/obutora/stagent/internal/wire"
)

// What an agent may do without asking is told from its command line only
// when a flag says it: no flag is "cannot tell", never read (omp's own
// default runs everything). A read-only start is known by its flag.
func TestStartPermission(t *testing.T) {
	for _, c := range []struct {
		h     string
		argv  []string
		scope string
		mode  string
	}{
		{wire.HarnessClaude, []string{"claude"}, "", ""},
		{wire.HarnessClaude, []string{"claude", "--dangerously-skip-permissions"}, "all", "--dangerously-skip-permissions"},
		{wire.HarnessClaude, []string{"node", "/x/cli.js", "--permission-mode", "bypassPermissions"}, "all", "--permission-mode bypassPermissions"},
		{wire.HarnessClaude, []string{"claude", "--permission-mode=acceptEdits"}, "write", "--permission-mode acceptEdits"},
		{wire.HarnessClaude, []string{"claude", "--permission-mode", "manual"}, "read", "--permission-mode manual"},
		// The classifier decides; planning runs commands where bypass is on offer.
		{wire.HarnessClaude, []string{"claude", "--permission-mode", "auto"}, "", "--permission-mode auto"},
		{wire.HarnessClaude, []string{"claude", "--permission-mode", "plan"}, "", "--permission-mode plan"},
		{wire.HarnessClaude, []string{"claude", "--permission-mode", "plan", "--allow-dangerously-skip-permissions"}, "all", "--allow-dangerously-skip-permissions"},
		// Only on offer: it starts asking.
		{wire.HarnessClaude, []string{"claude", "--allow-dangerously-skip-permissions"}, "", ""},
		{wire.HarnessClaude, []string{"claude", "--", "--dangerously-skip-permissions"}, "", ""},

		{wire.HarnessCodex, []string{"codex"}, "", ""},
		{wire.HarnessCodex, []string{"codex", "--yolo"}, "all", "--yolo"},
		{wire.HarnessCodex, []string{"codex", "-s", "read-only"}, "read", "-s read-only"},
		{wire.HarnessCodex, []string{"codex", "--sandbox", "workspace-write"}, "write", "--sandbox workspace-write"},
		// Never asking is not doing anything: the sandbox is not told.
		{wire.HarnessCodex, []string{"codex", "-a", "never"}, "", ""},
		{wire.HarnessCodex, []string{"codex", "--approve-for-me"}, "", "--approve-for-me"},
		// A model answers what leaves the sandbox, whichever it is but none.
		{wire.HarnessCodex, []string{"codex", "--approve-for-me", "--sandbox", "read-only"}, "", "--approve-for-me"},
		{wire.HarnessCodex, []string{"codex", "-s", "workspace-write", "--approve-for-me"}, "", "--approve-for-me"},
		{wire.HarnessCodex, []string{"codex", "--approve-for-me", "-s", "danger-full-access"}, "all", "-s danger-full-access"},
		{wire.HarnessCodex, []string{"codex", "--yolo", "--approve-for-me"}, "all", "--yolo"},

		{wire.HarnessOmp, []string{"omp"}, "", ""},
		{wire.HarnessOmp, []string{"omp", "--approval-mode=always-ask"}, "read", "--approval-mode always-ask"},
		{wire.HarnessOmp, []string{"omp", "--yolo", "--approval-mode", "write"}, "all", "--yolo"},
		{wire.HarnessOmp, []string{"omp", "--auto-approve"}, "all", "--auto-approve"},

		// Pi has no permission system, unless its tools were cut down.
		{wire.HarnessPi, []string{"pi", "--approve"}, "all", ""},
		{wire.HarnessPi, []string{"pi", "--tools", "read,grep"}, "", "--tools"},

		{wire.HarnessCopilot, []string{"copilot"}, "", ""},
		{wire.HarnessCopilot, []string{"copilot", "--allow-all-tools"}, "all", "--allow-all-tools"},
		{wire.HarnessCopilot, []string{"copilot", "--assisted-approval"}, "", "--assisted-approval"},
		{wire.HarnessQwen, []string{"qwen", "-y"}, "all", "-y"},
		{wire.HarnessQwen, []string{"qwen", "--approval-mode", "auto-edit"}, "write", "--approval-mode auto-edit"},
		{wire.HarnessOpenCode, []string{"opencode", "--standalone"}, "", ""},
		{wire.HarnessOpenCode, []string{"opencode", "--standalone", "--auto"}, "all", "--auto"},
		{wire.HarnessGrok, []string{"grok", "--always-approve"}, "all", "--always-approve"},
		{wire.HarnessGrok, []string{"grok", "--permission-mode", "auto"}, "", "--permission-mode auto"},
		{wire.HarnessAntigravity, []string{"agy", "--dangerously-skip-permissions"}, "all", "--dangerously-skip-permissions"},
		// A setting (always-proceed) is stronger than the mode.
		{wire.HarnessAntigravity, []string{"agy", "--mode", "accept-edits"}, "", ""},
		{wire.HarnessOther, []string{"vim", "--yolo"}, "", ""},
	} {
		source := wire.PermissionFromArgv
		if c.h == wire.HarnessPi && c.scope != "" {
			source = wire.PermissionFromHarness
		} else if c.mode == "" {
			source = ""
		}
		want := wire.SessionPermission{Scope: c.scope, Source: source, Mode: c.mode}
		if got := StartPermission(c.h, c.argv); got != want {
			t.Errorf("%s %q: %+v, want %+v", c.h, c.argv, got, want)
		}
	}
}
