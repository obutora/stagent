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
// mode switched to after the start (claude's Shift+Tab) is not seen. It
// is the limit of what a delegation may ask for; what the user is shown is
// StartPermission, which tells "cannot tell" apart.
func PermissionOf(h string, argv []string) string {
	perm := wire.PermissionRead
	eachFlag(argv, func(name, value string) {
		if p, _ := flagPermission(h, name, value); Exceeds(p, perm) {
			perm = p
		}
	})
	return perm
}

// eachFlag gives the options of argv up to "--", each with its value: what
// follows "=", else the next argument, which is one only for an option
// that takes a value.
func eachFlag(argv []string, f func(name, value string)) {
	for i := 1; i < len(argv); i++ {
		if argv[i] == "--" {
			return
		}
		name, value, hasValue := strings.Cut(argv[i], "=")
		if !hasValue && i+1 < len(argv) {
			value = argv[i+1]
		}
		f(name, value)
	}
}

// flagPermission is the permission above read that option name gives
// harness h ("": none), and whether its value does.
func flagPermission(h, name, value string) (perm string, valued bool) {
	switch h {
	case wire.HarnessClaude:
		switch name {
		case "--dangerously-skip-permissions":
			return wire.PermissionAll, false
		case "--permission-mode":
			switch value {
			case "acceptEdits":
				return wire.PermissionWrite, true
			case "bypassPermissions":
				return wire.PermissionAll, true
			}
		}
	case wire.HarnessCodex:
		switch name {
		case "--dangerously-bypass-approvals-and-sandbox", "--yolo":
			return wire.PermissionAll, false
		case "--full-auto":
			return wire.PermissionWrite, false
		case "--sandbox", "-s":
			switch value {
			case "workspace-write":
				return wire.PermissionWrite, true
			case "danger-full-access":
				return wire.PermissionAll, true
			}
		}
	case wire.HarnessOmp:
		if name == "--approval-mode" {
			switch value {
			case "write":
				return wire.PermissionWrite, true
			case "yolo":
				return wire.PermissionAll, true
			}
		}
	}
	return "", false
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
