package schedagent

import (
	"strings"

	"github.com/obutora/stagent/internal/wire"
)

// permissionRank orders the permissions: a delegation may ask its child
// for no more than its parent has.
var permissionRank = map[string]int{wire.PermissionRead: 0, wire.PermissionWrite: 1, wire.PermissionAll: 2}

// Exceeds reports whether permission p is more than limit.
func Exceeds(p, limit string) bool { return permissionRank[p] > permissionRank[limit] }

// PermissionOf reads the permission an interactive agent of harness h was
// started with from its argv: the flags of the schedules' table and the
// other ways each harness has to give the same (claude
// --dangerously-skip-permissions, codex --full-auto and --yolo), the most
// any of them gives. Without one, or for another harness, it is read. A
// mode switched to after the start (claude's Shift+Tab) is not seen.
func PermissionOf(h string, argv []string) string {
	perm := wire.PermissionRead
	raise := func(p string) {
		if Exceeds(p, perm) {
			perm = p
		}
	}
	for i := 1; i < len(argv); i++ {
		a := argv[i]
		if a == "--" {
			break
		}
		name, value, hasValue := strings.Cut(a, "=")
		next := func() string {
			if hasValue {
				return value
			}
			if i+1 < len(argv) {
				return argv[i+1]
			}
			return ""
		}
		switch h {
		case wire.HarnessClaude:
			switch name {
			case "--dangerously-skip-permissions":
				raise(wire.PermissionAll)
			case "--permission-mode":
				switch next() {
				case "acceptEdits":
					raise(wire.PermissionWrite)
				case "bypassPermissions":
					raise(wire.PermissionAll)
				}
			}
		case wire.HarnessCodex:
			switch name {
			case "--dangerously-bypass-approvals-and-sandbox", "--yolo":
				raise(wire.PermissionAll)
			case "--full-auto":
				raise(wire.PermissionWrite)
			case "--sandbox", "-s":
				switch next() {
				case "workspace-write":
					raise(wire.PermissionWrite)
				case "danger-full-access":
					raise(wire.PermissionAll)
				}
			}
		case wire.HarnessOmp:
			if name == "--approval-mode" {
				switch next() {
				case "write":
					raise(wire.PermissionWrite)
				case "yolo":
					raise(wire.PermissionAll)
				}
			}
		}
	}
	return perm
}

// InteractiveArgv is the command line of a delegation's child (ADR 0030):
// harness h's interactive mode with model (when set) and permission p's
// flags, task as its first prompt after "--".
func InteractiveArgv(h, model, p, task string) []string {
	argv := []string{h}
	if model != "" {
		argv = append(argv, "--model", model)
	}
	argv = append(argv, permissionFlags[h][p]...)
	return append(argv, "--", task)
}
