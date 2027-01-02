// Command stagent is the server-side half of SSH Term's agent features: the
// terminal chat view's transcript follower, and Agent Mode's PTY holders,
// daemon, app bridge, harness hooks and its own installer. See PROTOCOL.md
// and docs/agent-bridge-plan.md.
package main

import (
	"fmt"
	"os"
	"runtime"

	"github.com/obutora/stagent/internal/askcli"
	"github.com/obutora/stagent/internal/attachcli"
	"github.com/obutora/stagent/internal/bridge"
	"github.com/obutora/stagent/internal/daemon"
	"github.com/obutora/stagent/internal/delegate"
	"github.com/obutora/stagent/internal/follow"
	"github.com/obutora/stagent/internal/holder"
	"github.com/obutora/stagent/internal/hook"
	"github.com/obutora/stagent/internal/install"
	"github.com/obutora/stagent/internal/loginenv"
	"github.com/obutora/stagent/internal/openurl"
	"github.com/obutora/stagent/internal/privacy"
	"github.com/obutora/stagent/internal/progstatus"
	"github.com/obutora/stagent/internal/schedagent"
	"github.com/obutora/stagent/internal/statusline"
	"github.com/obutora/stagent/internal/task"
	"github.com/obutora/stagent/internal/version"
)

const usage = `usage: stagent <command> [args]

  run [--detached | --handoff[=auto]] [--cols N --rows N] [--cwd DIR] -- <cmd> [args...]
                      run a program under a PTY holder (agent session);
                      --handoff keeps it running detached when this terminal closes;
                      --handoff=auto does unless STAGENT_HANDOFF=0 or disable_handoff
  ls [--json]         list sessions, most recently active first
  attach [ID | --last] [--detach-key ctrl-]]
                      attach this terminal to a session (Ctrl-] detaches)
  daemon              run the session registry / event daemon (auto-started)
  bridge              speak the app protocol on stdin/stdout
  host-screen-channel internal (host_screen.channel): read a token on stdin,
                      write the bridge's host screen frames to stdout
  follow [--session ID]
                      stream the transcript of the coding agent running in
                      this SSH connection's terminal, or of stagent session ID
                      (JSON lines on stdout)
  hook <harness> [event]
                      entry point for harness hooks (reads the payload on stdin)
  status [--id ID] [--kind K] [--progress N] [--app NAME] [--title T] <state> [msg]
                      write a program status report (OSC 7501) for this terminal:
                      idle | working | done | blocked | error | clear
  statusline claude   Claude Code's statusLine (integrate --statusline): runs the
                      statusLine you had and sends the limit windows to the daemon
  delegate [flags] [--] <task…> | show <id> | list
                      from a coding agent in a stagent session: ask the user to
                      start another agent on <task> (ADR 0030), read a request
  mcp                 MCP stdio server with delegate_task and delegation_status
                      (integrate registers it with claude and codex)
  open URL            open an http(s) URL in the browser of the machine the app
                      runs on (kept shells' BROWSER); the app forwards a
                      localhost URL's port first
  install             create the layout and manifest (after the binary is placed)
  integrate           plan or apply harness hooks, shell wrappers, login service,
                      Claude's statusLine relay,
                      lingering (Linux), Terminal.app's close confirmation (macOS),
                      keeping WSL running (.wslconfig, WSL)
  uninstall           stop / unhook / purge
  doctor              report installation state as JSON
  ask <question> --choice V --choice V [...] [--timeout SECONDS]
                      ask the phone a choice question (SSH Term) and print the
                      choice picked; exit 1 closed, 2 timed out, 3 no phone can
                      answer, 4 refused, 5 failed (Linux and macOS)
  explain (--session ID | --file SCREEN) [--harness H] [--json]
                      show which screen rule (built-in or an override in
                      ~/.ssh-term/agent/screen-rules) matched a session's
                      screen or a saved one: menu, permission, question
  wsl-shutdown        restart WSL: run wsl.exe --shutdown (stops every distribution)
  task run [--switch-branch] [--setup] <id> -- <cmd> [args...]
                      internal (task.create): prepare task <id> in its first
                      session, then run <cmd> there
  task remove [--force] [--skip-archive] [--missing] <id>
                      internal (task.remove): archive and remove task <id>
                      in a session of its source checkout
  task remove-worktree [--force] [--result FILE] <repo> <worktree> [<branch>]
                      internal (worktree.remove): remove a worktree no task
                      has in a session of its source checkout
  schedule agent --result FILE -- <agent> [args...]
                      internal (agent schedules): run the agent of a schedule
                      run non-interactively and judge how it went
  version             print the version
`

func main() {
	os.Exit(dispatch(os.Args[1:]))
}

func dispatch(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return 2
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "run":
		return holder.Main(rest)
	case "explain":
		return holder.Explain(rest)
	case "ls":
		return attachcli.Ls(rest)
	case "attach":
		return attachcli.Attach(rest)
	case "daemon":
		return daemon.Main(rest)
	case "bridge":
		return bridge.Main(rest)
	case "host-screen-channel":
		return bridge.ChannelMain(rest)
	case "follow":
		return follow.Main(rest)
	case "hook":
		return hook.Main(rest)
	case "status":
		return progstatus.Main(rest)
	case "statusline":
		return statusline.Main(rest)
	case "delegate":
		return delegate.Main(rest)
	case "open":
		return openurl.Main(rest)
	case "mcp":
		return delegate.MCPMain(rest)
	case "install", "integrate", "uninstall", "doctor", "wsl-shutdown":
		return install.Main(cmd, rest)
	case "__env": // internal: environment probe run through the login shell
		return loginenv.Dump()
	case "spawn-task":
		return spawnTask(rest)
	case "privacy-probe": // internal (privacy.status, macOS): run by a launchd job
		return privacy.ProbeMain(rest)
	case "task":
		return task.Main(rest)
	case "schedule":
		return schedagent.Main(rest)
	case "ask":
		return askcli.Main(rest)
	case "version", "--version", "-v":
		fmt.Printf("stagent %s (protocol %d, %s/%s)\n", version.Version, version.Protocol, runtime.GOOS, runtime.GOARCH)
		return 0
	case "help", "--help", "-h":
		fmt.Print(usage)
		return 0
	}
	fmt.Fprintf(os.Stderr, "stagent: unknown command %q\n\n%s", cmd, usage)
	return 2
}
