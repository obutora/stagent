package schedagent

import (
	"slices"
	"testing"

	"github.com/obutora/stagent/internal/wire"
)

// A parent's permission is read from the flags its command line started
// it with, the most any of them gives; without one it reads only. What
// follows "--" is a prompt, not a flag.
func TestPermissionOf(t *testing.T) {
	for _, c := range []struct {
		h    string
		argv []string
		want string
	}{
		{wire.HarnessClaude, []string{"claude"}, wire.PermissionRead},
		{wire.HarnessClaude, []string{"claude", "--permission-mode", "plan"}, wire.PermissionRead},
		{wire.HarnessClaude, []string{"claude", "--permission-mode=acceptEdits"}, wire.PermissionWrite},
		{wire.HarnessClaude, []string{"node", "/x/cli.js", "--permission-mode", "bypassPermissions"}, wire.PermissionAll},
		{wire.HarnessClaude, []string{"claude", "--dangerously-skip-permissions"}, wire.PermissionAll},
		{wire.HarnessClaude, []string{"claude", "--", "--dangerously-skip-permissions"}, wire.PermissionRead},
		{wire.HarnessCodex, []string{"codex", "-s", "workspace-write"}, wire.PermissionWrite},
		{wire.HarnessCodex, []string{"codex", "--sandbox=danger-full-access"}, wire.PermissionAll},
		{wire.HarnessCodex, []string{"codex", "--full-auto"}, wire.PermissionWrite},
		{wire.HarnessCodex, []string{"codex", "--full-auto", "--yolo"}, wire.PermissionAll},
		{wire.HarnessCodex, []string{"codex", "--sandbox", "read-only"}, wire.PermissionRead},
		{wire.HarnessOmp, []string{"omp", "--approval-mode=write"}, wire.PermissionWrite},
		{wire.HarnessOmp, []string{"omp", "--approval-mode", "yolo"}, wire.PermissionAll},
		{wire.HarnessPi, []string{"pi", "--yolo"}, wire.PermissionRead},
	} {
		if got := PermissionOf(c.h, c.argv); got != c.want {
			t.Errorf("%s %q: %s, want %s", c.h, c.argv, got, c.want)
		}
	}
}

// A delegation's child is the harness's interactive mode with the
// schedules' permission flags, the task its first prompt after "--".
func TestInteractiveArgv(t *testing.T) {
	for _, c := range []struct {
		h, model, perm string
		want           []string
	}{
		{wire.HarnessClaude, "", wire.PermissionRead, []string{"claude", "--permission-mode", "manual", "--", "-do it"}},
		{wire.HarnessCodex, "gpt-5", wire.PermissionWrite, []string{"codex", "--model", "gpt-5", "--sandbox", "workspace-write", "--", "-do it"}},
		{wire.HarnessOmp, "", wire.PermissionWrite, []string{"omp", "--approval-mode=write", "--", "-do it"}},
	} {
		if got := InteractiveArgv(c.h, c.model, c.perm, "-do it"); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.h, got, c.want)
		}
	}
}
