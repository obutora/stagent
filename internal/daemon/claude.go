package daemon

import (
	"strings"

	"github.com/obutora/stagent/internal/limitstop"
	"github.com/obutora/stagent/internal/wire"
)

// claudeDaemon: Claude Code's permission menu is watched on the screen, and
// its entry point (CLAUDE_CODE_ENTRYPOINT) tells how it was started: cli
// is the terminal, sdk-* automation, anything else an app or extension.
// Its question shows with the PermissionRequest that follows the question
// tool's PreToolUse (AskUserQuestion runs through its permission flow).
// Its Stop lists its background agents still at work, and it takes a turn
// of its own when one is done (children.go). A StopFailure of a rate
// limit may end its turn on a limit window (resume.go).
var claudeDaemon = daemonHarness{
	watchPrompt:      true,
	questionShown:    hookPermissionRequest,
	children:         childrenListed,
	wakesForChildren: true,
	// auto is left to its classifier, and plan runs commands without
	// asking once bypassPermissions is on offer (hookPermissionLocked).
	modes: map[string]string{
		"default": wire.PermissionRead, "dontAsk": wire.PermissionRead,
		"acceptEdits": wire.PermissionWrite, "bypassPermissions": wire.PermissionAll,
	},
	limitStop: &limitStopReader{
		onHook: func(event string, pl hookPayload) bool {
			return event == hookStopFailure && rawString(pl.Error) == "rate_limit"
		},
		read: limitstop.Claude,
	},
	launch: func(p wire.HookEventParams) launchKind {
		switch {
		case p.Entrypoint == "":
			return launchUnknown
		case strings.HasPrefix(p.Entrypoint, "sdk-"):
			return launchBatch
		case p.Entrypoint != "cli":
			return launchIDE
		}
		return launchTerminal
	},
}
