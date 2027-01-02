# stagent protocol (version 1)

The app talks to `stagent bridge` over the stdin/stdout of an SSH exec
channel. Go types live in `internal/wire` (`methods.go`, `types.go`); this
document is the normative description for the app side.

## Framing

- One JSON object per line (`\n`; a trailing `\r` is tolerated). Max 16 MiB.
- Server output is pure ASCII: non-ASCII characters are `\uXXXX`-escaped.
- `[]byte` fields (`data`) are standard base64 with padding.
- Times are unix milliseconds. Ids of sessions are 16 lowercase hex chars.

Envelope (JSON-RPC 2.0 shape without the `jsonrpc` member):

| kind | members |
|---|---|
| request | `id` (int), `method`, `params?` |
| response | `id`, `result` **or** `error: {code, message, data?}` |
| notification | `method`, `params?` (no `id`) |

An error's `data` (since 0.26.0) is present only where a method documents
it (`relay.prepare`, see "Relay"); clients ignore it elsewhere.

Error codes: `bad_request`, `unknown_method`, `not_found`, `unsupported`,
`internal`, `unavailable`, `version_mismatch`, `session_ended`,
`not_size_owner`, `not_configured`, `menu_open`, `foreign_owner`,
`agent_refused`, `not_clean`, `busy`, `refused`, `in_use`, `paste_by_hand`,
`repo_missing`, `too_large`, `not_in_session`, `too_many`, `conflict`,
`permission_escalation`, `closed`, `changed`, `menu_changed`,
`no_answerer`.

`changed` (since 0.41.0): `session.restore` found the work tree not as its
preview showed it; nothing was restored.
`not_clean`: `task.remove` found uncommitted changes and no `force`.
`refused`: `task.remove` or `worktree.remove` found a refusal reason
(`refusals[]` of the dry run, since 0.19.0), which neither `force` nor
`stop_sessions` overrides; the message names it.
`busy`: `task.remove` found live sessions of the task and no
`stop_sessions`, could not stop them, or found the task still
`preparing` or already `removing`; `schedule.run_now` found the
schedule's previous run still running, and `schedule.remove` with
`stop_run` could not stop it. `in_use`: another number's
`in_place` task uses that source checkout (see "Tasks"). `paste_by_hand`:
`host_screen.input` could not paste a text into an iOS simulator; it is
on the simulator's clipboard for the user to paste (see "Host screen").
`repo_missing`: `relay.start` found no checkout of the package's
repository on the target host and was given neither `repo` nor `clone`;
`too_large`: a relay's package would pass 512 MiB (see "Relay").
`not_in_session`, `too_many`, `conflict`, `permission_escalation` and
`closed` (since 0.31.0) are `delegation.open`'s, `delegation.answer`'s
and `delegation.dispose`'s (see "Delegation requests").
`no_answerer`: `ask.open` found nobody who would see a host question —
no app watching for questions is in the foreground and questions are not
pushed (no push channel is on, or `notify.reasons.ask` is off) (see "Host
questions").

`foreign_owner`: a request that needs the daemon or a session's holder
(any daemon or session method, `session.spawn`) found the stagent location
it would use — the run directory, a socket or a named pipe — owned by
another user (see `hello`'s `blocked`). Nothing was sent there. The
message names the location and its owner.

`agent_refused`: the local connection came from a process that a coding
agent (claude, codex, omp, pi, copilot, qwen, opencode, grok, agy) started — stagent walks its parents — or, on
macOS, from a process in a sandbox (Seatbelt, which coding agents run
their commands in), or from one it could not check: it exited first, or
its parents were more than 256 deep or kept changing (ADR 0004). A
holder answers whatever such a connection asks first with it and closes
the connection; the daemon refuses `config.set`, `presence.set`,
`notify.test`, `daemon.shutdown`, `session.set_nickname` (since 0.29.0),
`session.end_later`, `session.end_cancel`, `session.set_muted` and
`browser.open` (since 0.32.0), `session.set_groups` (since 0.37.0),
`session.restore_preview` and `session.restore` (since 0.41.0),
the host questions (`ask.open`, `ask.list`, `ask.answer`, since 0.42.0;
a coding agent's watch never takes them), the methods that change tasks
(`task.register`, `task.progress`, `task.forget`, `task.setup`,
`task.await_setup`) and those that change
schedules (`schedule.create`, `schedule.update`, `schedule.remove`,
`schedule.pause`, `schedule.resume`, `schedule.run_now`) or suggestions
(`suggestion.configure`, `suggestion.run_now`, `suggestion.dismiss`,
since 0.38.0) and
`delegation.answer` and `delegation.dispose` (since 0.31.0), and serves the rest (`hook.event`,
`holder.*`, reads, `task.list`, `schedule.list`, `schedule.runs`,
`schedule.preview`, `schedule.output`, `session.timeline`, `suggestion.get`, `delegation.get`,
`delegation.list`). `delegation.open` is the one method it serves only to
such a connection, from an agent running in a stagent session (ADR 0030,
see "Delegation requests"). The daemon decides
when the connection is made. The message says why. Only Linux and macOS
check, and only without `STAGENT_HOME`. `stagent bridge`, started by
sshd, has no agent among its parents, so the app does not see this error
unless the bridge itself runs under an agent; such a bridge answers
`session.spawn` and every `relay.*` method with it before starting
anything (a holder would refuse the bridge and keep running out of its
reach). It serves the read-only `github.*` methods and `host_screen.*`
all the same.

Requests on one connection are processed in order (input keystrokes keep
their order). Notifications may arrive at any time between responses.

## Starting the bridge

| host OS | exec command |
|---|---|
| Linux / macOS | `exec '<home>/.ssh-term/agent/bin/stagent' bridge` (single-quoted absolute path, `'` escaped as `'\''`) |
| Windows, sshd DefaultShell = cmd | `"<home>\.ssh-term\agent\bin\stagent.exe" bridge` |
| Windows, sshd DefaultShell = PowerShell | `& '<home>\.ssh-term\agent\bin\stagent.exe' bridge` |

The Linux / macOS line starts with `exec ` for WSL behind Windows' SSH
server (sshd DefaultShell = WSL's `bash.exe`): Win32-OpenSSH passes a
command starting with `'` to the outer bash unquoted, which drops every
argument after the path. That outer bash also expands `$` inside the
single quotes, so no argument contains one. Such a host is Linux to the
app (the uname probe runs before the PowerShell one whatever the banner
says), and its SFTP is never opened: Windows' `sftp-server.exe`, started
through WSL, does not answer.

The first request must be `hello`. If `result.protocol` differs from the
app's protocol, the app offers an update of the binary.

The bridge exits when stdin reaches EOF. On Windows it also exits when the
process that created its stdin pipe ends — Win32-OpenSSH's session process
(`sshd -z`) — since stdin may not reach EOF when that process is killed.

On the app's own machine the bridge runs without SSH: the app starts
`<home>/.ssh-term/agent/bin/stagent bridge` (`stagent.exe` on Windows)
as a child process, with the path and `bridge` as its argv (no shell),
and talks to it over the child's stdin/stdout the same way. It ends the
same way too: at EOF on stdin, and on Windows when the process that
created its stdin pipe — the app — ends.

### Versions and compatibility

- The app pins one stagent release (written by `scripts/release.sh`); that version
  is the minimum for every feature of the app. A host whose `hello.version`
  is older is updated as a whole (the binary, then `stagent install`); the
  app never offers part of its features to an older host.
- Apart from `host_id` (below), a key missing from an answer is read as
  its default, never as a sign of an older host. A method an older host
  answers `unknown_method` (`host_screen.*`, `usage.get`,
  `session.set_nickname`, `session.resume_at`, `session.end_later`, `session.set_muted`, `session.set_groups`, `suggestion.*`, `privacy.status`) is shown as needing the stagent update only as
  a safety net: such a host is older than the pin and is updated as a
  whole anyway.
- `protocol` stays 1. Raising it would make every app already released
  treat a newer host as needing an install it cannot do (the host's
  version is newer than its pin), so those apps could no longer open it.
- While `protocol` is 1, stagent only adds keys and methods. Something may
  be removed only when no released app uses it; `approval.respond` and
  `config.set` replacing the whole config qualify.
- Capabilities are reserved for what depends on the host OS. Linux and
  macOS keep relying on `persist`; Windows needs `persist_shell` as well.
  `github` is announced only on Windows, where the bridge serves the
  GitHub screen, `host_screen_ios` only on macOS, where the host
  screen shows iOS simulators (the other kinds work on every OS and need
  none; a missing tool, such as Xcode, is told by `host_screen.list`),
  `schedules` only on Linux and macOS, where the daemon runs
  schedules (定期実行), `stopped_agents` only on Linux and macOS,
  where the daemon keeps stopped agents (止まった agent), and
  `delegation` only on Linux and macOS, where the daemon takes
  delegation requests (委譲の頼み).
  `push_chat` is an exception that does not depend on the OS: an
  older stagent stores `notify.chat` like any unknown config key and
  silently never sends to it, so the app configures chat destinations
  only on hosts that announce it. `relay` is the other one: a relay
  involves a second host, which the app may not have opened (and so not
  updated) since it got a new pin, so the relay sheet offers as source and
  target only hosts whose last `hello` announced it. `timeline` (since
  0.41.0) is announced on every OS: without it the app offers no timeline.
  Whether a key is
  present is checked only for `host_id`.

## Methods

### Bridge

| method | params | result |
|---|---|---|
| `hello` | `{protocol, client, capabilities?[]}` — `capabilities`: what the app takes (since 0.28.0: `host_screen_binary`, `host_screen_tiles`) | `{protocol, version, os, arch, home, capabilities[], host_id?, blocked?}` |
| `ping` | – | `{}` |
| `session.spawn` | `{command[]?, shell?, cwd?, cols, rows, env?{}, task_id?}` | `{session}` — a detached session; app owns its size |
| `task.create` | `{repo, kind, number?, name?, title?, url?, base?, branch?, command[]?, cols, rows, env?{}, in_place?, switch_branch?, setup?}` | `{task, session?, existed}` — see "Creating a task"; empty or absent `command` = a terminal (the login shell; `cmd.exe` on Windows) |
| `task.preview` | `{repo, worktree_include?[], name?, branch?}` | `{repo, copies[{path, source, bytes}], links[{path}], skipped[{entry, source, reason}], total_bytes, truncated, setup?, orca_error?, name_problem?}` — see "Files to copy" and "Creating a task" |
| `task.remove` | `{id, force?, stop_sessions?, skip_archive?, dry_run?}` | `{changes[]?, changes_truncated?, unpushed?, sessions[]?, kept_branch?}` — see "Removing a task" |
| `worktree.list` | `{}` | `{worktree_folder?, watch_folders[], repos[{path, name, default_branch?, github, worktrees[{path, branch?, head?, missing?, locked?, lock_reason?, task_id?, sessions[]?, changes, unpushed, merged}]}], folders[{path, repo}]}` — see "Worktrees" |
| `worktree.sizes` | `{}` | `{entries[{path, bytes, modified_at?}], total}` — see "Worktrees" |
| `worktree.prs` | `{}` | `{prs[{path, number, state, url, merged}]}` — see "Worktrees" |
| `worktree.watch` | `{add?, remove?}` | `{watch_folders[]}` — see "Worktrees" |
| `worktree.remove` | `{path, force?, stop_sessions?, dry_run?}` | `{changes[]?, changes_truncated?, unpushed?, sessions[]?, kept_branch?, bytes?, entries[{name, bytes, dir}]?, removed_parent?}` — see "Worktrees" |
| `stopped.resume` | `{id, cols, rows, env?{}}` | `{session, existed}` — continues a stopped agent in a new kept shell (since 0.21.0; see "Stopped agents") |
| `stopped.restore` | `{id, cols, rows, env?{}, shell_only?}` | `{session, existed}` — brings a stopped shell back in a new kept shell, with the program the rules trust (since 0.32.0; see "Stopped shells") |
| `relay.prepare` | `{session_id? \| harness+conversation_id?, target, source_agent, source_host, memo?, memo_timeout_ms?, instruction?, lang?}` | `{relay_id, size?, sha256?, source, parts, memo}` — builds a relay's package on the relay source (since 0.26.0; see "Relay") |
| `relay.read` | `{relay_id, offset, max_bytes?}` | `{data, eof?}` — one chunk of the package (see "Relay") |
| `relay.receive` | `{relay_id, size, sha256}` | `{received}` — the relay target gets ready to take a package (see "Relay") |
| `relay.write` | `{relay_id, offset, data}` | `{received}` — one chunk of the package (see "Relay") |
| `relay.start` | `{relay_id, harness, model?, repo?, clone?, name?, branch?, cwd?, target_host, cols, rows, env?{}}` | `{task?, session, document, cloned?}` — unpacks, prepares the place to work and starts the agent (see "Relay") |
| `relay.abort` | `{relay_id}` | `{}` — undoes a failed `relay.start` (see "Relay") |
| `relay.discard` | `{relay_id}` | `{}` — removes what a relay left on the host but its document (see "Relay") |
| `privacy.status` | `{}` | `{services[{service, status}], executable?, app_path?}` — the macOS privacy permissions stagent has (see "Privacy permissions") |

`host_id` (32 lowercase hex chars) is 128 random bits stagent creates the
first time it runs (`stagent install`, the bridge's `hello` or the daemon)
and keeps in `<root>/host-id`, apart from `config.json`: `config.set` and
removing `notify` never change it; only `uninstall --level purge` removes
it. The app maps it to the saved connection it last used for this host,
to open notification links (`notify.click_base`). It is absent when it
could not be read or created, and from stagent versions before 0.4.0.

`blocked: {path, owner}` is present when another user owns this host's
stagent location, so no daemon, kept shell or detached session can work
here until that user or the host's administrator removes it: `path` is the
run directory (`/tmp/stagent-<uid>` on Linux), the parent of a relocated
data directory, or the daemon's socket or named pipe
(`\\.\pipe\stagent-<SID>`); `owner` is that user's name, or their uid
(Unix) / SID (Windows) when it does not resolve. Someone created it first,
in a shared temporary directory or the shared pipe namespace; stagent
checks the owner of every socket and pipe it connects to (on Windows a
pipe owned by `BUILTIN\Administrators` counts as the user's own: an
administrator's elevated daemon) and never connects to another user's.
A Windows pipe whose DACL refuses the user is reported here too when its
owner can still be read; when that is refused as well, the connection
fails as an ordinary error and `blocked` is absent. Plain SSH terminals
are unaffected. Absent from stagent versions before 0.7.0.

`session.spawn` starts the command with the environment of the user's login
shell (`$SHELL -l -i`, then `$SHELL -l`, each 5 s at most, 10 s in all;
captured once per bridge), not the
narrower one of the SSH exec channel, so agents on a PATH set in
`~/.bash_profile` / `~/.zprofile` / `~/.zshrc` are found. A bare command
name still missing from that PATH is looked up in the usual per-user tool
directories (`~/.bun/bin`, `~/.local/bin`, npm/pnpm/volta/nvm/fnm/mise,
Homebrew). `env` entries override both.

A program that ends at once can take its holder with it before the bridge
reaches the holder; the answer is then the session as the daemon lists it
(ended, or about to be), as for `task.create` and `task.remove`'s session,
rather than an `internal` error.

`task_id` ties the new session to that task (`Session.task_id`, see
"Tasks"): the way to add a session to an `in_place` task (the task
detail's agent and terminal). A worktree task's sessions are those in its
worktree anyway, so there it changes nothing; an unknown id ties nothing.
The holder is started with `stagent run --task <id>` and registers with it;
the daemon decides.

With `shell: true` (capability `persist`) the session runs the user's
shell instead of a command. On Linux and macOS that is their login shell:
argv `[<shell>, "-l"]`, `<shell>` being `SHELL` of that captured
environment (`/bin/sh` when unset). On Windows (capability
`persist_shell`) it is the shell an SSH terminal of the account gets:
argv `[<shell>]`, `<shell>` being the bridge's `SHELL` — sshd sets it to
its `DefaultShell`, `cmd.exe` when that is unset — or `%ComSpec%` when
`SHELL` is empty; no `-l` (Windows PowerShell 5.1 would run it as a
command and exit). `command` must then be empty or absent (`bad_request`
otherwise). This is how a terminal tab runs its shell in a persistent
session: it outlives the SSH connection and is re-attached later.

A kept shell — `shell: true`, a task opened as a terminal
(`task.create` without a command) and a restored stopped shell
(`stopped.restore`) — gets `BROWSER` (since 0.32.0): the
bridge writes a launcher `bin/stagent-open` (`bin/stagent-open.cmd` on
Windows) that runs `stagent open` with its arguments, and points
`BROWSER` at it, so a program in the shell that opens a page (a dev
server, `gh auth login --web`) opens it on the app's machine (see `stagent
open` under "Command-line tools"). It is one program rather than
`stagent open`, as tools read `BROWSER` as a command line differently
(vite runs it whole). A `BROWSER` already in the environment (the login
shell's, the bridge's or the app's `env`) stays, and `config.json`'s
`disable_shell_browser` (default false) leaves it unset; either applies
to shells started after it.

A holder whose command is a bare `powershell.exe` or `pwsh.exe` (no
arguments; Windows only) starts it with `-NoExit -EncodedCommand <hook>`:
after the profiles, the prompt function is wrapped so that each prompt
sets the process's working directory to the last file system location
(`Set-Location` alone does not change it, and the GitHub screen reads
it). The wrapped prompt runs first and still sees the command's `$?`
and `$LASTEXITCODE`. `Session.command` stays the bare shell. The
PowerShell profile block of the shell wrapper has the same hook, for the
terminals sshd starts (see "Command-line tools"); wrapping twice changes
nothing.

On Linux a holder that must leave the login session it was started from
(here the bridge's SSH session) to outlive it moves itself into a new scope
of the user's service manager as the first thing `stagent run` does — see
"Leaving the login session" under Command-line tools. The bridge starts
holders directly there. On macOS, while the user is logged in to the GUI,
the bridge starts them in the GUI login session so that the agent can use
the login keychain — see "Starting in the GUI login session".

Capabilities: `screen_mode`, `spawn`, `hooks`, `transcript`, `push`,
`push_chat`, `persist`, `worktrees`, `relay`, `host_screen_binary`,
`host_screen_tiles`, on Windows `persist_shell` and `github`, on macOS
`host_screen_ios`, and on Linux and macOS `schedules`,
`stopped_agents`, `delegation` and `ask`.
`push_chat` announces the chat destination (`notify.chat`) and
`notify.test`'s `channels`: an older stagent stores `notify.chat` like
any unknown key without sending to it, so an app configures chat
destinations only on hosts that announce it. `persist` announces everything
this document marks with it: `session.spawn` `shell`, attach resume
(`since`, `offset`, `resumed`, `output.end`), the `hangup` signal,
input-mode restoring snapshots and sessions changing from `passthrough`
to `detached` (handoff). An app that relies on them treats a bridge
without `persist` as needing an update. Windows bridges before 0.5.0
announced `persist` but refused `shell` with `unsupported`; on Windows
`persist_shell` announces that `shell` works, and an app treats a
Windows bridge without it as needing an update. `github` (Windows only)
announces the `github.*` methods below. `host_screen_ios` (macOS only,
since 0.11.0) announces the host screen's `ios` kind below: its `list`
section and `start` of a simulator. `schedules` (Linux and macOS, since
0.17.0) announces the `schedule.*` methods (see "Schedules"); a stagent
before it answers them `unknown_method`, and on any other OS the daemon
answers them `unsupported`. Where it is announced, stagent 0.38.0 and
later also serve the `suggestion.*` methods (see "Suggestions"): there is
no capability of their own, `watch` without `suggestions` tells an older
one. `worktrees` (every OS, since 0.18.0)
announces the `worktree.*` methods (see "Worktrees"); a stagent before it
answers them `unknown_method`. `stopped_agents` (Linux and macOS, since
0.21.0) announces the stopped agents: `watch`'s `stopped`,
`stopped.updated`, `stopped.remove` and `stopped.resume` (see "Stopped
agents"), and since 0.32.0 the stopped shells too: `watch`'s
`stopped_shells`, `stopped.updated`'s `shells` and `stopped.restore` (see
"Stopped shells"); on any other OS both lists are always empty and the
methods answer `unsupported`. `relay` (every OS, since 0.26.0) announces
the `relay.*` methods, `relay.progress`, `Session.relay`,
`Conversation.relay` and `Task.relay_id` (see "Relay"); a stagent before
it answers the methods `unknown_method`, and an app offers relays only
between hosts that both announce it. `host_screen_binary` (every OS,
since 0.28.0) announces the host screen's binary frame channel
(`host_screen.channel`, `stagent host-screen-channel`, see "Host
screen"); unlike the others the app announces it too, in `hello`'s
`capabilities`, and the bridge serves `host_screen.channel` only then.
`host_screen_tiles` (every OS, since 0.28.0) announces `tiles` records on
that channel and `host_screen.keyframe` (see "Tiles" under "Host
screen"); the app announces it too, and stagent sends tiles only to an
app that did. `delegation` (Linux and macOS, since 0.31.0) announces the
delegation requests: `watch`'s `delegations`, `delegation.changed`,
`delegation.answer`, `delegation.get`, `delegation.list` and
`delegation.dispose` (see
"Delegation requests"); a stagent before it answers the methods
`unknown_method`, and on any other OS `watch`'s `delegations` is always
empty and `delegation.open` answers `unsupported`. `ask` (Linux and macOS, since 0.42.0) announces the host
questions (`ask.list`, `ask.answer`, `ask.opened`, `ask.closed`, see
"Host questions"); on any other OS the daemon answers their methods
`unsupported`. An app takes questions with `watch`'s `ask`, which the
bridge keeps for the watch it restores after a daemon restart.

#### Creating a task (`task.create`, `stagent task run`)

`task.create` makes a task (see "Tasks") and starts its first session,
the prepared one, on the spawn queue; refused with `agent_refused` to a
coding agent's process tree before anything starts (ADR 0004). The task's
preparation runs in that session, not in the bridge (ADR 0006):

1. `repo` is made canonical (`git rev-parse --show-toplevel`, symlinks
   resolved; `bad_request` when it is no git checkout). `kind` is `issue`
   or `pr` with `number` positive, or `name` (a named task, since 0.14.0, #877) with `name`
   and no `number` (`bad_request` otherwise). A named task ignores
   `title` and `url` and cannot be `in_place` (`bad_request`); its `name`
   must be valid (below, `bad_request` otherwise) and `config.json` must
   have `worktree_folder` (`bad_request` "task.create: worktree_folder is
   not set" otherwise).
2. Branch and base: an issue's `branch` is the given one (checked with
   `git check-ref-format --branch`, `bad_request` when invalid) or
   `<number>-<slug>`, the slug being the title lower-cased with every run
   of characters other than `a-z0-9` one `-`, trimmed of `-`, cut to 40
   characters (`issue-<number>` alone when nothing is left); a named
   task's the given one (checked the same way) or its `name`; `base` is
   the given one or the default branch the checkout knows (`origin/HEAD`,
   else origin's `main` or `master`; `bad_request` without one). A PR's
   are its head and base branch from `gh pr view <number> --json
   headRefName,baseRefName` (`unavailable` with gh's message when that
   fails); `branch` and `base` are ignored. An `in_place` task without
   `switch_branch` records the checkout's current branch. A task that
   exists keeps its own unless the app gives an issue's or named task's
   `branch` / `base`.
3. The daemon registers it (`task.register`, atomic by `repo` + `number`,
   or `repo` + `name`):
   - `ready` (or `missing`, `removing`): nothing starts; `{task, existed:
     true}`. The `task.list` before it checks a `missing` task as the
     daemon does (see "Tasks"), so one whose worktree is back is `ready`
     here and opens as usual (since 0.19.0).
   - `preparing`: nothing starts; `{task, session, existed: true}` with
     its live prepared session (no `session` while that one has not
     registered yet).
   - `failed` (or interrupted): prepared again as below (`existed: false`).
   - `in_place` on a checkout another number's `in_place` task uses:
     `in_use`.
4. A worktree task works in its place (`task.worktree`): with
   `worktree_folder` set, `<worktree_folder>/<repo's name>/<name>` for a
   named task and `<worktree_folder>/<repo's name>/<number>-<slug>` for an
   Issue or PR (the default branch above, whatever `branch` is); without
   it, an Issue's or PR's is `<parent of repo>/<repo's name>-<number>`.
   A new named task's place must not exist or be an empty directory
   (`bad_request` before anything is registered); a task that exists
   keeps the place it has. The bridge makes that directory, empty (with
   any missing parents), and starts the prepared session there; an
   `in_place` task's session starts in `repo`. So the session's `cwd` is
   the task's place from the start (its `task_id` follows). The session
   runs `<stagent> task run [--switch-branch] [--setup] <task id> --
   <command…>` (`command`, or the login shell `[$SHELL, "-l"]` — on
   Windows `[%ComSpec%]`, `cmd.exe` — when it is empty); its `harness` is
   that of `<command…>`. `env`, `cols` and `rows` are as for
   `session.spawn` (the login shell's environment; git and gh are looked
   up like a bare command). The reply is `{task, session}` (`existed:
   false`) once the holder answers.

A named task's `name` is 1–64 characters without whitespace, control
characters or any of `/ \ : * ? " < > |`, does not start with `.` or `-`,
and is a branch name `git check-ref-format --branch` prints back as it is
(the app checks all but git). It names the task, its default branch and
its directory under `worktree_folder`.

`task.preview` with a non-empty `name` (since 0.14.0, #877) also answers `name_problem`, why a
new named task of `repo` could not take that name with `branch` (default
`name`) — the first of: `invalid` (not a valid name), `task` (a task of
`repo` has that name), `folder` (`<worktree_folder>/<repo's name>/<name>`
exists), `branch` (the local branch `refs/heads/<branch>` exists; a
`task.create` would take it as it is), `no_folder` (`worktree_folder` is
not set). It is absent when the name is free. The app asks while the name
is typed; `task.create` checks again.

`stagent task run` reads the task (`task.list`) and runs its stages,
announcing each with `task.progress {id, stage}` and a `[stagent] <stage>`
line in the terminal, where the commands it runs (`$ git …`, `$ gh …`)
and their output show:

- `fetch`: `git fetch origin <base>`. Failing (offline, no `origin`) is
  only a line in the terminal.
- `branch`:
  - Issue: `gh issue develop <number> --base <base> --name <branch>` in
    `repo` (gh links the branch to the issue on GitHub, or uses the linked
    branch of that name, and fetches it); a local branch tracking
    `origin/<branch>` follows. When gh fails (permissions, network,
    unauthenticated) the branch is made locally from `origin/<base>` (else
    the local `<base>`) only, with one line saying so.
  - Named: as an issue's without gh: the local `<branch>` as it is, else
    one tracking `origin/<branch>` when the checkout knows it, else `git
    branch --no-track <branch>` from `origin/<base>` (else the local
    `<base>`).
  - PR: `git worktree add --detach <worktree>`, then `gh pr checkout
    <number> --branch <head>` inside it (gh fetches fork PRs and sets
    their push remote). A branch of that name checked out in another
    worktree fails, naming it.
  - `in_place`: with `--switch-branch` (`switch_branch`) the issue's branch
    is made as above and `git switch`ed to in `repo`, a PR's checked out
    with `gh pr checkout` in `repo`; without it the checkout stays as it
    is.
- `worktree` (worktree tasks): `git -C <repo> worktree add <worktree>
  <branch>` into the empty directory. A worktree of `repo` already there
  on `<branch>` is taken as it is; one on another branch fails, as does a
  non-empty directory that is no worktree of `repo` and a branch checked
  out in another worktree (the error names its path). A worktree git
  still lists there without its `.git` is first unregistered alone (`git
  worktree remove <worktree>`, its directory removed when empty; a git
  before 2.18 prunes, `git worktree prune`); with a non-empty directory
  it fails as above. A worktree a killed `git worktree add` left half
  made (the session stopped, a crash, power lost: no files or part of
  them, still locked with the add's reason `initializing`) is removed
  with `git -C <repo> worktree remove -f -f <worktree>` and added anew;
  this also holds for a PR's `--detach` add. Only the task's own
  preparation runs this, and the daemon prepares a task once at a time (a
  `preparing` task with a live session is not prepared again), so the
  add that left it is gone. Before 0.19.0 such a worktree was taken as it
  was and the task got ready with no files. stagent runs its own `git
  worktree add` (this one and a PR's `--detach` add) in the C locale
  (`LC_ALL=C`, without `LANGUAGE`): git translates the lock's reason
  (German `initialisiere`), and a half-made worktree would then be
  taken for one the user locked. On Windows every git call
  gets `-c core.longpaths=true`.
- `copy` (worktree tasks): the shared directories are linked and the
  files to copy copied from `repo` into the worktree (see "Files to
  copy"). It never fails: what cannot be linked or copied is a line in
  the terminal, and setup and the agent follow.
- `setup`: `scripts.setup` of the `orca.yaml` in the task's place (see
  below); always for a worktree task, for an `in_place` one only with
  `--setup` (`setup`). No file or no script: nothing to run. The script
  comes from the task's branch — a fork's PR included — so it runs only
  when it is the source checkout's own (its `orca.yaml` as preparation
  found it, read before an `in_place` task switches branch; an `in_place`
  task prepared again on its branch already has none to compare with) or
  its content was approved for that source checkout (setup の承認, ADR
  0023, since 0.19.0). Otherwise the terminal shows the script and
  `stagent task run` waits, without a time limit, for the app
  (`task.await_setup`, see "Tasks"): the task stays `preparing` at stage
  `setup` with `setup_pending {script, hash}`, and the app answers with
  `task.setup {id, hash, run}`. `run: true` runs the script and approves
  its content (`hash`: the hex SHA-256 of the script's text) for the
  source checkout in `state/setup-approvals.json`, so a task with the
  same content is not asked about again; a changed content is asked
  about again. `run: false` skips setup (a line in the terminal) and the
  agent starts. `task.setup` is `bad_request` when the task waits on no
  script or on another one (`hash`), `not_found` for an unknown `id`.
  Ending the session while it waits ends the preparation as interrupted.
- `agent`: reported once `<command…>` is found, then run: `exec`ed on
  Linux and macOS (the session's program becomes the agent), a child on
  the same console on Windows (batch files through `cmd.exe` as for
  `session.spawn`). The task is `ready`. When the agent cannot be started
  after all (`exec` failing, e.g. a script's missing interpreter), that is
  reported as `task.progress {id, stage: agent, error, session_id}` from
  the prepared session: the task is `failed` with stage `agent`.

A relay's task (`relay.start`, `stagent task run --relay`) has a `relay`
stage after `worktree` (see "Relay").

An `in_place` task has no `worktree` and `copy` stages. A failing stage
prints the error, reports it (`task.progress {id, stage, error}`: the
task is `failed` with that `stage`), starts no agent and exits non-zero
(1; 127 when `<command…>` is not found): the session ends as an abnormal
exit, its output kept in the scrollback. A worktree directory left empty
is removed (`stagent task run` leaves it first). `task.create` on the
failed task runs every stage again, each safe to repeat: the branch and
the worktree on it are taken as they are, only what is missing is
copied or linked (nothing is overwritten), setup runs again.

Time limits (since 0.19.0, #1541): a git or gh command that can hang —
on the network, on a credential or permission prompt nobody sees, on a
huge checkout — is stopped at its limit (SIGTERM, killed 10 s later;
killed on Windows), as Orca's: 120 s for `git fetch` (the `fetch`
stage's and an issue branch's), `gh issue develop`, `gh pr checkout` and
`task.remove`'s `gh pr view`; 180 s for `git worktree add`; 30 s for
`task.remove`'s `git status`. `STAGENT_GIT_TIMEOUT_SCALE` in the login
shell's environment (a positive number: `5` is five times as long)
lengthens them for a repository too large for them (LFS). A command over
its limit fails with `<git|gh> <subcommand>: timed out after <limit>
(STAGENT_GIT_TIMEOUT_SCALE lengthens the limit)`: the `fetch` stage is
skipped with a line saying so (`fetch timed out after <limit>: skipped,
…`) and the branch made from what the checkout has; `gh issue develop`
makes the branch locally, as when gh fails; `gh pr checkout` and `git
worktree add` fail their stage (`branch`, `worktree`), and `task.create`
prepares the task again (a stopped `git worktree add` removes what it
made). A git command of preparing or removing that fails on a lock
another git in the repository holds (`…/index.lock`, a ref's `.lock`,
the config's or packed-refs') runs again after 50, 150 and 400 ms, each
retry a terminal line; a lock still there then is its failure.
`scripts.setup` and `scripts.archive` have no limit: they run on the
terminal, where ^C stops them.

`orca.yaml` (Orca's per-repository file at a checkout's root; stagent
only reads it): `scripts.setup`, `scripts.archive` (strings) and
`worktree.sharedDirectories` (strings) are used; other keys are ignored.
A file over 256 KiB, invalid YAML, a repeated key or a document that is
not a mapping makes the file unusable: setup fails with that error (the
source checkout's broken file only loses its `sharedDirectories`: a
warning line, and copying goes on). A value of another type, or a string
over 64 KiB, is dropped alone. A script runs with `ORCA_ROOT_PATH` (the
source checkout), `ORCA_WORKTREE_PATH` (the task's place, also its
working directory) and `ORCA_WORKSPACE_NAME` (that directory's name)
added to the session's environment, its input and output on the
terminal:

- Linux, macOS: the login shell — `$SHELL` when it is `sh`, `bash`,
  `zsh`, `dash`, `ksh`, `mksh`, `ash` or `yash`, else `/bin/sh` — as
  `<shell> -l -c 'set -e␤<script>'`: the first failing command fails it.
- Windows: a `.cmd` runner in `%ComSpec%` (`cmd.exe /d /s /c`), as Orca's:
  `@echo off`, `setlocal EnableExtensions DisableDelayedExpansion`, then
  for each line (blank lines and `::` / `rem` comments left out) `call
  <line>` and `if errorlevel 1 exit /b %errorlevel%`. Being `call`ed, a
  line that is an `if` or `for` statement does not run (cmd: `'if' is not
  recognized…`, errorlevel 1), in Orca too. A script starting
  with `#!` runs in Git for Windows' `bash.exe` (`bin\bash.exe` or
  `usr\bin\bash.exe` of the installation git runs from; never
  System32's) with `set -e` first and the `ORCA_*` paths written
  `/c/…`; without that bash it fails before running anything.

#### Files to copy (`task.preview`, the `copy` stage)

A new worktree gets from its source checkout (`repo`) copies of the files
to copy (コピーするファイル) and links to the shared directories
(共有ディレクトリ). The `copy` stage and `task.preview` resolve them with
the same code, against `repo` as it is now:

- Sources (`source`): `include` — `repo`'s `.worktreeinclude`, read as
  Orca does: one literal path per line from the root (`\` read as `/`, a
  leading `./` and a trailing `/` dropped, a repeated path taken once);
  blank lines and lines starting with `#` are ignored; a line with `*`,
  `?` or `[`, starting with `!`, absolute, or with a `..` or `.git` component is
  skipped (`invalid`); a file over 256 KiB is skipped whole (one skip,
  entry `.worktreeinclude`, `invalid`); past 1,000 valid lines the rest
  are skipped (`limit`). `app` — `config.json`'s
  `repos.<repo>.worktree_include` (see `config.set`): git pathspec globs
  from the root (`*`, `?`, `[…]`, `**`; case-sensitive; a directory
  selects everything in it; no negation), each listed with `git ls-files
  -o -i --exclude-standard -z -- ':(glob)<pattern>'`. The two have no
  precedence; a path both select is copied once (as `include`'s, which
  is resolved first).
- Only what exists and is gitignored is copied. A tracked path (for a
  directory: one holding a tracked file) is skipped silently in the
  terminal (`tracked`); an untracked path that is not gitignored is
  skipped with a warning (`not_ignored`); a `.worktreeinclude` path that
  does not exist (`missing`) and a pattern that selects nothing
  (`no_match`) get one line each. An app pattern's matches are listed file
  by file, a `.worktreeinclude` line as it is (a directory whole).
- Shared directories: every one of `worktree.sharedDirectories` of
  `repo`'s `orca.yaml` (paths as in `.worktreeinclude`); one inside
  another listed one is dropped (the outer one links). Only those that
  exist, are directories and are gitignored (untracked) are linked
  (`links`), the rest passed over silently. Anything either source lists
  inside a linked directory is skipped (`under_link`).
- Limits: 2 GiB and 50,000 filesystem entries for one worktree. A copy
  that would pass either is skipped with a warning (`limit`); later ones
  that fit are still copied.

The `copy` stage first links each shared directory at the same path in
the worktree — a symbolic link on Linux and macOS; on Windows a junction,
else a directory symbolic link (Developer Mode or elevation; on a network
share, where a junction would not resolve, only this, with elevation) — then
copies, in order: a file, or a directory with what is in it (a top-level
symbolic link as what it points to, links inside a directory as links),
each file through a temporary file renamed into place. A destination
that exists is left as it is (the terminal says `already there`, the
only use of that reason): retried, the stage links and copies only what
is missing. When a shared directory cannot be linked (on Windows neither
way works) the terminal gets one warning line and what the sources list
inside it is copied as ordinary files instead; neither this nor any
copy error reaches `Task.error` or the app. `stagent task run` reads the
app's patterns from `config.json` itself (only the daemon writes it).

`task.preview` answers, for `repo` made canonical (`bad_request` when it
is no git checkout), what a new worktree would get if every shared
directory linked: `copies` in order (`bytes`: a directory's files
summed), `links`, `skipped` with `reason` `tracked`, `not_ignored`,
`missing`, `no_match`, `under_link`, `invalid` or `limit`, `total_bytes`
of every copy. `copies` and `skipped` hold 500 rows at most, `truncated:
true` when either was cut. `worktree_include`, when present (an empty
list too), is used instead of the saved patterns — an unsaved trial; an
invalid pattern there is skipped (`invalid`). `setup` is `repo`'s
`orca.yaml` `scripts.setup` (absent with no file or no script);
`orca_error`, one line, says that file is unusable (its
`sharedDirectories` are then ignored). git runs with the login shell's
environment, as for `session.spawn`, on the bridge's own `preview` queue
(never delaying the daemon and spawn queues); agent descendants may call
it (ADR 0004).

#### Removing a task (`task.remove`, `stagent task remove`)

`task.remove` is 片付け (ADR 0006) on a queue of its own (neither the
daemon's nor the spawn queue), git and gh run in the login shell's
environment as for `task.create`; refused with `agent_refused` to a coding
agent's process tree, a dry run included (ADR 0004). An unknown `id` is
`not_found`; a `removing` task is `busy`, and so is a `preparing` one
unless `stop_sessions` (see below).

`dry_run: true` changes nothing and reports what is in the way:

- `refusals[]` (since 0.19.0): why the worktree is not removed at all
  (確認に並ぶ断る理由), each `{kind, paths?}` (`paths` canonical). Unlike
  changes and sessions neither `force` nor `stop_sessions` overrides one:
  the user deals with it first. Kinds:
  - `nested_worktrees`: other worktrees git lists for `repo` lie inside
    the worktree and their directories are there (`claude --worktree`'s
    `.claude/worktrees/*`), `paths` in git's order. `git worktree remove`
    — `--force` or not — would take them, their changes included, when
    the worktree ignores them; they are removed first.
  - `submodules`: the worktree has submodules — its git directory has
    `modules`, or a submodule in its index is checked out — which `git
    worktree remove` refuses, `--force` or not; `paths` are the
    submodules in its index. Also for `worktree.remove` of a worktree no
    task has.
  - `locked`: the worktree is locked (`git worktree lock`); not, for a
    task's worktree, the lock of a killed `git worktree add` (reason
    `initializing`), which 片付け takes. They unlock it first. Also for
    `worktree.remove`, where another tool's half-made worktree, whose add
    may still be at work, is `locked` too.

  `task.remove`, `worktree.remove` and `worktree.list` tell the
  refusals in one place, so the three always agree.

  More kinds may come; an app shows one it does not know by its `kind`
  and `paths`, still as a refusal.
- `changes[]`: the worktree's `git status --porcelain` lines (`XY path`,
  a rename `XY from -> to`): tracked files changed, staged or not, and
  untracked files git does not ignore, each file a line, and a submodule
  with changes inside it. The user's git settings do not hide any (`git
  status --untracked-files=all --ignore-submodules=none`), and the status
  takes no lock (`GIT_OPTIONAL_LOCKS=0`: an agent may work there).
  Ignored files (a copied `.env`) and the shared directories' links are
  not changes. At most 200 lines, then
  `changes_truncated: true`. None when git does not list the worktree,
  nor for a worktree a killed `git worktree add` left half made (see the
  `worktree` stage of `task.create`: git would list every file deleted).
  A `git status` over its 30 s limit (see "Time limits" above) fails the
  dry run and the removal, before anything changes.
- `unpushed`: `git rev-list <branch> --not --remotes --count` in `repo`
  (omitted: 0 or no such branch). It refuses nothing: the branch is kept.
- `sessions[]`: ids of the task's live sessions (`Session.task_id`;
  agents and kept shells).

An `in_place` or `missing` task's dry run is `{}`: it has no worktree to
look in. So is that of a task whose `repo` and `worktree` are both
gone (removed by hand, in any state), since 0.18.4.

The removal:

- A `preparing` task (any kind) without `stop_sessions` is `busy`. With
  it, its live sessions are stopped first as in stage 1 (sessions bound to
  the task meanwhile too); the task is then `failed` (interrupted) and the
  removal goes on as for that; still `preparing` is `busy`.
- `in_place`: the record is forgotten (`task.forget`), nothing else.
- `missing`: when git still lists the worktree without its directory,
  that worktree alone is unregistered (`git worktree remove <worktree>`;
  a git before 2.18 prunes); then the `branch` stage (4 below) runs and
  the record is forgotten (with `kept_branch`); no archive. Other
  worktrees of `repo` whose directories are gone (on a volume taken
  away, say) and locked ones stay registered. Before 0.19.0 `git worktree
  prune` unregistered them all, and the branch was left without a word.
  Since 0.19.0 this runs as the other removals do: the task becomes
  `removing` (`stop`, no session to stop) and `<stagent> task remove
  --missing <task id>` runs it in a session (see below).
- `repo` gone — with `worktree` too (removed by hand, in any state), or
  a `missing` task's: the record is forgotten and the branch, which no
  git can check there, is named in `kept_branch` (since 0.19.0). Before
  0.18.4 the `worktree` stage failed on the missing `repo` (`chdir …: no
  such file or directory`).
- Otherwise a refusal reason is `refused` whatever `force` and
  `stop_sessions` say — so an app that skips the dry run (one before
  0.19.0) is refused too —, `changes` without `force` `not_clean`, live
  sessions without `stop_sessions` `busy`, all before anything changes.
  `stagent task remove` checks the refusal reasons again before its
  first stage (the `worktree` stage fails with them); a reason that came
  after the bridge's check (the user locked the worktree while the
  sessions stopped) is answered `refused` all the same, the task back as
  it was. Then:
  1. `stop` (the task becomes `removing`; another removal already there
     makes it `busy`): each live session gets `session.signal hangup`,
     those still live after 5 s `kill`; sessions bound to the task
     meanwhile are stopped the same way (up to 3 rounds). One still live
     after that makes it `busy` and the task goes back as it was (with
     that error). Ended sessions stay listed.
  2. `archive`: `scripts.archive` of the source checkout's `orca.yaml`, run
     like setup (see above) with the worktree as its working directory;
     not with `skip_archive`, nor when git does not list the worktree or
     a killed `git worktree add` left it half made (nothing was checked
     out). An unusable `orca.yaml` fails this stage.
  3. `worktree`: the shared directories (`worktree.sharedDirectories` of
     the source checkout's `orca.yaml`) that are links in the worktree
     (symbolic links; on Windows also junctions) are unlinked — only the
     link, nothing under it — then `git -C <repo> worktree remove
     [--force] <worktree>` (`--force` with `force`). A worktree whose
     directory is gone is unregistered alone (`git worktree remove
     <worktree>`; a git before 2.18 cannot, so `git worktree prune` runs
     instead). A worktree git no longer lists is left as it is, its
     directory removed only when empty. A locked worktree is never
     touched (git refuses to remove it, prune skips it) — but a half-made
     one (lock reason `initializing`, see the `worktree` stage of
     `task.create`), which goes with `worktree remove -f -f` despite the
     add's lock, `force` or not, its directory there or not; the task's
     sessions have stopped by then. A lock of any other reason (`git
     worktree lock`) fails this stage with git's refusal. Before 0.19.0
     the half-made worktree failed this stage too.
  4. `branch`: `git branch -d <branch>` in `repo`. When git refuses (a
     squash or rebase merge leaves the branch unmerged for it), the
     branch's commit is looked up once and goes when no commit would be
     lost:
     - git finds its changes in the task's `base` or the default branch,
       each as `refs/remotes/origin/<name>` and `refs/heads/<name>`
       (whichever exist): the commit is an ancestor of one; or `git
       merge-tree --write-tree <base> <commit>` comes out as the base's
       own tree; or, when that merge conflicts (the base changed the
       same lines since), a branch without merge commits has every
       commit's patch in the base (`git cherry` marks them all `-`), or
       merging the commit into the base's commit that touched exactly
       the files the branch changed (looked for only when the base has
       at most 200 commits since they parted) comes out as that commit's
       tree. A branch whose commits change nothing is not merged.
       merge-tree's objects go to a temporary object directory, removed
       afterwards; or
     - `gh pr view <branch> --json state,headRefOid` in `repo` (a PR
       task: `gh pr view <number>`, which also finds a fork's pull
       request) answers `MERGED` with `headRefOid` that commit; or
     - neither, and `git fetch origin <base>` (for each base; failing —
       offline, without origin, over its 120 s limit — is only logged)
       moved one of them, and git finds its changes now.

     It is then deleted with `git update-ref -d refs/heads/<branch>
     <commit>` (git refuses when the branch moved meanwhile) and its
     `branch.<branch>` configuration removed; a branch checked out in a
     worktree is not. Anything else — gh failing included (or over its
     120 s limit), a git before 2.38 (no `merge-tree --write-tree`: only
     `branch -d` and gh tell), the branch moved — keeps it, named in
     `kept_branch`. Remote branches are never deleted or pushed: the
     only network call is `git fetch origin <base>` of the bases (the
     task's `base` and the default branch), which moves only origin's
     remote-tracking branches of those — never the task's branch, local
     or remote. It lets git see a merge done on GitHub without gh. Before
     0.19.0 git did not tell squash and rebase merges, and a branch gh
     found merged was deleted with `git branch -D` whatever commit it was
     on by then.
  5. The record is forgotten: `task.forget {id, kept_branch?}`, so
     watchers get `task.removed {id, kept_branch?}`.

  Each stage is `task.progress {id, stage}` (`Task.stage`, state
  `removing`). A failing stage — the archive script, `git worktree
  remove` (a process stagent does not know holding a file, …) — takes the
  task back to the state it had (`ready`, or `failed`) with its one-line
  `error` and the failed `stage`, keeps the record and is answered `internal` with that line
  (git's own error for `worktree remove`). `task.remove` again retries;
  `skip_archive` leaves a failing archive out.

Since 0.19.0 stages 2–5 always run in a new detached session (like
`session.spawn`'s, in the app's session list) whose `cwd` is the source
checkout (Windows cannot remove a worktree that is a process's working
directory), running `<stagent> task remove [--force] [--skip-archive]
[--folder <worktree folder>] --result <file> <task id>` (`--skip-archive`
with `skip_archive`, or when git does not list the worktree; `--folder`
for `worktree.remove`, see there): its terminal shows each stage
(`[stagent] <stage>`), the commands and their output; it exits non-zero
on a failure. Before telling the daemon (`task.forget`, or the failed
stage) it writes `{kept_branch?, removed_parent?, error?, refusals?}` to
`<file>`, a file of the bridge's run directory, deleted once read, or as
soon as the bridge stops waiting (nothing is written then). The
session is not tied to the task. Before starting it the bridge hands the
removal to it: `task.progress {id, stage, session_id}` of the session's
first stage (`archive`, or `worktree` without archive). The reply comes
when the removal has finished: `{kept_branch?}` once the daemon reported
`task.removed`, or the error above once the task left `removing`. When
the bridge goes away first — the app's SSH connection closing — the
removal carries on in that session: the worktree, the branch and the
record go all the same, and an app connecting again gets
`task.removed {id, kept_branch?}` (or, when it came after, no longer
finds the task). Before 0.19.0 the bridge ran stages 3–5 itself when
there was no archive, and a closed connection stopped git halfway,
leaving the task `removing` until the daemon restarted (#1540).

A removal whose remover goes is over without a restart: when the
connection that started it (the bridge stopping the sessions) closes
before handing it to a session, when that session ends before the record
went, or when it does not register within 30 s of the hand-off, the
daemon takes the task back to the state it had (`ready`, or `failed`)
with `error: "interrupted"`, keeping the `stage` it got to; `task.remove`
again starts over (each stage is safe to run twice).

Every removal unties the task's sessions, ended ones still listed
included (`session.updated` without `task_id`).

#### Worktrees (`worktree.*`)

Since 0.18.0 (capability `worktrees`, every OS, #1122, ADR 0016) the
bridge lists every linked worktree git knows on the host — a task's or
not: Orca's, `claude --worktree`'s, made by hand — with the other
folders left in the worktree folder (置き場のほかのフォルダ), and removes
them (worktree を消す). git and gh run in the login shell's environment
as for `task.remove`. As with `task.remove` (ADR 0006) the work stays
off the daemon's and spawn queues: `worktree.list` and `worktree.watch`
share a queue of their own, `worktree.sizes` and `worktree.prs` have one
each (a disk walk or gh never holds up the list), and `worktree.remove`
runs on `task.remove`'s queue, one removal at a time.

The inventory (目録), made again for each call: candidate directories
are config.json's `worktree_repos`, the task records' `repo` and (not
`in_place`) `worktree`, `<worktree_folder>/*` and
`<worktree_folder>/*/*` that have a `.git` (file or directory) directly
in them, `<watched folder>/*` likewise, and the sessions' (ended ones
too) `cwd` that exist; names starting with `.` are not matched by `*`.
Each candidate is taken to the nearest directory at or above it with a
`.git`; unless that is a source checkout or worktree already found, `git
worktree list --porcelain` runs there, whose first entry is the source
checkout. A repository around others (dotfiles kept in git at `~`) so
hides none inside it. A candidate git fails for is skipped silently. A
repository without linked worktrees is found (and remembered) but not
listed, measured or asked gh about.

The other folders (only with `worktree_folder` set): a directory `X`
directly in the worktree folder that is neither a worktree nor a source
checkout is `<repo name>` when a repository found has that base name or a
worktree or source checkout is directly in it — then each directory `Y`
in it that is neither is `{path: Y, repo: <X's name>}` — else `{path: X,
repo: ""}`. Files and names starting with `.` are ignored; non-git
folders outside the worktree folder are never listed.

`worktree.list` changes nothing on the host (it never prunes; `git
status` runs with `GIT_OPTIONAL_LOCKS=0`) except config.json's
`worktree_repos`: when the source checkouts found (sorted) differ from
it, the bridge writes them through the daemon's `config.set`, so a
repository whose source checkout is gone drops out of both. It answers
`worktree_folder` (canonical; absent when unset), `watch_folders`
(config.json's `worktree_watch`), `folders` (path order) and `repos` in
the order of their source checkout's path: `path` (canonical), `name`
(its base name), `default_branch` (origin/HEAD, else origin's main or
master, else — no origin — the local main or master; absent when
unknown), `github` (a remote's URL is on github.com) and `worktrees` in
git's order, the source checkout itself not among
them:

- `path` (canonical), `branch` (absent: detached), `head`.
- `missing`: its directory is gone (git's `prunable`). It is listed, not
  pruned.
- `locked`, `lock_reason` (`git worktree lock --reason`; absent when
  none). A task's worktree a killed `git worktree add` left half made
  (lock reason `initializing`, see `task.create`) is not `locked` here:
  its removal is the task's `task.remove`, which takes it.
- `task_id`: the task (not `in_place`) whose `worktree` it is.
- `sessions[]`: ids of the live sessions whose `cwd` is inside it, or of
  `task_id`'s task.
- `changes`: the number of `task.remove`'s dry-run `changes` lines (0
  when missing, and for a task's half-made worktree); `unpushed`: commits
  of `branch` on no remote.
- `merged`: git finds `head` merged into the task's `base` (a task's
  worktree) or the default branch, as `task.remove`'s `branch` stage
  does before deleting a branch, without fetching: squash and rebase
  merges included (a git before 2.38 sees merges only); false without
  either. Nothing is written to the repository. Before 0.19.0: `head` an
  ancestor of `refs/remotes/origin/<default branch>` (else
  `refs/heads/<default branch>`).
- `refusals[]` (since 0.19.0; absent: none): what `worktree.remove`'s dry
  run lists as `refusals` (see `task.remove`), all its kinds, so the
  app's select merged and clean leaves a refused worktree out.

`worktree.sizes` measures the source checkouts, the worktrees that are
not missing and the folders: `entries[]` in that order (repositories as
listed, each source checkout then its worktrees; then the folders),
`bytes` the disk usage — on Linux and macOS `st_blocks × 512`, a file
with several hard links counted once; on Windows the files' sizes —
following no symbolic link or junction (a shared directory's link counts
as itself), and not counting a directory below that is itself one of
them (a worktree in `.claude/worktrees/` of the source checkout is not
in the checkout's bytes); what cannot be read is skipped. `modified_at`
is the newest modification time in it (RFC 3339, UTC, whole seconds;
absent when nothing could be read). `total` adds the worktrees and the
folders, not the source checkouts. Up to 4 are measured at once.

`worktree.prs` asks gh, in the source checkout, `gh pr view <branch>
--json number,state,url,headRefOid` for every worktree with a branch of
a repository with `github` (a PR task's worktree by the task's number,
as `task.remove` asks: gh finds a fork's pull request by number only; up
to 4 at once; nothing for the others). A branch gh finds nothing for, or
gh missing or failing, is left out.
`merged` is `state` `MERGED` with `headRefOid` the worktree's `head`
(the rule `task.remove` deletes a branch by), so a squash-merged branch
with no later commit is merged.

`worktree.watch {add}` adds a watched folder (見るフォルダ): `~` expanded,
made canonical; not an existing directory is `bad_request`. `{remove}`
removes the same path. Exactly one of them. Either writes
`worktree_watch` through the daemon's `config.set` and answers
`{watch_folders}` as stored. Refused with `agent_refused` to a coding
agent's process tree (ADR 0004).

`worktree.remove {path}` looks `path` (`~` expanded, canonical) up in
the inventory: not in it is `not_found`; a source checkout is
`bad_request` (never removed). A locked worktree is refused (`refused`,
its dry run's `refusals` `locked`) — but a task's worktree a killed `git
worktree add` left half made, which is that task's `task.remove`;
another tool's half-made worktree may still be in the making and is
refused as locked. Before 0.19.0 a locked worktree was `bad_request`
(an app before 0.19.0 shows either as the host's message). Refused with
`agent_refused` to a coding agent's process tree, a dry run included.

- A task's worktree (`task_id`) is `task.remove {id, force,
  stop_sessions, dry_run}` as above: archive, the record forgotten
  (`task.removed`), its result.
- Another worktree: `dry_run` answers `refusals` (as `task.remove`'s),
  `changes` (at most 200, then `changes_truncated`), `unpushed` and
  `sessions` (live sessions inside it), as `task.remove`'s. Otherwise a
  refusal reason is `refused` whatever the flags, `changes` without
  `force` `not_clean` and live sessions without `stop_sessions` `busy`; the
  sessions are stopped as `task.remove` stops a task's (hangup, kill),
  one still live is `busy`; then `task.remove`'s stages 3 and 4 run
  without archive: the shared directories' links are unlinked, `git
  worktree remove [--force]` (a missing worktree goes too, alone, a
  missing task's likewise; a git before 2.18 falls back to `git worktree
  prune`), and the branch is deleted or kept and named in `kept_branch`
  by `task.remove`'s `branch` stage (the default branch as the base).
  Remote branches are never touched. A failure is `internal` with its
  one line. Since 0.19.0 these run in a detached session whose `cwd` is
  the source checkout, as a task's removal does: `<stagent> task
  remove-worktree [--force] [--folder <worktree folder>] --result <file>
  <repo> <worktree> [<branch>]`, which writes `{kept_branch?,
  removed_parent?, error?, refusals?}` to `<file>` as `stagent task
  remove` does (`refusals` answer `refused`). The removal goes on when
  the bridge goes, `removed_parent` (below) included.
- A folder: one with a source checkout or worktree anywhere in it is
  `bad_request` (it would go with it). `dry_run` answers `bytes`
  (measured as by `worktree.sizes`) and `entries[]`, its 5 largest
  entries `{name, bytes, dir}`. Otherwise it is deleted with everything
  in it (read-only files and directories made writable when the first
  try fails).

After a removal, when `path`'s parent is `<worktree_folder>/<repo name>`
(directly in the worktree folder) and empty but for a macOS `.DS_Store`,
it is removed too and named in `removed_parent`. For a worktree the
removal's session does this (`--folder`), so it is done when the bridge
went first; before 0.19.0 the bridge did, and a closed connection left
the empty folder behind.

#### Stopped agents (`stopped.resume`, `stopped.remove`)

(Since 0.21.0, #1583, capability `stopped_agents`, Linux and macOS.) A
stopped agent (止まった agent; `StoppedAgent` below) is a coding agent that
ran in a stagent session whose holder went away without the agent ending:
the host restarted (`reason: reboot`), or the holder vanished otherwise
(`reason: lost`). Its process is gone; only its conversation is left, which
`stopped.resume` continues — never on its own: the user decides (an agent
costs API usage).

The daemon keeps a record of the agent of every live session — not
ended, not a schedule run, an agent harness (not `other`) with a
`conversation_id` — with its harness, conversation, `cwd`, `title`,
`nickname` (since 0.29.0), `task_id` and `started_at`, updated with each
`session.updated`. It keeps
them in `state/agents.json` (`{boot_id, saved_at, running: [record],
stopped: [StoppedAgent]}`, mode 0600, written like `tasks.json` about a
second after a change and when the daemon stops) with the id of the host's
current boot (Linux `/proc/sys/kernel/random/boot_id`, macOS `sysctl
kern.bootsessionuuid`). An agent that leaves its session normally (the
session ended with `holder.ended`, whatever its exit code, or the agent
quit in a kept shell) keeps its record 30 s longer (`ended_at`): while the
host shuts down, holders may report their end just before the daemon
dies. A session whose holder went away without `holder.ended` (lost, after
the 3 s grace) makes its agent a stopped agent at once with `reason:
lost`, and `stopped.updated` goes out.

When the daemon starts it reads the file back. If it was written in
another boot, every record — an ended one still in the file included — is
a stopped agent with `reason: reboot`, and a stopped agent found `lost`
within 30 s of the file's last write (`saved_at`; its holder was killed as
the host shut down) becomes `reboot` too. In the same boot (or when either
boot id is unknown) an ended record is over, a running one whose holder
still answers stays running (the holder registers again, and gets its
conversation back without waiting for a hook), and any other is a stopped
agent with `reason: lost`. `found_at` is when the daemon found it.

A stopped agent stays listed (`watch`'s `stopped`, `stopped.updated`,
newest `found_at` first, then newest `started_at`) until it is resumed,
removed (`stopped.remove {id}` → `{}`, forwarded to the daemon,
idempotent), continued another way — a live session carries the same
`harness` and `conversation_id` — or 7 days after `found_at`. Nothing is
pushed when the daemon finds stopped agents.

`stopped.resume {id, cols, rows, env?}` runs on the spawn queue. It is
refused with `agent_refused` to a coding agent's process tree before
anything happens (ADR 0004), and answers `unsupported` on other OSes. The
bridge first claims the stopped agent for the session it is about to start
(daemon `stopped.claim`, local IPC): when a live session already carries
the conversation — or an earlier resume of it started one — nothing starts
and the answer is that session with `existed: true`; while another resume
of it has not got its session registered (60 s at most) it is `busy`; an
unknown `id` is `not_found`. Otherwise it starts a new detached session (a
kept shell) in the agent's `cwd` (`bad_request` when that is no longer a
directory), tied to its `task_id`, with the login shell's environment as
for `session.spawn` (the harness's command looked up in the tool
directories too; `env` entries override), running

```
["/bin/sh", "-c", "trap : INT; /usr/bin/env -- \"$@\"; exec \"$0\" -l", "<login shell>", <resume argv>...]
```

(since 0.32.0; before, the resume argv went into the script's text).
`<resume argv>` continues the conversation the way the app's resume does:
`claude --resume <id>`, `codex resume <id>`, `copilot --resume=<id>`, `omp
--resume <id>`, `pi --session <id>`, `qwen --resume <id>`, `opencode --standalone
--session <id>`, `grok --resume <id>`, `agy --conversation <id>` (the harness
registry's `Resume`); the
`conversation_id` must match `^[A-Za-z0-9][A-Za-z0-9._-]*$`
(`bad_request` otherwise). Each element reaches the program as one
argument: `/usr/bin/env` looks the program up on `PATH`, so no shell
function, alias or builtin takes its place, and nothing is read as shell
source. When the agent exits, the user is left in their login shell
(`SHELL` of that environment, `/bin/sh` when unset) in the same session:
it is a kept shell (see "Stopped shells"). `trap : INT` keeps the wrapper
going when a SIGINT reaches the process group (zsh's `-c` would otherwise
drop the rest). The answer is
`{session, existed: false}`; the stopped agent leaves the list
(`stopped.updated`) once the new session registers. The new session has
the stopped agent's `nickname` (since 0.29.0; in the answer too), see
"Nicknames". A failure to start releases the claim (`stopped.unclaim`).

#### Stopped shells (`stopped.restore`, OSC 7577, resume rules)

(Since 0.32.0, #2169, capability `stopped_agents`, Linux and macOS.) A
kept shell (保持シェル) is a session whose command is the user's login
shell — `<shell> -l` or the shell alone, for a shell named `ash`, `bash`,
`csh`, `dash`, `elvish`, `fish`, `ksh`, `mksh`, `nu`, `oksh`, `pdksh`,
`sh`, `tcsh`, `xonsh`, `yash` or `zsh` (`session.spawn {shell: true}`, a
task opened as a terminal) — or the form above, a program followed by
the login shell (a resumed stopped agent, a restored stopped shell).
Schedule runs are not. After the host restarts, each kept shell is a
stopped shell (止まったシェル; `StoppedShell` below), which
`stopped.restore` brings back in its last directory, with its nickname
and, when the resume rules trust it, the program that ran in it.

**What a kept shell records.** Its holder (not as root) gives the shell
a fresh random token in `OSC7577_TOKEN` (32 characters of
`[A-Za-z0-9_-]`; a token in the holder's own environment is never passed
on, and no other session gets one) and reads the program resume reports
of the Program Resume Protocol
(<https://www.superlogical.com/rex/docs/build/program-resume>) in the
shell's output: `ESC ] 7577 ; pid=<pid>:time=<unix s>:argv=<base64>,…:cwd=<base64>?:mac=<sha256 hex>
ST`, or `clear=1` in place of `argv`. A report whose `mac` (SHA-256 of
the body before `:mac=`, `:` and the token) or `time` (60 s either way of
the host clock; not earlier than the last report accepted for the same
`pid`) fails is ignored; one that does not parse strictly, is longer
than 4096 bytes (the whole sequence) or has more than 128 `argv`
elements, or `need`s a key other than `pid`, `time`, `mac`, `argv`, `cwd`,
`clear`, `need`, is rejected: the record of its `pid` goes. An accepted
report counts only from a process of this shell: it must run, as the
same user, on the same terminal, and descend from the shell; otherwise
it is refused like a rejected one. Its record keeps the reported `argv`
and `cwd` (or the process's directory), the process's name, start time
and command line as the OS shows it, whether that process is not the
program `argv` starts (`program_differs`: its command line names the
program's base name in none of its first three elements, so `node
/opt/homebrew/bin/claude` is `claude`), and whether a program other
than a shell or the program itself runs between it and the shell
(`wrapped`, a sandbox). The holder also records the program found in
front of the shell for two looks in a row (it looks every 2 s; the
foreground process group's leader, by its command line and directory),
for the `detect` rules below, and after input reads the shell's own
directory again (Linux `/proc`, macOS `lsof`; OSC 7 is not used: no
token protects it). A record whose process exits, or whose pid another
process took, is marked ended. The holder sends all of it to the daemon
(`holder.resume`, local IPC) at each change and after registering.

The daemon keeps a record of every live kept shell — its login shell,
last directory, `nickname`, `task_id`, `started_at` and program records —
in `state/agents.json` (`shells`, `stopped_shells`), with the agents. A
program record that ended counts 4 s longer (it may go down with the
host just before its shell). A kept shell hung up by the app (closing
the tab) goes at once; one that ends otherwise keeps its record 30 s,
as an agent's does. When the daemon starts after a reboot every record
is a stopped shell with `reason: reboot`; in the same boot a kept shell
whose holder went away is one with `reason: lost`. A session whose agent
became a stopped agent is listed as that stopped agent only (resuming it
gives the kept shell back). Stopped shells are listed (`watch`'s
`stopped_shells`, `stopped.updated`'s `shells`, newest `found_at` first,
then newest `started_at`) until restored, removed (`stopped.remove`) or 7
days after `found_at`.

**Resume rules** (`config.json` `resume.trust`, after Rex's resume rules,
<https://www.superlogical.com/rex/docs/customize/resume-rules>) decide
whether a program comes back; a report is never taken on trust. A rule
has a `command` (its first element the program's name — matching that
name only — or full path, or a list of them; each later one a word, a
list of words, or a matcher `{"match": "uuid"|"id"|"name"|"any",
"prefix"?}` or `{"under": "<dir>"}`: an absolute path strictly inside the
directory, never with `..`, checked again with symbolic links followed
right before a restore), optional `flags` (`{"<flag>": "keep"|"drop"|"refuse"|false
| {"action", "values": "none"|1|"optional"|"many"}}`), `dir` (one
directory or a list; the program's directory must be one of them or
below), `except` (subcommands, the first plain argument, that mean there
is nothing to bring back; needs `flags`) and `detect` (true: the rule
also brings back a program that never reports, found in front of the
shell by its command line; `{"match": "any"}` works only there). `~`
stands for the home directory in `dir` and `under`. A reported command
matches the rule whose `command` it starts with; a rule without `flags`
trusts exactly its command (more is `flags_differ`), one with `flags`
reads the program's own command line: a flag it does not list or
refuses keeps the program from coming back (`flag_not_listed`), values
that do not fit are `flag_value`, the flags it keeps come back after the
rule's command, the others, any plain argument and everything after `--`
do not. A detected command line must be the rule's command word for word
with only listed flags around it (`extra_argument` otherwise) and comes
back under the rule's name for the program. The built-in rules are
`claude` (`claude --resume <uuid>`; it keeps the flags that shape a
session such as `--model`, `--permission-mode`, `--add-dir`, drops those
that pick a session or start a task such as `--continue`, `--resume`,
`--worktree` — and `--dangerously-skip-permissions` and
`--allow-dangerously-skip-permissions`, so the session comes back with
its permission checks; any other flag, `--print` for one, and the
subcommands `mcp`, `ultrareview`, `attach`, `agents`, `auth`, `doctor`,
`install`, `plugin`, `setup-token`, `update` keep it from coming back)
and `pi` (`pi --session <uuid>`, no flags). `resume.defaults: false`
leaves them out; `resume.trust.<name>: false` removes one; an entry
without `command` changes the built-in rule of its name (`dir`,
`except`, and `flags` flag by flag: `{"claude": {"flags":
{"--dangerously-skip-permissions": "keep"}}}` brings it back); one with
`command` is a whole rule. `config.set` refuses a rule with a mistake
(`bad_request` naming it); one found in `config.json` is left out with a
warning in the daemon's log. The reasons a program is not trusted:
`no_rule`, `dir_not_allowed`, `flag_not_listed`, `flag_value`,
`word_excepted`, `extra_argument`, `flags_differ`, `program_differs`,
`wrapped`, `launch_unreadable`. A reported program wins over a detected
one; a detected one no `detect` rule names is not listed.

`stopped.restore {id, cols, rows, env?, shell_only?}` runs on the spawn
queue, refused with `agent_refused` to a coding agent's process tree and
`unsupported` off Linux and macOS. The daemon claims the stopped shell as
for `stopped.resume` (`busy`, `not_found`; a session an earlier claim
started is answered with `existed: true`) and decides what to start: the
program runs when the rules in force trust it, it was not tried before,
`shell_only` is not set and the directory its report named (if any)
still exists — and is then marked tried and saved before anything
starts, so that no record is tried twice, even after a crash. The new
detached session starts in the program's directory (or else the shell's,
or the home directory when that is gone), tied to its `task_id`, with
the login shell's environment as for `session.spawn`, running
`[<login shell>, "-l"]` or the form above with the program's command. It
has the stopped shell's `nickname` and muting; the stopped shell leaves the list
once the session registers. A failure to start releases the claim.

**Restoring by itself.** `resume.auto` (default false) has the daemon
restore the stopped shells a reboot left, as `stopped.restore` would, as
soon as it starts again (the login service starts it at login; without
it, when an app connects). Stopped agents are never resumed by
themselves (an agent costs API usage).

#### Relay (`relay.*`)

(Since 0.26.0, #1930, capability `relay`, every OS.) A relay (リレー) hands
a conversation's content and its working tree to a new conversation of
another agent — another harness, model or host, any of them — which goes
on from there (ssh-term ADR 0004 and 0005). The conversation it came from
is the relay source (リレー元), the new one the relay target (リレー先);
the source conversation stays as it is. Only the user starts a relay,
from the app; no agent and nothing automatic does.

The source host's stagent builds a package: the relay document
(リレーの文書, a harness-neutral Markdown file of the conversation; never
`wire.Message`, which drops tool output), its images, the source agent's
hand-off memo when asked for, and the working tree — a git bundle of the
commits no remote has, the uncommitted changes and the untracked files.
The client reads the package from the source's bridge in chunks and writes
it to the target's bridge; hosts never talk to each other, nothing is
pushed to a remote and SFTP is not used. The target's stagent unpacks it,
prepares the place to work (a new task, see "Tasks"), starts the agent
with a short fixed instruction pointing at the document, and keeps the
document. A relay within one host carries no bytes at all.

The client offers a host as a relay source or target only when its
`hello` announces `relay`; a stagent before 0.26.0 answers every `relay.*`
method `unknown_method`. The harnesses it offers on the target are those
`stagent doctor --json` reports there with `found` (see "Installer CLI");
the model is free text (the app's candidates come from its price table).

| method | host | params | result |
|---|---|---|---|
| `relay.prepare` | source | `{session_id? \| harness+conversation_id?, target: "same_host"\|"other_host", source_agent: "keep"\|"end", source_host: {host_id?, label}, memo?, memo_timeout_ms?, instruction?, lang?}` | `{relay_id, size?, sha256?, source, parts, memo}`, with `relay.progress` while it runs |
| `relay.read` | source | `{relay_id, offset, max_bytes?}` | `{data, eof?}` |
| `relay.receive` | target | `{relay_id, size, sha256}` | `{received}` |
| `relay.write` | target | `{relay_id, offset, data}` | `{received}` |
| `relay.start` | target | `{relay_id, harness, model?, repo?, clone?: {dir?}, name?, branch?, cwd?, target_host: {host_id?, label}, cols, rows, env?{}}` | `{task?, session, document, cloned?}`, with `relay.progress` while it runs |
| `relay.abort` | target | `{relay_id}` | `{}` |
| `relay.discard` | either | `{relay_id}` | `{}` |
| `relay.record` | either (daemon) | `{relay_id, role: "source"\|"target", local: {harness, conversation_id?, session_id?}, peer: {host: {host_id?, label}, harness, conversation_id?, session_id?}}` | `{}` |

All of them are refused with `agent_refused` to a coding agent's process
tree before anything happens (ADR 0004): they read other sessions'
conversations, type into a session (the memo) and make tasks. The bridge
serves them itself, on a queue of its own (`relay`), except
`relay.discard`, served at once, and `relay.record`, forwarded to the
daemon. `relay_id` is 32 lowercase hex chars, made by `relay.prepare` and
the same on both hosts (`bad_request` for any other form).

##### Order of calls

S is the source host's bridge, T the target host's; for a relay within
one host they are the same connection.

To another host:

```
S  relay.prepare {session_id, target: other_host, source_agent, source_host, memo?, instruction?, lang}
S  → relay.progress transcript, memo, bundle, diff, untracked, pack
S  ← {relay_id, size, sha256, source, parts, memo}
T  relay.receive {relay_id, size, sha256}            ← {received: r}
   repeat until eof:
S    relay.read {relay_id, offset: r, max_bytes}     ← {data, eof}
T    relay.write {relay_id, offset: r, data}         ← {received: r'}
T  relay.start {relay_id, harness, model?, target_host, cols, rows}
T  → relay.progress unpack, repo, task
T  ← {task, session, document}
T  task.updated (T's watch) … until the task is ready (its agent started) or failed
S  relay.record {relay_id, role: source, local: source conversation, peer: target session}
S  session.signal {id: source session, signal: hangup}      (source_agent end only)
S  relay.discard {relay_id};  T  relay.discard {relay_id}
   later, T session.updated carries the target's conversation_id:
S  relay.record {relay_id, role: source, …, peer.conversation_id}
```

Within one host:

```
S  relay.prepare {session_id, target: same_host, source_agent, source_host, memo?, instruction?, lang}
S  ← {relay_id, source, parts, memo}                  (no size, no sha256)
S  relay.start {relay_id, harness, model?, target_host, cols, rows}
S  ← {task?, session, document}                       (no task when source_agent is end)
S  task.updated … until ready                          (with a task)
S  session.signal {id: source session, signal: hangup}      (source_agent end only)
S  relay.discard {relay_id}
```

`relay.start` records both ends of the trace itself within one host.

When the target has no checkout of the repository:

```
T  relay.start {relay_id, harness, …}   ← error repo_missing "repo: no checkout of <remote_url> on this host"
   the client asks the user whether to clone source.remote_url there
T  relay.start {relay_id, harness, …, clone: {}}
T  → relay.progress repo, clone, task
T  ← {task, session, document, cloned}
```

When something fails:

```
S  relay.prepare … ← error "<stage>: <message>", data {relay_id}
   the client shows the stage and the message, sends S relay.discard {relay_id}; "もう一度" prepares again

   the connection to S or T drops while carrying the package:
T  relay.receive {relay_id, size, sha256} ← {received: r}; reading and writing go on from r

T  relay.start … ← error "<stage>: <message>"
   or T task.updated {relay_id, state: failed, stage, error}
T  relay.abort {relay_id}        the task, its worktree, branch and session and the document go
   the client shows the stage and the message; "もう一度" sends T relay.start again
   (the received package is kept until relay.discard; when it is gone,
   relay.start answers not_found "unpack: …" and the client carries it again)
   giving up: S relay.discard, T relay.discard
```

The client ends the source agent (`source_agent: end`) only once the
target is up: the target's task is `ready` (its agent was started), or,
without a task, `relay.start` answered. It ends it the way it ends any
session, `session.signal {id, signal: hangup}` to the source's bridge; a
relay has no method of its own for it. When the source agent is working,
the client asks the user first. Ending it never touches the target.

Errors of `relay.prepare` and `relay.start` (and a `relay.receive`,
`relay.write` past the package) carry the stage they failed at: the
message is `<stage>: <host's error>`, `<stage>` one of `transcript`,
`memo`, `bundle`, `diff`, `untracked`, `pack` (source), `receive`,
`unpack`, `repo`, `clone`, `task`, `spawn` (target). Parameter errors found
before any stage starts have no prefix. A target task's own stages are
`Task.stage` with `Task.error` (`fetch`, `branch`, `worktree`, `relay`,
`copy`, `setup`, `agent`; see below). The client shows the stage's name
and the message as they are.

`relay.progress {relay_id, stage, done?, total?}` goes out on the
connection that sent `relay.prepare` or `relay.start` whenever one of its
stages begins, and while `pack`, `unpack` and `untracked` run (bytes) and
`memo` waits (ms waited of the limit), at most every 500 ms.

##### Building the package (`relay.prepare`)

The conversation is that of the session `session_id` (one the daemon
lists, live or ended, with a `conversation_id` and an agent harness;
`not_found` for an unknown session, `bad_request` without them), else
`harness`'s `conversation_id` (found as for `transcript.get`;
`not_found`). `target` and `source_agent` must be one of their values,
`source_host.label` 1–100 characters, `instruction` 64 KiB at most and
`memo_timeout_ms` 0 (the default, 300,000) to 900,000 (`bad_request`
otherwise). `lang` is the document's language: `ja` or `en`, anything else
(or none) `en`. The stages, in order:

1. `transcript`: the conversation's transcript is read from its start up
   to its size now — the conversation as it stood when the user pressed
   relay, a turn in progress included. The session's `state` (and its
   question and pending approvals) is taken at the same moment. The
   document (see below) is written from what was read once the memo and
   the working tree's parts are known, before `pack`.
2. `memo` (with `memo` only): see "Hand-off memo".
3. `bundle` (`other_host` only): `git bundle create <file> <branch or
   HEAD> --not --remotes` in the worktree `cwd` is in. Nothing unpushed
   (git refuses an empty bundle): no bundle.
4. `diff`: `git diff --binary --cached` (staged) and `git diff --binary`
   (unstaged), each a patch, absent when empty (`--no-ext-diff
   --no-color --ignore-submodules=all`; `-c core.quotepath=off`).
5. `untracked`: every file `git ls-files --others --exclude-standard -z`
   lists in that worktree (the whole worktree, not only under `cwd`; the
   gitignored ones come to the target as files to copy do, see "Files to
   copy"): regular files with their executable bit, symbolic links as
   links. Sockets, FIFOs and untracked nested git checkouts are skipped and
   the document names them.
6. `pack` (`other_host` only): everything is written to one gzip tar file,
   the package.

A `cwd` in no git checkout has no `bundle`, `diff` and `untracked`; nor
does a relay within one host with `source_agent: end`, which goes on in
the source's own place. Within one host the commits are already in the
repository the target works from, so there is no `bundle` and no `pack`:
the parts stay files.

The package may not pass 512 MiB (images and the bundle included):
`too_large` "<stage>: …", naming the bundle's size and the five largest
untracked files, so the user can commit, ignore or remove them. Any git
failure fails its stage with git's message. stagent runs git with the
login shell's environment, as for `session.spawn`, under the time limits
of "Creating a task" (180 s for `git bundle create`, 30 s for each of the
others, scaled by `STAGENT_GIT_TIMEOUT_SCALE`).

The result: `relay_id`; `size` and `sha256` (hex) of the package file
(`other_host` only); `source`, the manifest's `RelaySource`: `{host,
harness, conversation_id, session_id?, title?, state?, cwd, repo?,
cwd_rel?, remote?, remote_url?, branch?, head?, base?, task_id?, target,
source_agent, prepared_at}` — `repo` the source checkout (元のチェックアウト:
the repository's main working tree, the first of `git worktree list`),
`cwd_rel` `cwd` relative to the root of its worktree (`/` separated, empty
at the root), `remote` the remote `remote_url` is (the branch's upstream
remote, else `origin`, else the first; absent without one), `branch`
absent on a detached HEAD, `head` HEAD's commit, `base` the newest commit
of HEAD's history a remote-tracking ref has (`head` when nothing is
unpushed, absent when no remote has any of it); `parts` `{document_bytes,
messages, images, image_bytes, bundle_commits, bundle_bytes, patch_bytes,
untracked_files, untracked_bytes}`; `memo` `{status?:
"included"|"timeout"|"skipped", reason?: "not_live"|"busy"}` (no `status`
when no memo was asked for).

An error of `relay.prepare` once its relay id was made (every error but
the parameter errors found before it, an `agent_refused` and a daemon
that cannot be reached) carries that id as the error's `data`, `{relay_id}`
(since 0.26.0), for the client's `relay.discard`.

`relay.discard` of a relay whose `relay.prepare` still runs cancels it;
that `relay.prepare` answers `not_found` "<stage>: discarded".

##### Hand-off memo

With `memo: true` stagent asks the source agent for a hand-off memo
(引き継ぎのメモ) after reading the conversation. It asks only when the
conversation's session is live (else `skipped`, `not_live`) and at rest:
`state` `idle`, or `waiting_input` without a `question` (else `skipped`,
`busy`: working, an approval or a question waits). It sends the session
`session.input {paste: <request>, submit: true}` (`menu_open` is `busy`
too), the request being a fixed text in `lang`:

- `ja`: `この会話の作業を、これから別の agent が引き継ぎます。引き継ぎのメモを、この返事の本文として書いてください。目的、終わったこと、残っていること、気をつけること、次の一手を入れてください。ファイルは作らず、何も変えないでください。`
- `en`: `Another agent is about to take over the work of this conversation. Write a hand-off memo as the text of this reply: the goal, what is done, what is left, what to watch out for, and the next step. Do not create or change any file.`

and waits until the session has gone `working` and come back to rest
(as above), at most `memo_timeout_ms` (default 300,000, at most
900,000); a reply too quick for `working` to be seen counts once the
session is at rest with the reply's rows in the transcript. The memo is the text of every assistant row the transcript
gained after the request's row, joined by blank lines: `status:
included`, written to `memo.md` and to the document's memo section. Past
the limit nothing is included (`status: timeout`; the document says a
memo was asked for and did not come in time) and the agent is left to
finish its reply. The memo is the agent's reply, not a file, so that
agents whose sandbox lets them write only inside their working tree can
give one too. The request and the reply stay in the source conversation;
being after the point the conversation was read, they are not in the
document's full text.

##### The relay document

`relay.md`, UTF-8 Markdown, in `lang` (the Japanese headings are shown;
`en` has `Relay document`, `First instruction`, `Summary`, `First
request`, `Last turns`, `Touched files`, `Working tree`, `Hand-off memo`,
`Conversation`, `Not answered`):

1. `# リレーの文書`, then one paragraph telling the reading agent that it
   continues a conversation another agent had (harness and host named),
   that the working tree has been brought here (or that it works in the
   source's own place), and that the summary comes first and the whole
   conversation after it.
2. `## 最初の指示`: `instruction`, else the default — `ja`
   `リレーの文書を読んで続けて`, `en` `Read the relay document and
   continue.` The user's instruction lives here, never on the agent's
   command line.
3. `## まとめ`: the source — harness, host `label`, conversation id,
   title, prepared time (RFC 3339 with the host's offset) and, when its
   state was `working`, that it was working then and its last turn may be
   cut off; then:
   - `### 最初の依頼`: the conversation's first user message, verbatim.
   - `### 最後のやり取り`: the last 3 turns (a turn: a user message and
     everything up to the next one), user and assistant text verbatim,
     each tool call as one line (its name and a one-line summary of its
     input).
   - `### 触ったファイル`: the paths the conversation's file-changing
     tool calls named (Edit, Write, MultiEdit, NotebookEdit, apply_patch
     and each harness's like), in the order first touched, relative to
     the worktree's root when inside it.
   - `### 作業ツリーの状態`: `cwd`, `repo`, `cwd_rel`, `remote_url`,
     `branch`, `head`, `base`, the bundle's commits (`git log --oneline
     base..head`, 50 at most), `git status --porcelain=v1` (200 lines at
     most), what was carried (patches, untracked files) and what was not
     (skipped untracked entries, submodules' state, Git LFS objects).
4. `## 引き継ぎのメモ` (a memo asked for): the memo, or that it did not
   come in time. Its Markdown headings go two levels down (`#` → `###`,
   at most `######`; setext ones made ATX) so that they stay below the
   section; fenced and indented code is left as it is. `memo.md` keeps
   the memo as written.
5. `## 会話の全文`: every message of the conversation in order, each
   under `### <n> · <user|assistant|tool|system> · <time>` (`tool` rows
   with the tool's name): user and assistant text verbatim and whole;
   a tool call's input and its output each in a fenced block (a fence
   longer than any run of backticks inside), each cut to 8 KiB — its first
   6 KiB and its last 2 KiB, at UTF-8 boundaries, with `[… <n> bytes cut
   …]` between. Thinking (reasoning) is left out, and so are sub-agents'
   transcripts and what the harness records that is no message (the same
   rows `transcript.get` leaves out). Images become files beside the
   document, `images/<nnnn>.<png|jpg|gif|webp>` in order, linked
   relatively (`![image 3](images/0003.png)`); one over 20 MiB, or one
   the transcript only names by a path stagent cannot read, is named, not
   carried.
6. `## 答えていない承認・質問` (only when there are any): the approvals
   pending at that moment (`tool_name`, `summary`) and the question the
   agent waited on (`Session.question`, or a question row with no answer
   at the transcript's end), with its options.

Nothing that looks like a secret is masked (ADR 0004 of ssh-term: masking
would leave leaks while looking safe); the document is readable by its
owner only.

##### Package and files

The package (`other_host`) is a gzip tar; its members, every one a
regular file or (under `tree/untracked/`) a symbolic link:

| member | |
|---|---|
| `manifest.json` | `{version: 1, relay_id, source, parts, memo}` |
| `relay.md` | the document |
| `images/<nnnn>.<ext>` | its images |
| `memo.md` | the memo (`memo.status: included`) |
| `tree/repo.bundle` | the bundle (anything unpushed) |
| `tree/staged.patch`, `tree/unstaged.patch` | the patches (when not empty) |
| `tree/untracked/<path>` | the untracked files, `/` separated |

Files on the hosts, under `<root>/state` (`<root>` is `~/.ssh-term/agent`,
`STAGENT_HOME`'s when set):

| host | path | what | kept until |
|---|---|---|---|
| source | `relay-out/<relay_id>/` | the package (`package.tar.gz`), or within one host its parts as files | `relay.discard`, or 7 days after `relay.prepare` |
| target | `relay/<relay_id>/package.tar.gz` | the received package | `relay.discard`, or 7 days after its last `relay.write` |
| target | `relay/<relay_id>/tree/` | the unpacked working tree parts | `relay.discard`, or 7 days after `relay.start` |
| target | `relay/<relay_id>/relay.md`, `images/`, `memo.md` | the document | never removed by stagent (`relay.abort` of a relay that failed; `uninstall --level purge`) |

Within one host the target's `relay/<relay_id>/` gets the document (a copy
of the parts in `relay-out/<relay_id>/`) and takes the working tree parts
from `relay-out/<relay_id>/`. The bridge removes what has passed its time
whenever it serves a relay method. Directories are made with mode 0700
and files with 0600 on Linux and macOS, whatever the umask; on Windows
they get the ACL they inherit from `<home>\.ssh-term\agent\state` (the
user, SYSTEM and Administrators) and stagent sets none, as for
`config.json`.

##### Reading and writing the package

`relay.read {relay_id, offset, max_bytes?}` answers `data`, the package's
bytes from `offset` (`max_bytes` default 1 MiB, at most 4 MiB, base64 on
the wire), and `eof: true` with the last ones. `not_found` for a relay
with no package here (never prepared, discarded, a same-host one),
`bad_request` for an `offset` past its size.

`relay.receive {relay_id, size, sha256}` makes `relay/<relay_id>/` for a
package of `size` bytes (at most 512 MiB, `too_large` "receive: …"
otherwise) and answers `received`, how many of its bytes are already
here: 0 for a new one; for one already being received with the same
`size` and `sha256`, what was written, so a dropped connection goes on
from there. One with another `size` or `sha256` starts again from 0; one
already started (`relay.start`) is `busy`.
`relay.write {relay_id, offset, data}` appends `data` (at most 4 MiB) and
answers `received`; `offset` must be `received` so far and the bytes may
not pass `size` (`bad_request` "receive: …", stating `received`), and
`not_found` without a `relay.receive`. The SHA-256 is checked by
`relay.start`.

##### Starting the target (`relay.start`)

`relay.start` runs on the `relay` queue (its session starts through the
spawn queue, as `task.create`'s) and answers once the agent's session is
started; a task's preparation goes on in that session, followed through
`task.updated` as for `task.create`. Parameters: `harness` an agent
harness of the registry (not `other`), `model` (see below),
`target_host.label` 1–100 characters (`bad_request` otherwise). A relay
already started — its task or, without a task, its session still there —
is `busy` (`relay.abort` first). Stages:

1. `unpack`: the package's SHA-256 and size are checked (`relay.receive`d
   fully, else `bad_request` "unpack: <n> of the package's <size> bytes
   received"; `bad_request` "unpack: sha256 mismatch") and it is unpacked into
   `relay/<relay_id>/`: a member outside the table above, an absolute
   path or one with a `..` component, or a `manifest.json` `version`
   other than 1 fails it. Within one host the parts are taken from
   `relay-out/<relay_id>/` (`not_found` "unpack: …" when gone).
2. `repo` / `clone`: the place to work, below.
3. `task` (or `spawn`): the task is registered and its prepared session
   started (or, with no task, the agent's session).

The place to work:

| relay | source in a git checkout | the agent works in |
|---|---|---|
| within one host, `source_agent: end` | either | the source's `cwd`, tied to its `task_id`; no task, nothing applied |
| within one host, `source_agent: keep` | yes | a new task of the source's `repo`, on a new branch at `head`, with the changes and untracked files applied |
| within one host, `source_agent: keep` | no | the source's `cwd` (no worktree can be made; the document says the source agent may still be at work there) |
| to another host | yes | a new task of the target's checkout of the repository, as within one host |
| to another host | no | `cwd` (home when empty); no task |

The target's checkout (another host): `repo` when given (made canonical;
`bad_request` "repo: …" when it is no git checkout; its remotes are not
checked). Else the source checkouts the host knows — those of its tasks,
`config.json`'s `worktree_repos` and the checkouts in the watch folders,
as `worktree.list` finds them — whose remote (any of `git remote -v`'s
fetch URLs) is `remote_url`, compared normalized: scheme, user and a
trailing `.git` or `/` dropped, the host lower-cased, scp-like
`host:path` read as `host/path`, so `git@github.com:o/r.git`,
`ssh://git@github.com/o/r` and `https://github.com/o/r` are the same. The
checkout of the newest task wins, then path order. None: `repo_missing`
"repo: no checkout of <remote_url> on this host", with nothing made. The
client asks the user and sends `relay.start` again with `clone`. A package
with no `remote_url` (no remote at the source) cannot go to another host
into a git checkout: `repo_missing` too, unless `repo` is given.

`clone: {dir?}` clones `remote_url` first (`git clone <remote_url>
<dir>`, with `GIT_TERMINAL_PROMPT=0` and `GCM_INTERACTIVE=never` so a
credential prompt nobody sees fails rather than hangs; 600 s, scaled by
`STAGENT_GIT_TIMEOUT_SCALE`). `dir` must be absolute and not exist or be
empty (`bad_request`); without it the clone goes to the first watch folder
(else the home directory) as the URL's last path segment without `.git`,
`-2`, `-3`… added while that exists. A failure is `clone: <git's
message>` and removes what it made. The clone is added to
`worktree_repos`, answered as `cloned`, and stays a source checkout of the
host: `relay.abort` keeps it, so trying again does not clone again.

The new task is a named task (see "Creating a task") with `relay_id` set
and the base its checkout's default branch:

- Branch: `branch` when given (it must not exist as a local branch,
  `bad_request`). Else the source's `branch` when the checkout has no local
  branch of that name (another host, usually), else `<branch>-relay`,
  `<branch>-relay-2`, … the first free; on a detached HEAD
  `relay-<first 8 of relay_id>`.
- Name: `name` when given (`bad_request` when invalid or taken, as
  `task.preview`'s `name_problem` tells), else the branch with each `/`
  made `-`, cut to 64 characters and made valid, with `-2`, `-3`… added
  while it is taken.
- Place: as a named task's, `<worktree_folder>/<checkout name>/<name>`; a
  relay's task does not need `worktree_folder`: without it the place is
  `<parent of repo>/<checkout name>-<name>`.

Its prepared session runs `<stagent> task run --relay <relay_id> <task
id> -- <agent argv>`, whose stages are those of "Creating a task" with
one more:

- `fetch` (another host): `git fetch <remote>` of the remote whose URL
  matched (the commits the bundle builds on); failing is only a line.
- `branch`: from the bundle (`git bundle verify`, then `git fetch
  <bundle> <its ref>:refs/stagent-relay/<relay_id>`, a ref removed once
  the branch is made) or, without one, from the commits the checkout has:
  `git branch --no-track <branch> <head>`. A `head` or a commit the
  bundle builds on that the checkout still lacks fails it, naming them.
- `worktree`: as for any named task.
- `relay` (new): in the worktree, `git apply --index --binary` of the
  staged patch and `git apply --binary` of the unstaged one (each tried
  again once with `--3way`), then the untracked files written; a file
  already there fails it, naming it. A symbolic link that cannot be made
  (Windows without the privilege) is written as a file holding its
  target. On a source that cannot make links the untracked links are
  skipped and the document names them.
- `copy`, `setup` (the setup approval included), `agent`: as for any
  named task. The agent starts in `cwd_rel` of the worktree (its root
  when that is gone).

A failed stage fails the task as usual (`Task.stage`, `Task.error`).

The agent's argv is `[<command>, <model args>…, <instruction args>…]`:

| harness | command | model args | instruction args |
|---|---|---|---|
| `claude` | `claude` | `--model <model>` | `<text>` |
| `codex` | `codex` | `--model <model>` | `<text>` |
| `omp` | `omp` | `--model=<model>` | `<text>` |
| `pi` | `pi` | `--model <model>` | `<text>` |
| `copilot` | `copilot` | `--model <model>` | `-i <text>` |
| `qwen` | `qwen` | `--model <model>` | `-i <text>` |
| `opencode` | `opencode` | `--model <model>` (`provider/model`) | `--prompt <text>` |
| `grok` | `grok` | `--model <model>` | `<text>` |
| `antigravity` | `agy` | `--model <model>` | `-i <text>` |

Every harness takes a model; no model, no model args (the harness's
default). `model` is 1–200 characters of `A-Z a-z 0-9 . _ : / @ + [ ] -`
not starting with `-` (`bad_request` otherwise), which keeps it one
argument on every OS, `cmd.exe`'s `"` and `%` included. The instruction
args take the place of the app's first prompt (`promptArgs`) and run the
terminal UI, never a one-shot run. `<text>` is fixed, ASCII and short —
the user's instruction is in the document, out of reach of argument
length limits and Windows' quoting:

`Read the relay document at <document> and continue the work.`

On Windows, when `<document>` holds a `%` (the user's profile path),
`<text>` is `Read the relay document named by the environment variable
STAGENT_RELAY_DOCUMENT and continue the work.` instead. The session's
environment has `STAGENT_RELAY_DOCUMENT` (the document's absolute path)
and `STAGENT_RELAY_ID` besides `env` and the login shell's (as for
`session.spawn`). With no task the session is a detached session running
the argv itself (`spawn`), in its place.

The result: `task` (absent with no task), `session` (the task's prepared
session, or the agent's), `document` (the absolute path of `relay.md`)
and `cloned`.

##### Undoing a failed start (`relay.abort`)

`relay.abort {relay_id}` undoes what `relay.start` made for the relay on
this host: its sessions are hung up, its task removed as `task.remove`
with `force`, `stop_sessions` and `skip_archive` would, the branch the
relay made deleted (merged or not: the source still has all of it),
`relay/<relay_id>/` removed but for `package.tar.gz`, and the trace this
daemon recorded for it forgotten (the bridge's `relay.forget {relay_id}`
to the daemon: bridge only, never forwarded from the app, refused to a
coding agent's process tree). A clone stays. Once the relay's agent
runs — its task is `ready`, or, with no task, its session is live — it
is `refused`: that is a relay that worked, and its task is removed as
any task. A relay with nothing started answers `{}`, as does an unknown
one. On the source host there is nothing to undo; `relay.discard` is all.

`relay.discard {relay_id}` removes what the relay left on this host but
a started relay's document: `relay-out/<relay_id>/` and, on the target,
`package.tar.gz` and `tree/` — the whole `relay/<relay_id>/` of a relay
never started. Idempotent.

##### Trace (`relay.record`, `relay`)

Each host's daemon keeps the trace (跡) of the relays its conversations
took part in, one step each way, in `state/relays.json` (`{links:
[{relay_id, role, at, local: {harness, conversation_id?, session_id?},
peer: {host: {host_id?, label}, harness, conversation_id?,
session_id?}}]}`, mode 0600, written by the daemon only, the newest 1,000
kept). `role` is what the local conversation is: `source` (it was relayed
to `peer`) or `target` (it was relayed from `peer`).

`relay.record {relay_id, role, local, peer}` adds one; recording the same
`relay_id` and `role` again fills in what was empty. A conversation keeps
one link per role: a newer `source` link of the same conversation (relayed
again) replaces the older. `local` is found by `session_id` and by
`harness` + `conversation_id`; when a session recorded by its id gets its
`conversation_id` (from its hooks), the daemon fills it in itself — in
the links whose `local` it is and, for a relay within one host (the
target end recorded here with that session), in the `peer` of the
relay's `source` link too. Each
live session it touches goes out as `session.updated`. `bad_request`
for a bad `relay_id` or `role`, an empty `harness` or `peer.host.label`.

Who records: `relay.start` records the target end on the target's daemon
(`local`: its session, `peer`: the manifest's source with its `host`).
For another host the client records the source end on the source's
daemon once the target is up (`local`: the source conversation, `peer`:
`target_host`, the harness and the target session), and again when the
target session's `conversation_id` shows (`session.updated` from the
target): the target harness picks it, so only the client can tell the
source. Within one host `relay.start` records both ends, and the daemon
fills in the target's `conversation_id` on both once the target session
gets it (no second `relay.record`). On another host the target end's is
filled in by its daemon the same way; the source host's still comes from
the client's `relay.record`.

`Session.relay` and `Conversation.relay` (`conversations.list`) carry the
trace of their conversation, `{source?, target?}`, each a `RelayLink`
`{relay_id, at, host: {host_id?, label}, harness, conversation_id?,
session_id?}` naming the conversation at the other end: `source` the one
it was relayed from (shown as `リレー元: claude · mac の会話`), `target`
the one it was last relayed to. The client opens it by `host_id` (the
saved connection it last used for that host) and `harness` +
`conversation_id` (`transcript.get`), or `session_id` while that
conversation id is still unknown.

#### Privacy permissions (`privacy.status`)

`privacy.status` (since 0.34.0, #2316) tells which macOS privacy permissions (TCC) the
processes stagent starts on this Mac have, so that the app can show them
and send the user to the System Settings pane granting one. It only
reads: nothing it does makes macOS ask the user (it never calls
`CGRequestScreenCaptureAccess` or anything else that prompts). It has its
own queue and answers within about 10 s.

```json
{"services":[{"service":"full_disk_access","status":"granted"},{"service":"screen_recording","status":"denied"}],"executable":"/Users/u/.ssh-term/agent/SSH Term Agent.app/Contents/MacOS/stagent","app_path":"/Users/u/.ssh-term/agent/SSH Term Agent.app"}
```

- `services`: on macOS `full_disk_access` (Full Disk Access) and
  `screen_recording` (Screen Recording), in this order; on any other OS
  an empty array. `status` is `granted`, `denied` or `unknown`. A reader
  skips a `service` it does not know and reads a `status` it does not
  know as `unknown`, so later versions may add either.
- `executable`: the file TCC holds responsible — the stagent the holders
  are started with, symlinks resolved (`bin/stagent` links into the
  bundle when stagent is installed as `SSH Term Agent.app`). This is what
  the user adds to the list in System Settings.
- `app_path`: the `.app` bundle `executable` is in
  (`<bundle>.app/Contents/MacOS/<executable>`); absent when it is in none.
  Both are absent on other OSes, and when the executable cannot be found.

Why it is read the way holders start: on macOS the shells and agents of a
kept session run under a holder started from a one-off launchd job in the
GUI login session (see "Starting in the GUI login session" under
Command-line tools). TCC holds the job's program — the stagent executable
— responsible for them, not the app nor the SSH server; the bridge itself
is a child of the app (or of sshd), so what it reads directly would be
their permissions. So the bridge loads a one-off job into `gui/<uid>` the
same way (label `com.obutora.stagent.privacy-<random>`, its plist in the
run directory and deleted once loaded) running `stagent privacy-probe
<out>`, which writes its findings to `<out>` (`privacy-<random>.json` in
the run directory, owner-only) and removes its job; the bridge reads and
deletes the file:

- Full Disk Access: opening the user's
  `~/Library/Application Support/com.apple.TCC/TCC.db` for reading (then
  closing it at once): opened is `granted`, `EPERM`/`EACCES` is `denied`.
  When that tells nothing (the file is missing, as on some Macs on macOS
  27), the system's `/Library/Application Support/com.apple.TCC/TCC.db`
  is opened the same way; anything else is `unknown`.
- Screen Recording: `CGPreflightScreenCaptureAccess()` of CoreGraphics
  (through `ebitengine/purego`, no cgo): true is `granted`, false
  `denied`, not callable `unknown`.

When there is no GUI login (`launchctl bootstrap gui/<uid>` fails), the
probe does not answer within 10 s, or its answer cannot be read, every
service is `unknown` and the reason goes to the bridge's stderr; it is
never an error. A stagent older than the method answers it
`unknown_method`: the app treats such a host as needing the stagent
update.

#### GitHub screen (Windows only)

On Linux and macOS the app finds the working trees and asks gh with POSIX
sh scripts over plain exec; native Windows (sshd DefaultShell cmd or
PowerShell) has no `sh`, so there the bridge answers the same questions
(ADR 0007). Only a Windows bridge serves them and announces `github`;
elsewhere they are `unknown_method`. They are read-only, so a bridge
running under a coding agent serves them too (ADR 0004). They have their
own queue: a slow gh never delays daemon, `session.spawn` or session
requests. git and gh run with the environment `session.spawn` starts
sessions with (the bridge's own on Windows), PATH supplemented with the
same tool directories; git is always called with `-c core.longpaths=true`.

| method | params | result |
|---|---|---|
| `github.repos` | – | `{repos[], git_missing}` |
| `github.activity` | `{path, host, repo, branch?}` | `{gh: "ready"\|"missing"\|"unauthenticated", auth_message?, package_manager?, description?, is_private, pulls?\|pulls_error?, issues?\|issues_error?, current?}` |
| `github.status` | `{items[{repo, kind: "issue"\|"pr", number, branch?}]}` | `{items[{repo, kind, number, branch?, state, pr_state?}]}` |

`github.repos` lists the git working trees the user worked in last,
newest first. Candidate directories: the working directory (read from the
process's PEB) of the user's processes running under one of their SSH
connections (`sshd` / `sshd-session`) or under a holder — shells, agents
and what runs in them — counting as now (a PowerShell's moves with
`Set-Location` included when it has the working-directory hook, see
`session.spawn`'s `shell` and the shell wrapper); each
session's `cwd` at its
`last_activity_at`; the `cwd` of the 50 most recently updated
conversations at their `updated_at`. A directory counts once, with its
newest time; task records are not candidates. Of the 200 newest
directories, those inside a working tree are resolved to its top level
(`git rev-parse --show-toplevel`) and the 20 newest working trees are
inspected; one without a remote is dropped. Each item has the fields of
the app's sh script (`@@REPO`):

| key | value |
|---|---|
| `path` | top-level directory |
| `remote_url` | `origin`'s URL, else the first remote's |
| `ssh_host?` | an ssh remote's real host name (`ssh -G <host>`'s `hostname`; the remote may name an `~/.ssh/config` alias) |
| `branch` | current branch, or the abbreviated commit when `detached` |
| `detached` | HEAD is detached |
| `default_branch?` | from `refs/remotes/origin/HEAD` |
| `changes` | lines of `git status --porcelain` (changed and untracked files) |
| `ahead?`, `behind?` | commits against the upstream branch; absent without one |
| `last_active_at?` | RFC 3339 (UTC) |

Remotes that are not on GitHub are listed too (the app drops them).
`git_missing: true` (and no repos) when git is not on PATH.

`github.activity` asks gh about one repository: `repo` is gh's `-R` value
(`OWNER/REPO`, `HOST/OWNER/REPO` on GitHub Enterprise), `host` the host
gh must be signed in to, `path` the working tree (gh's working directory),
`branch` a feature branch whose pull request is wanted. A `repo`, `host`
or `branch` that is malformed or starts with `-` is `bad_request`.
Without gh, `gh: "missing"` with `package_manager: "winget"` when winget
is on PATH. When `gh auth status --hostname <host>` fails,
`gh: "unauthenticated"` with its output on one line in `auth_message`.
Otherwise these gh calls run in parallel, as the app's sh script does:

- `gh repo view <repo> --json description,isPrivate` → `description`
  (trimmed; absent when empty) and `is_private`;
- `gh pr list -R <repo> --state open --limit 30 --json
  number,title,author,headRefName,isDraft,updatedAt,url,reviewDecision,labels`
  → `pulls`;
- `gh issue list -R <repo> --state open --limit 30 --json
  number,title,author,updatedAt,url,labels,blockedBy,blocking`, again
  without `blockedBy,blocking` when that fails (older gh and GitHub
  Enterprise) → `issues`;
- with `branch`: `gh pr view <branch> -R <repo> --json
  number,title,url,state,isDraft,reviewDecision,statusCheckRollup,author,updatedAt,headRefName`
  → `current`, absent when it fails (no pull request for the branch).

`pulls`, `issues` and `current` are gh's JSON as is. When a list fails,
`pulls_error` / `issues_error` holds gh's error output on one line instead;
exactly one of each pair is present. gh runs with
`GH_NO_UPDATE_NOTIFIER=1` and `GH_PROMPT_DISABLED=1`.

`github.status` reports whether issues and pull requests (a host's tasks)
are still open — `github.activity` lists open ones only. Each item names
one by `repo` (gh's `-R` value, as above), `kind` (`issue` or `pr`) and
`number`; an issue item may add `branch`, echoed in its answer. A pull
request item gets the pull request's `state`, an issue item the issue's
`state` and, with `branch`, `pr_state`: the state of that branch's pull
request (`gh pr view <branch>`), absent when there is none. States are gh's (`OPEN`, `CLOSED`,
`MERGED`). The gh calls (`gh issue view` / `gh pr view <number> -R <repo>
--json state`) run in parallel; an item gh cannot answer (no gh, not
signed in, not found) is left out of `items`, the rest keep their order.
An unknown `kind`, a `number` below 1, or a `repo` or `branch` that is
malformed or starts with `-` is `bad_request`.

#### Host screen

The host screen (ホストの画面, ADR 0008) shows in an app tab what a
browser an agent drives draws, an Android emulator, or an iOS simulator
(on macOS). Each such tab has its own SSH connection and its own
`stagent bridge` (after `hello`), separate from the hub bridge: frames
would otherwise delay every other notification. Served on every OS
without a capability, except the `ios` kind (capability
`host_screen_ios`, macOS only); a stagent before 0.11.0 answers
`unknown_method`, and the app offers the stagent update (as for an older
`hello.version`). A bridge under a coding agent serves them too (ADR
0004): they change no setting, and an agent can drive its browser anyway.

| method | params | result |
|---|---|---|
| `host_screen.list` | `{cdp_ports?: int[]}` | `{browser: Section<Browser>, android: Section<Emulator>, ios?: Section<Simulator>}` |
| `host_screen.start` | `{target: Target}` | `{}` |
| `host_screen.ack` | `{seq}` | `{}` |
| `host_screen.pause` | – | `{}` (since 0.12.0) |
| `host_screen.resume` | – | `{}` (since 0.12.0) |
| `host_screen.stop` | – | `{}` |
| `host_screen.input` | `Input` | `{}`; an iOS simulator's `text`: `{via, app?}` (since 0.13.0) |
| `host_screen.channel` | – | `{token}` (since 0.28.0, `host_screen_binary` both ways; see "Binary frame channel") |
| `host_screen.keyframe` | – | `{}`; the next frame goes whole (since 0.28.0, `host_screen_tiles` both ways; see "Tiles") |

| notification | params |
|---|---|
| `host_screen.frame` | `{seq, data, width, height}` — `data`: one JPEG, base64; `width`, `height`: the target's size in its own coordinates (CSS px for a browser, px for an Android emulator, pt for an iOS simulator), which change with its viewport, rotation or orientation |
| `host_screen.state` | `{state: "live"\|"gone", title?, url?}` |

`list` has one key per kind of target this stagent serves; 0.11.0
serves `browser` and `android`, and `ios` on hosts announcing
`host_screen_ios`.

- `Section<T>`: `{items: T[], missing?: {code, message}, note?: {code, message}}`. `missing`
  tells why the kind's tool lists nothing (then `items` is `[]`):
  `adb_not_found` (`android`: adb is not installed), `xcode_not_found`
  (`ios`: xcrun cannot find simctl, no Xcode is selected) or
  `simctl_failed` (`ios`: simctl failed, e.g. Xcode's license is not
  accepted yet; `message` has its error). The app shows `message` for a
  code it does not know.
- `Section<T>` also has `note?: {code, message}`: a remark on why the
  section may lack targets the person sees running, told even with
  `items` (and alongside `missing`). `wsl` (`browser` and `android`, since
  0.12.0): stagent runs in Windows' WSL (`/proc/sys/kernel/osrelease`
  names `microsoft`, or `/proc/sys/fs/binfmt_misc/WSLInterop` exists),
  where only WSL is searched, so the browsers and emulators on the Windows
  side are not listed. The app shows `message` for a code it does not
  know.
- `Browser`: `{pid?, tool, headless?, port?, manual?, connectable, reason?,
  pages: [{target_id, title, url}]}`. `tool` is `agent-browser`,
  `playwright-mcp`, `chrome-devtools-mcp`, `playwright`, or `null` when
  unknown. `connectable: false` comes with `reason`: `pipe_only` (see
  below; no `port`, `pages: []`). `manual: true`: `port` is one of
  `cdp_ports`.
- `Emulator`: `{serial, avd, connectable, reason?}`. `serial` is adb's
  (`emulator-<console port>`), `avd` the virtual device's name (`""` when
  unknown). `reason: "no_grpc"` with `connectable: false`: the emulator
  has no gRPC port (started with `-port` only, say) and cannot be shown.
- `Simulator`: `{udid, name, runtime, connectable, reason?}`. `runtime`
  is readable (`iOS 26.2`). `connectable` is `false` with `reason:
  "companion_not_found"` when idb_companion is not installed.
- `Target`: `{kind: "browser", port, target_id}` / `{kind: "android",
  serial, avd?}` / `{kind: "ios", udid}`. An emulator is shown by its
  `serial`; its `avd` (the item's, since 0.12.0) tells it again when it
  restarts on another serial (see "Coming back"). Without `avd` (an app
  before 0.12.0), the AVD on `serial` when `start` runs is followed.

**Browsers listed.** Processes of the user stagent runs as (another
user's browser is never listed: a CDP port has no authentication) whose
executable is Chromium-family (Chrome, Chrome for Testing,
chrome-headless-shell, Chromium, Edge, Brave) and whose arguments have
`--remote-debugging-port`; their child processes (`--type=`) are not.
The port is `N` of `--remote-debugging-port=N`, or for `0` the first line
of `DevToolsActivePort` in its `--user-data-dir` (relative to the
process's working directory when relative; such a browser without
`--user-data-dir` is not listed). A browser is listed only when
`http://127.0.0.1:<port>/json/version` answers as CDP; stagent never
tries ports it did not find this way (9222 and the like). `pages` are the
`type: "page"` entries of `/json/list` (`id`, `title`, `url`), in its
order. `headless`: `--headless` is among the arguments or the executable
is a headless shell. `tool` is told by the `--user-data-dir` path:
`agent-browser-chrome` → `agent-browser`, `ms-playwright-mcp` →
`playwright-mcp`, `chrome-devtools-mcp` → `chrome-devtools-mcp`,
`playwright_chromiumdev_profile` → `playwright`. Items are ordered by pid;
no browser gives `items: []`. On Linux, Chromium writes its command line
over its arguments as one string (the executable and arguments joined by
spaces, one NUL at the end of `/proc/<pid>/cmdline`); such a command line
is split into switches at ` --`, so a `--user-data-dir` keeps its spaces,
and when the last switch runs on with arguments after it (`about:blank`)
the `--user-data-dir` cut before each space is tried for
`DevToolsActivePort`, the longest first.

**Pipe only.** A browser started with `--remote-debugging-pipe` and
without `--remote-debugging-port` (Chrome DevTools MCP and Playwright do
so by default) opened no port: it is listed with `connectable: false`,
`reason: "pipe_only"`, its `pid`, `tool` and `headless`, no `port` and
`pages: []`. The app tells what to add to the tool's own configuration;
stagent never changes a tool's configuration. With both arguments the
browser is listed by its port as above.

**Ports named by hand.** `cdp_ports` are ports on the host's 127.0.0.1
the app names for a browser stagent cannot find by its arguments (say a
container's Chromium published on a host port); no host or address is
taken. Each is checked with `http://127.0.0.1:<port>/json/version`; one
that answers as CDP is listed with `manual: true` (and its pages), also
without any process found for it. A port of a browser found above is
listed once, that browser's item with `manual: true`. A port that does
not answer as CDP (nothing listening, or something else) is not listed:
the app tells the user it could not be checked. Ports named by hand come
after the browsers found, in the order given; repeats are listed once.

**Showing a page.** `start` connects to the page target's WebSocket on
`127.0.0.1:<port>` and answers `{}`; then come `host_screen.state
{state: "live", title, url}`, one frame of `Page.captureScreenshot` and
the frames of `Page.startScreencast` (JPEG, quality 70 — lower while
the user operates the page, see "Quality while operating"; Chrome sends
one when the page is redrawn). Title and URL changes (a navigation, a new
title) are sent as another `state: "live"`. When the page target closes
(or its WebSocket drops) `state: "gone"` is sent and the stream ends; no
frame follows. stagent sends only page-level requests and never changes
the agent's viewport.

**Emulators listed.** The `emulator-<port>` entries of `adb devices -l`
(physical devices — USB serials, `ip:port`, mDNS names — are never
listed), ordered by port. adb takes any process listening on an odd port
of 5555–5585 for `emulator-<port-1>`: an entry that is `offline` and has
no discovery file (below) is not an emulator, is not listed and gets no
`emu avd name`; `start` on it finds no emulator there (see the errors).
One `offline` with a file
(booting) or in another state without one (`-port` only, say) is
listed. adb is the first found of: the PATH
of the user's login environment (as `session.spawn` gets it),
`$ANDROID_HOME/platform-tools`, `$ANDROID_SDK_ROOT/platform-tools`, and
the default SDK (`~/Library/Android/sdk` on macOS, `~/Android/Sdk` on
Linux, `%LOCALAPPDATA%\Android\Sdk` on Windows); none →
`missing: {code: "adb_not_found"}`. Each is matched by its serial with
the file a running emulator advertises itself in,
`avd/running/pid_<pid>.ini` (keys `port.serial`, `avd.name`,
`grpc.port`, `grpc.token`) under `$XDG_RUNTIME_DIR` on Linux,
`~/Library/Caches/TemporaryItems` on macOS and `%LOCALAPPDATA%\Temp` on
Windows. On Linux without `$XDG_RUNTIME_DIR` (a session without logind,
`su`) the emulator writes it under `/run/user/<uid>` when that exists,
else under its user directory (`$ANDROID_EMULATOR_HOME`, else
`$ANDROID_PREFS_ROOT` or `$ANDROID_SDK_HOME`, their `.android` when it is
a directory, else `~/.android`); stagent reads both (since 0.13.1, #705).
An emulator that stops
leaves its file behind: a file whose `<pid>` is no running process
(signal 0 on Linux and macOS, opening the process on Windows) is not read,
and left as it is (since 0.13.0, #679). An emulator without such a file
or without `grpc.port` there is `no_grpc` — also one started with `-port`
only on the serial of an ended emulator's file; its `avd` is then the
answer of `adb -s <serial> emu avd name`.

**Showing an emulator.** `start` reads the emulator's discovery file
and connects to its gRPC port on the loopback (`[::1]`, then
`127.0.0.1`), with `authorization: Bearer <grpc.token>` when the file
has a token, reads the display's size (`getStatus`, `hw.lcd.width` and
`hw.lcd.height`) and answers `{}`; then come `host_screen.state {state:
"live", title: <avd>}` and the frames of `streamScreenshot`: RGB888 at
half the display's resolution (width and height both half the longer
side, so either orientation fits), encoded by stagent to JPEG, quality
70 (lower while the user operates it, see "Quality while operating").
The emulator sends an image about 20 times a second whether the
display changed or not: an image with the same size, rotation and pixels
as the last one encoded is dropped before encoding, so a still display
sends no frame (#634). `width` and `height` are the display's px as the
image shows it: they swap when the emulator turns. An image of the
display turned off sends no frame. When the emulator stops (its
screenshot stream ends and `getStatus` no longer answers) `state:
"gone"` is sent (see "Coming back"). There is no `adb screencap`
fallback. A frame is encoded when it is sent, not when captured (of the
images captured meanwhile only the newest is sent); over the binary
channel, to an app that takes them, only the tiles changed since the
frame before may go (see "Tiles").

One stream per bridge connection: `start` while streaming stops the
current stream first (the tab's "pick another"); `stop` ends it (without
one it does nothing). Closing the bridge ends it too.

**iOS simulators** (macOS, `host_screen_ios`). Listed: the booted
simulators of `xcrun simctl list devices --json` whose runtime is iOS
(iPhone and iPad; watchOS, tvOS and visionOS are not), ordered by name,
then runtime. `start` runs, for the stream, `idb_companion --udid <udid>
--only simulator --grpc-domain-sock <socket> --idle-shutdown-time 5
--terminate-offline true --log-level info` (#630; idb_companion is looked
up on the login shell's `PATH`, then the usual tool directories such as
`/opt/homebrew/bin`), with its socket in a new directory under the temp
directory that only the user can enter (no TCP port), waits until it
describes the simulator and opens its `video_stream` (MJPEG at scale
0.5 — half the simulator's pixels —, quality 0.5 and `fps` 0: frames
sent when the screen is redrawn; ADR 0008 "通信量と電池"; lower while
the user operates it, see "Quality while operating"); it answers
`{}`, then come `host_screen.state {state: "live", title}` (`title`: the
simulator's name) and the frames. Every payload is one JPEG, sent as
is; `width` × `height` is the simulator's screen in points (its
`describe`), turned like the picture. stagent stops the companion
(SIGTERM, a kill after 2 seconds) with the stream: on `stop`, the next
`start` and when the bridge exits; `--idle-shutdown-time` ends it 5
seconds after its last request closed should stagent die first (while
the video stream is closed for a pause, stagent asks it `describe`
every 5/3 seconds so it stays). When the simulator shuts down, its
companion exits (`--terminate-offline`) and `state: "gone"` is sent
(see "Coming back"), paused or not.

**Coming back** (since 0.12.0, #633). An Android emulator or iOS
simulator that stops does not end the stream: after `state: "gone"`
stagent looks for it again every 3 seconds — for an emulator, the
emulators `adb devices -l` lists (all, when adb fails) whose discovery
file names the target's AVD and a gRPC port, on any serial (a restart
may change it), lowest first; for a simulator, the booted simulator
`udid` in `xcrun simctl list devices --json`. Once found, stagent
connects again (an emulator's `grpc.port` and `grpc.token` read anew; a
simulator's companion started again) and sends `state: "live"` with the
title, then frames as after `start` (a full frame first, `seq`
continuing). Another AVD on the same serial, or another simulator, is
not the target. `start` of an emulator or simulator that is not running
answers `{}` all the same and sends `state: "gone"` (or `live` at once
for an AVD already running on another serial), then looks for it the
same way: an app reconnecting after the host restarted it takes the same
path. Looking stops (and a companion started meanwhile is stopped) with
`stop`, the next `start` and when the bridge exits. A browser page that
closes stays gone.

**Flow control.** `seq` grows by one per frame over the bridge
connection (a new stream continues it). The app answers every frame it
received with `host_screen.ack {seq}`. At most 10 frames a second are
sent (since 0.12.0): two frames are at least 100 ms apart. While two
frames wait for their ack, or less than 100 ms passed since the last
frame, no frame is sent: of the frames taken meanwhile only the newest
is kept, and sent as soon as an ack frees a place and 100 ms passed.
When two frames stay unacknowledged for 2 seconds the capture is
paused; the next ack sends the kept frame and resumes it, beginning
with a full frame: a fresh `Page.captureScreenshot` (the screencast
only sends redrawn pages), a new `streamScreenshot` (whose first image
is the whole display), or for a simulator the newest frame again, then
a new video stream (it sends redrawn screens only). An
ack for a seq not waiting (repeated, or of a replaced stream) is
answered `{}` and changes nothing; acks keep being answered after
`gone` until `stop` or the next `start`. A `live` after `gone` (see
"Coming back") waits for no frame sent before it.

**Pause** (since 0.12.0, #634; ADR 0008 "通信量と電池"). The app sends
`host_screen.pause` when the tab is not seen (another tab opened, the
app in the background, the phone's screen off) and `host_screen.resume`
when it is seen again. `pause` stops capturing and drops the kept frame:
a browser gets `Page.stopScreencast` (its WebSocket stays open), an
Android emulator's `streamScreenshot` is cut, an iOS simulator's video
stream is closed (its companion keeps running). `resume` captures again
as after a stall: one full frame sent at once (`Page.captureScreenshot`;
the emulator's first image; the simulator's newest frame), then the
stream (`Page.startScreencast`, a new `streamScreenshot`, a new video
stream). Acks are answered while paused. A pause and a stall both hold
the capture: it resumes once neither does (a `resume` while stalled
leaves it to the next ack). A target that comes back while paused (see
"Coming back") sends `state: "live"` and stays paused. `pause` of a
paused stream and `resume` of a stream not paused do nothing and answer
`{}`; the next `start` begins unpaused, so a tab not seen sends `pause`
after `start`'s answer. A stagent before 0.12.0 answers
`unknown_method` (and sends at most as many frames as the acks allow).

**Quality while operating** (since 0.28.0, #1974; ADR 0029). From the start of a
`host_screen.input` that reaches the target (one refused before, as
`bad_request` or by a target that takes no input, does not count) until
the screen rests after the last one, the frames are made smaller; then
one frame of the normal quality is captured afresh, though the target
may not have changed, and the frames stay normal: the still screen is
never left at the lower quality. The screen rests once 300 ms pass with
neither an input nor a frame from the target (the stream sends one only
when the picture changes): a screen still after the input settles 300 ms
after it; one the input set moving (a scroll's momentum: about 3.5 s on
an iOS page) 300 ms after its last frame, but never later than 5 s after
the last input (a video the input started is not degraded longer). The
counts begin when stagent finished the input: a `drag` (sent when the
finger lifts) ends after its `duration_ms` on the target; every `scroll`
step, `tap`, `text`, `key` or `navigate` starts them over. The frame
captured at the settle is sent under the flow control above like any
other (up to 100 ms later at 10 frames a second, later while two frames
wait for an ack); while paused nothing is captured, and `resume`'s full
frame is of the normal quality.

How much smaller follows the link's bandwidth, estimated from the acks.
A frame's size is its bytes on the wire (its record on the binary frame
channel, else `data`'s length in `host_screen.frame`), its ack time the
time from when it was sent to its ack: at least the round trip plus the
size over the bandwidth, so the ack time alone would tell the round trip
more than the bandwidth. Each acked frame at least a quarter bigger than
the frame acked quickest among the last 16 gives the bandwidth as the
difference of their sizes over the difference of their ack times (the
round trip cancels; a frame that waited behind another gives less).
Until frames of different sizes were acked, the estimate is a lower
bound: a frame's size over the time from when it was sent — or from the
previous ack, when it was sent before that and waited behind that frame
— to its ack. Either way bytes and times are averaged apart (each moving
a quarter of the way to a new sample's) and divided, so acks that arrive
together still count the time the first waited. The first input of an
operation (the frames at the normal quality) picks the level from the
estimate, and the level stays until the settle, whatever the estimate
does meanwhile (each change costs a full frame at another size):

| estimate | while operating |
|---|---|
| 2 MB/s or more | JPEG quality 50, full resolution |
| 1 MB/s – 2 MB/s, or no ack yet | JPEG quality 40, full resolution |
| under 1 MB/s | JPEG quality 30, half the resolution each way |

1 MB/s (8 Mbit/s) is above #1974's example of a phone's link, 5 Mbit/s
(625 KB/s): there the operating frames are meant to go at half the
resolution. Past the previous operation's level the estimate must be a
quarter above a boundary to go up (1.25 MB/s, 2.5 MB/s), a fifth below
it to go down (800 KB/s, 1.6 MB/s), so that an estimate wavering around
a boundary keeps the level from one operation to the next.

- Browser: `Page.stopScreencast`, then `Page.startScreencast` at the
  quality (Chrome refuses a second start while one runs); half the
  resolution as `maxWidth`/`maxHeight` half of the last
  `Page.captureScreenshot`'s image. The normal frame: the screencast
  started again at quality 70, then `Page.captureScreenshot` at quality
  70 (a frame Chrome encoded before the restart may still come just
  before it).
- Android emulator: the images are encoded at the quality, half the
  resolution by averaging each 2×2 px of the half-resolution image (the
  `streamScreenshot` stays as it is). The normal frame: the last image
  again, at quality 70 (a full frame, see "Tiles").
- iOS simulator: the video stream is opened again (the companion takes a
  quality only as a stream starts) with `compressionQuality` 0.5 ×
  quality / 70 and scale 0.25 — half the resolution at every quality
  below the normal one, because Apple's encoder moves in coarse steps:
  0.36 (quality 50) gives the frames of 0.5 and 0.29 (quality 40) only
  about 9% smaller ones, while the half resolution makes them about a
  quarter. A new stream's first frame, about 40 ms later, is the screen
  as it is, so the normal frame is a stream opened again at 0.5 and 0.5.

`width` and `height` stay the target's size, as always; only the JPEG's
pixels may be fewer (the app scales the picture to the frame, as it
already does for the emulator's half resolution). Nothing changes on the
wire: no method, key or capability; an older app gets the same frames.

**Input.** `host_screen.input` operates the target being shown. Points are
fractions of the frame (`0` at its left and top edge, `1` at its right
and bottom one); stagent turns them into the target's coordinates, so the
app needs no target's size beyond the frame's.

- `{type: "tap", x, y}`
- `{type: "drag", points: [{x, y}], duration_ms}` — 2 to 1000 points, in
  order, the moves spread over `duration_ms` (0–10000). The app sends it
  once, when the finger that long-pressed and moved is lifted.
- `{type: "scroll", x, y, dx, dy}` — at `x`, `y`; `dx`, `dy` (±10) are how
  far the two fingers moved, as fractions of the frame's width and height
  (the page moves with them).
- `{type: "text", text, enter?, x?, y?}` — `text` may be empty with
  `enter`. `x`, `y` are the user's cursor (0–1, like a tap): an iOS
  simulator opens its edit menu there (both 0 or missing: no cursor).
  The other kinds ignore them.
- `{type: "key", key: "back"|"home"|"recents"}`
- `{type: "navigate", action: "back"|"forward"|"reload"|"url", url?}` —
  `url` for `action: "url"`.

What each kind of target takes (another type → `unsupported`):

| kind | takes |
|---|---|
| `browser` | `tap`, `drag`, `scroll`, `text`, `navigate` (not `key`) |
| `android` | `tap`, `drag`, `scroll`, `text`, `key` (not `navigate`) |
| `ios` | `tap`, `drag`, `scroll`, `text` (any script), `key: "home"` (not `back`, `recents`, `navigate`) |

`host_screen.input` answers `{}`, but for a `text` with `text` on an iOS
simulator: `{via, app?}` (since 0.13.0, #649). `via` is how it went in:
`cmd_v` (pasted with ⌘V), `edit_menu` (pasted with the edit menu's
Paste), `keys` (typed); `app` is the name of the app in front (absent on
the home screen, or when the companion cannot tell). The app shows, after
an `edit_menu`, how to let the app paste from other apps (below).

A browser gets only `Input.*` and `Page.navigate`,
`Page.getNavigationHistory`, `Page.navigateToHistoryEntry`,
`Page.reload` (never `Emulation.*`, `Target.createTarget`,
`Browser.close`, nor an answer to a dialog). A point is CSS px from the
metadata of the latest screencast frame: `x × deviceWidth /
pageScaleFactor`, `(y × deviceHeight − offsetTop) / pageScaleFactor` (before
the first, of the `Page.captureScreenshot` frame's visual viewport).
`tap`: `Input.dispatchMouseEvent` `mousePressed` then `mouseReleased`
(left button, `clickCount: 1`). `drag`: `mousePressed` at the first point,
`mouseMoved` through the others, `mouseReleased` at the last. `scroll`: one
`mouseWheel` with the deltas the other way (`-dx`, `-dy` in CSS px).
`text`: `Input.insertText` (any script, Japanese included), then for
`enter` an Enter `Input.dispatchKeyEvent` (`keyDown`, `keyUp`). `navigate`:
`back` and `forward` go to the neighbouring entry of
`Page.getNavigationHistory` with `Page.navigateToHistoryEntry` (nothing
without one), `reload` is `Page.reload`, `url` is `Page.navigate`. An
input answers once the browser took it; a person's and an agent's inputs
both go in (no lock).

An Android emulator gets touches through gRPC `sendTouch` (one finger,
pressure 1024 while down, 0 to lift) and keys and text through `adb -s
<serial> shell input`, never gRPC `sendKey` (an AVD with
`hw.keyboard=no` drops its keys) nor a change to the AVD. A point is the
display's px in its natural orientation (`hw.lcd.width` ×
`hw.lcd.height`): the frame's fractions turned back by the rotation of
the latest `streamScreenshot` image. `tap`: down and up at the point.
`drag`: down at the first point, moves through the others, up at the
last. `scroll`: one swipe from `x`, `y` to `x + dx`, `y + dy` (kept on
the frame) in 150 ms (the content moves with the finger). `key`:
`input keyevent KEYCODE_BACK`, `KEYCODE_HOME`, `KEYCODE_APP_SWITCH`
(`recents`). `text`, ASCII or not, is put on the clipboard with gRPC
`setClipboard` and pasted with `input keyevent KEYCODE_PASTE`; never
`input text`, which goes through the IME (a Japanese Gboard turns ASCII
into kana). The emulator's clipboard is overwritten each time. `enter`
adds `input keyevent KEYCODE_ENTER` after the paste; `enter` with no
`text` sends only `KEYCODE_ENTER` and leaves the clipboard alone. An
input answers once adb or the emulator took it (adb's keys take a few
hundred ms).

An iOS simulator gets HID events on its companion's `hid` stream, opened
by the first input and kept open for the stream (reopened once when the
companion ended it; no program is started per input). A point is the
fraction times the frame's `width` and `height` (pt). `tap`: a touch down
and up. `drag`: a touch down at the first point, again at each next one
spread over `duration_ms`, and up at the last; cut short (the bridge
ending), the touch is lifted where it is. `scroll`: one swipe, a touch
moving from `x`, `y` by `dx`, `dy` (its end kept on the screen) in 10
steps 16 ms apart, then lifted without a pause (the content may glide on
as after a fast swipe). `key: "home"`: the HOME button down and up. An
input answers once its events are sent; `stop` waits up to a second for
the companion to perform them before stopping it.

`text` on an iOS simulator (since 0.13.0, #649) is pasted from the
simulator's clipboard (`xcrun simctl pbcopy`, overwritten each time), as
a paste skips the Japanese input (a `ja` simulator types ASCII keys
through romaji: `example.com` → 「えぁmpぇ。cおm」). How depends on
the app in front — the root element of the companion's
`accessibility_info` gives its pid and name, `list_apps` its bundle id —
and on its 「ほかのアプリからペースト」 (Paste from Other Apps, iOS 16+),
which stagent reads from the simulator's
`data/Library/TCC/TCC.db` (`kTCCServicePasteboard`, `sqlite3
-readonly`) and never changes:

- **Allowed** (`auth_value` 2): ⌘V at the caret (`cmd_v`), ASCII too.
  iOS then shows "<App> pasted from CoreSimulatorBridge" for about 2.65 s
  and drops every key meanwhile, so no key (the `enter`'s Return, the
  next text, another ⌘V) goes until 3 s after the ⌘V: such an input
  answers that much later. Taps are not held.
- **No row** yet (the app never asked), whatever the text: first a ⌘V,
  which iOS refuses but which adds the row, and with it the app's item
  in Settings; then as not allowed below, the text copied again for the
  edit menu (which does not paste what iOS just refused).
- **Not allowed** (ask, deny, no row, TCC.db unreadable, no app in
  front), text all ASCII (tab, newline included): the 英数 key (LANG2,
  HID 0x91) leaves the Japanese input, then the text's keys of a US
  keyboard (`keys`; Shift held for capitals and the upper symbols;
  newline is Return, tab is Tab).
- **Not allowed**, any other text: a tap at `x`, `y` (the caret goes
  there; on the caret the edit menu shows), and a second one if 1 s
  passes without the menu (the first only focused the field or moved the
  caret); then a tap on the menu's Paste (`edit_menu`): the element with
  traits `MenuItem` labelled Paste in the simulator's language (the
  `Paste` of UIKitCore's `Localizable.strings` of its runtime, for its
  first `AppleLanguages`), in Japanese 「ペースト」 or in English
  `Paste`. Without the menu's Paste (or without `x`, `y`) the text
  stays on the clipboard and the input fails `paste_by_hand`: the user
  long-presses the field in the simulator and chooses Paste.

`enter` adds Return after the text (after an `edit_menu`, 0.5 s later,
once the paste inserted). What the user sees and accepts: UIKit may add
a space before or after letters and digits it pastes (smart insert, as
when a person pastes); in a simulator whose hardware keyboard is not
connected (the software keyboard shows), LANG2 does nothing and ASCII
keys go in unconverted but uncommitted (underlined), so the first Return
only commits them. Pasting is faster and surer once the user allows the
app in the simulator: Settings → アプリ (Apps) → 〈App〉 →
ほかのアプリからペースト → 許可 (Allow); an app without the item
(Safari) stays on the edit menu.

**Order.** `start`, `stop` and `input` run in order on one queue: inputs
keep the app's order, and none reaches a stream being replaced. `list`
runs on another (probing ports never delays them). `ack`, `pause` and
`resume` take no queue: they are answered at once in the order received,
never behind a slow `start` or `input`, so frames keep coming and a
`resume` shows the target at once. After an `input` ends `unavailable`, the inputs that follow
fail `unavailable` at once without reaching the target, until it sends a
frame or another `start`: a page held by a dialog does not hold the queue.

**Errors.** `list`: a port of `cdp_ports` outside 1–65535 →
`bad_request`. `start`: an unknown `kind` → `bad_request`; `ios` on a
host not announcing `host_screen_ios` → `unsupported`; a `port` outside
1–65535 or an empty `target_id` → `bad_request`; no CDP answering
`/json/list` on the port, or no page target `target_id` there →
`not_found`; the page's WebSocket cannot be opened → `unavailable`.
`android`: an empty `serial` → `bad_request`; an emulator that is
`no_grpc` → `unavailable`; the port refusing the token → `unavailable`;
no gRPC answering on the port of its discovery file while `adb devices`
lists `serial` (in the `device` state) → `unavailable` (`no_grpc`, since
0.13.0, #679). An emulator not running (no discovery file and not in
`adb devices`, a discovery file with no gRPC answering on its port and
`serial` not in `adb devices`, or another AVD on `serial`) is not an
error: `{}`, then `gone` (see "Coming back"); only without an `avd` to
look for (an app before 0.12.0, and no emulator on `serial`) →
`not_found`. `ios`: an empty `udid` →
`bad_request`; no Xcode (xcrun cannot find simctl) → `not_found`;
idb_companion not installed, or it exits or does not describe a booted
simulator within 10 seconds → `unavailable`; a simulator `udid` not
booted, or simctl failing to list (a timeout, say), is not an error:
`{}`, then `gone`. `ack`,
`pause` and `resume` without a stream (none started, or after `stop`) →
`bad_request`.
`input`: without a stream (also while `gone`) → `bad_request`; a shape
wrong for its type (a point outside 0–1, the text's `x`, `y` too, an
unknown `type`, `key` or `action`, a drag of fewer than two points,
`text` without `text` or `enter`, `url` without `url`) → `bad_request`;
a type the target does not take → `unsupported`; the browser refusing
the call (an invalid URL) → `bad_request`; the page not answering within
10 seconds (gone, a dialog open) or `Page.navigate` failing to load
(`errorText`) → `unavailable`; for a simulator, its companion's `hid`
stream failing again after reopening, or `simctl pbcopy` failing →
`unavailable`; a text an iOS simulator could not paste (no edit menu
with Paste at the cursor; the text is left on its clipboard) →
`paste_by_hand` (since 0.13.0); an input after one that ended
`unavailable`, before the next frame → `unavailable` (see Order).

**Binary frame channel** (since 0.28.0, #1974; ADR 0029). `host_screen.frame` carries
each JPEG in base64 inside a JSON line: a third more bytes than the
picture. When stagent's `hello` announces `host_screen_binary` and the
app announced it in its own `hello` (`capabilities`), the app may take
the frames raw over a second exec channel of the tab's SSH connection:

1. `host_screen.channel` (answered at once, no queue) answers `{token}`:
   48 lowercase hex chars, the first 16 naming this bridge's channel
   listener, the rest a 128-bit secret. Each call makes a new token that
   replaces the one before; a token opens one channel, and only within
   10 s of the answer that handed it out. To an app that did
   not announce `host_screen_binary` → `unsupported`; the listener cannot
   start → `unavailable`.
2. The app runs `stagent host-screen-channel` (the exec command line as
   in "Starting the bridge", argument `host-screen-channel`) on the same
   SSH connection and writes the token and `\n` to its stdin (never on
   its command line, which other users can read in `ps`).
3. That process dials the bridge's listener — a same-user Unix socket
   `<run dir>/b-<id>.sock` (mode 0600, the peer's uid checked both ways),
   on Windows the named pipe `\\.\pipe\stagent-…-b-<id>` whose DACL
   grants the user only — and hands it the token. A token other than the
   last one handed out (another session's, a guess, one already used),
   one presented more than 10 s after it was handed out, or no token line within 5 s of
   connecting, closes the connection unused. Otherwise the bridge
   attaches it: from the next frame on, frames go there instead of
   `host_screen.frame`, and the process copies them to its stdout until
   the bridge closes the connection, its stdin ends (the app closed the
   channel) or its stdout fails. A newer channel replaces an older one.

Its stdout is a sequence of records, all integers big-endian:

```
u32  N    length of what follows (2 ≤ N ≤ 16 MiB)
u16  H    length of the JSON header (H ≤ N − 2)
H    bytes  JSON header, UTF-8, an object with "kind"
N−2−H bytes payload
```

| `kind` | header | payload |
|---|---|---|
| `full` | `{kind, seq, width, height, image_width?, image_height?}` — as `host_screen.frame`'s; `image_width` × `image_height`: the picture's px, given when tiles may follow it (since 0.28.0) | one JPEG, the whole picture |
| `tiles` | `{kind, seq, prev, width, height, image_width, image_height, tiles?: [{x, y, w, h, len}]}` (since 0.28.0, `host_screen_tiles` both ways; see "Tiles") | the tiles' JPEGs one after the other, `len` bytes each |

`seq` is the same counter as `host_screen.frame`'s, and a record is acked
the same way, `host_screen.ack {seq}` on the bridge; flow control,
`pause`, `resume` and stalling are unchanged. The app skips a record of a
kind it does not know; stagent sends a new kind only to an app that
announced it (a capability of its own). A malformed record ends the
channel for the app, which closes it.

Falling back: frames are `host_screen.frame` until the channel is
attached, and again once it goes (closed by either side, or a write to
it fails: that frame goes as `host_screen.frame` instead). The frames it
carried are then no longer waited for — their acks, should they come,
change nothing — and a stream stalled on them resumes with a full frame,
so the picture never stops. The app shows frames of either path; while
they move from one to the other, a frame overtaken by a newer `seq` on
the other path is acked but not shown. An app without
`host_screen_binary`, or a stagent without it, keeps `host_screen.frame`
only; so does an app whose second exec fails to open (it does not retry
on that connection).

**Tiles** (since 0.28.0, #1974; ADR 0029). An Android emulator's pictures are pixels
before stagent encodes them, so it can tell what changed. To an app that
announced `host_screen_tiles` (stagent announces it too), over the binary
channel only, stagent compares each picture with the one it sent last in
cells of 64 px and may send only the changed cells as a `tiles` record:

- `prev` is the `seq` of the frame sent just before it (`full` or
  `tiles`), which the tiles go on; `width`, `height` as for a full frame;
  `image_width` × `image_height` is the picture's size in px, the same
  as `prev`'s.
- `tiles` lists rectangles in the picture's px, in the payload's order:
  whole cells side by side in a row, and such runs one above the other
  over the same columns, joined into one rectangle; cut at the picture's
  right and bottom edges. Each is a JPEG of `w` × `h` px, `len` bytes, of
  the frame's quality. A picture of the same pixels has none (the key
  is absent; the payload is empty). The cells not listed are as in
  `prev`.
- It is acked like any frame, applied or not.

A frame goes whole (`full`, with `image_width`/`image_height`) instead:
the first frame of a stream, and the first after `resume`, after a stall
ends, after the target came back from `gone`, after a channel was
attached (a new one, or again after one went), after a frame that went
as `host_screen.frame`, and after `host_screen.keyframe`; when the
picture's size or turn changed (the emulator turned; a quality of half
the resolution, see "Quality while operating"); when the frame's JPEG
quality is above the lowest any tile got since the last full frame (so
the normal frame once the screen rests after an input is a full one at
the normal quality); once the tiles sent since the last full frame took
more payload bytes than it did (so putting right anything the app's
picture got wrong costs at most as much as the tiles before it, and small
changes far apart, a clock each minute, stay tiles); and when the tiles
would cost about as much as the whole picture: more than 90% of the
cells changed, or more than 16 rectangles. Browsers and iOS simulators
send JPEGs only (no tiles: comparing would mean decoding every JPEG on
the host).

The app draws a `tiles` record only on the picture it has drawn from
frame `prev`, of the same `width`, `height` and image size; otherwise (a
frame missed or not drawn, a new size) it drops it and the ones after,
and asks once with `host_screen.keyframe` (answered at once, no queue):
the next frame goes whole, and when none is captured, the picture sent
last is sent again, whole. The app also asks for one when a tile does
not decode. An older stagent answers `host_screen.keyframe`
`unknown_method` and never sends tiles.

### Session (forwarded to the session's holder)

| method | params | result |
|---|---|---|
| `session.info` | `{id}` | `Session` |
| `session.attach` | `{id, mode: "raw"\|"screen", fps?, since?}` | `{cols, rows, width_px?, height_px?, mode, offset, resumed, id?}` then `output` / `resize` / `closed` notifications |
| `session.detach` | `{id}` | `{}` |
| `session.input` | `{id, text?, paste?, keys?[], submit?, local?, menu?}` | `{}`; `menu_changed` when `menu` (since 0.41.0) is not on the screen, or was just answered; `menu_open` for a chat message (`paste` and `submit`) while a menu is on the screen, or one shown before the message's turn to be written |
| `session.resize` | `{id, cols, rows, width_px?, height_px?, force?}` | `{}`; `not_size_owner` for a passthrough session without `force`; `bad_request` for a size under 1 or negative pixels |
| `session.scrollback` | `{id, before?, max_bytes?}` | `{data, start, end, first}` |
| `session.signal` | `{id, signal: "interrupt"\|"terminate"\|"kill"\|"hangup"}` | `{}` |

Attach modes:

- `raw`: PTY bytes as produced. The first `output` has `reset: true` and
  carries an ANSI snapshot of the current screen. If the client falls behind
  (its queue exceeds 256 KiB) queued bytes are dropped and the next `output`
  is again a `reset: true` snapshot.
- `screen`: at most `fps` (default 15, max 30) `output` notifications per
  second, each an ANSI sequence redrawing only the rows that changed since
  the previous frame (plus cursor position). Intermediate states are
  skipped; a slow client only ever gets the latest screen. Scrollback is not
  streamed in this mode; use `session.scrollback`.

On `reset: true` the client clears screen and scrollback before writing
`data`. `resize {id, cols, rows, width_px?, height_px?}` arrives when the
session size changes; the client resizes its terminal to exactly that
size. `closed {id, exit_code}` ends the stream.

Attaching to a stopped shell (since 0.32.0, #2169). When no holder
answers the `id` of `session.attach` and the id is a stopped shell's, or
one a `stopped.restore` or `stopped.resume` already started a session for,
the bridge attaches to the session it lives on as instead: the one
already started, or a new one restoring the stopped shell as
`stopped.restore` with no `shell_only` would (its claim, the resume rules
in force and its tried program; 80×24 until the client resizes). The
result's `id` names that session, and the stream starts afresh (`since`
is dropped); the client takes the new id for the tab or pane from then
on: its `output`, `resize` and `closed` and every later call. `id` is
absent when the session attached is the one asked for. A stopped agent's
id that no resume started a session for stays `not_found`
(`stopped.resume` brings it back). A bridge before 0.32.0 answers
`not_found`.

A raw snapshot leaves the client's terminal in the state the program's next
bytes expect: cursor position and visibility, pen, scroll region, autowrap,
the alternate screen, and (`persist`) the input modes — DECCKM (`?1`),
mouse tracking (`?9`, `?1000`, `?1002`, `?1003`), mouse encodings
(`?1005`, `?1006`, `?1015`), focus events (`?1004`) and bracketed paste
(`?2004`): every one of them the program has off is reset (`CSI ? … l`),
then every one it has on is set (`CSI ? … h`). It also writes the prompt
marks (OSC 133 `A`, `B`, `C`, `D ; <exit code>`, since 0.32.0) the main
screen's lines carry, at the cells they were written at, so a client that
keeps marks knows the prompts on the screen as well as those in the
scrollback, whose raw bytes carry them. The holder follows a mark as its
line scrolls up or rewraps to a new size and forgets it once the line
leaves the screen; erasing the display (`CSI J`) forgets those of the
lines it clears, a full reset all of them, and marks written on the
alternate screen are ignored.

Stream positions (`persist`, raw mode). Every byte the program writes has a
position in the session's output stream, the same offsets as
`session.scrollback`. Each raw `output` carries `end`: the position after
its `data` (for a `reset: true` snapshot, the position the snapshot was
taken at; `end` is omitted when it is 0). The attach result's `offset` is
the position right after the first `output` item, i.e. where live output
continues. A client stores the `end` of the last `output` it fully wrote to
its terminal and passes it as `since` when it attaches again (after a
detach, a dropped connection, an app restart). The holder resumes when
`mode` is `raw`, the session has a scrollback, `since <= P` (P = the
current position), `P - since <= 1 MiB` and the bytes `[since, P)` are
still retained; a size change after `since` does not matter, since those
are the bytes the client would have received had it stayed attached
(holders of stagent 0.18.2 and earlier also require that the session size
did not change at or after `since`). The result then has `resumed: true`
and the first `output` is `{reset: false, data: bytes [since, P), end: P}`
— omitted when `since == P` — so the client's terminal continues exactly
where it stopped, scrollback included. Otherwise `resumed` is false and
the first `output` is the usual `reset: true` snapshot. Absent `since`
never resumes. Screen mode ignores `since` and its frames carry no `end`.

Terminal queries (DA, CPR, DECRQM, OSC 10/11/12 colour queries, …) the
program sends are answered by the holder's emulator whenever the session
has no local terminal (detached, or passthrough after a handoff); in a
passthrough session the local terminal answers them. Queries for what the
clients' terminals do not have or the holder does not know (Sixel, the
Kitty keyboard protocol, XTVERSION, the OSC 4 palette, …) get no answer.
Attached clients must not answer queries themselves: their replies would
arrive as typed input.

Sizes in pixels and images. A client whose terminal shows Kitty graphics
sends its text area in pixels with `session.resize`: `width_px` = `cols` ×
the cell's width, `height_px` = `rows` × its height (the phone app sends
device pixels). Terminals report pixels whether they show Kitty graphics
or not, so `stagent attach` does not send them. The holder keeps the cell
size (`width_px / cols`, `height_px / rows`; dropped when either is 0,
absent, or the window would not fit in 65535 pixels) and puts the pixels
of the size in effect into the PTY's window size (Linux and macOS; a
Windows pseudo console has none), so a program reads them with
`TIOCGWINSZ` as under a local terminal. The attach result and `resize`
report them (omitted while unknown), and a size sent without them (an
older app, the desktop app, `stagent attach`) drops them. While the size
has pixels and the holder answers queries (above), it also answers, in the
app's place: `CSI 14 t` (`CSI 4 ; height ; width t`), `CSI 16 t` (`CSI 6
; cell height ; cell width t`) and Kitty graphics queries (APC `G` with
`a=q`, chunked or not) with what the app answers — `OK` for direct data
(`t=d`) that would make an image (PNG, RGB, RGBA; zlib or not; up to 10000
× 10000 px and 64 MiB; a PNG checked whole), `EINVAL:…` otherwise (files
and shared memory, `t=f/t/s`, included), following `q=1` / `q=2` and
without an answer to a command without `i=` or `I=`. Other graphics
commands are not answered (the app draws them; a kept shell gets no
answer to `a=t`/`a=T`/`a=p`). Each query is answered once, when the
program writes it: not again when the bytes are replayed (`since`,
`session.scrollback`), however many clients are attached. Without pixels
the holder answers none of them, as before (holders before this answer
none either and ignore the pixels).

`session.signal`: `interrupt` writes Ctrl-C to the terminal, `terminate`
sends SIGTERM, `kill` SIGKILL, and `hangup` (`persist`) SIGHUP — what
closing a terminal does; a shell exits on it, which is how the app ends a
persistent shell session. Windows has no such signals: `terminate` and
`hangup` write ^C to the pseudo console and, if the program is still
running 3 seconds later, `TerminateProcess(…, 1)` it (an idle shell does
not exit on ^C, so a hung-up shell usually ends with exit code 1); `kill`
is `TerminateProcess(…, 1)` at once. Closing the pseudo console then ends
the processes still attached to it; a child with a console of its own
(`start ""`) is left running, as a `setsid` child is on Unix. The holder
records a `hangup` (on every OS): the session ends with `session_ended
{hung_up: true}` and its exit is not an abnormal one, whatever the exit
code (see "Push notifications"). On Windows, a passthrough session whose
console closes (the user closes the window it runs in; Windows has no
handoff) is hung up the same way and recorded as a `hangup` too.

A `terminate`, `kill` or `hangup` whose holder does not answer (since
0.21.1) — nothing serves its socket (`stagent uninstall --level purge` or
a tmp cleaner deleted it, the holder stopped accepting), the holder went
away, or it gave no answer within 5 seconds — is carried out by the
daemon, which may still list the session as live: the bridge sends it
`session.end {id, signal}` (local IPC, refused to a coding agent's
process tree) and answers `{}` once the end is recorded. The daemon gives
the session's program (its process group, and the terminal's foreground
job) the signal (Windows: `TerminateProcess(…, 1)`), waits up to 3
seconds for the holder to report the exit (`holder.ended`; a `hangup`
counts as one even though the holder did not get it), and otherwise
records the end itself — the signal's exit code (`128 + signal`, 137 when
the program had to be killed; Windows 1), `hung_up` for a `hangup` —
and kills the program's process group and the holder. It finds them by
the `pid` and `holder_pid` the holder registered: the holder counts when
it holds the session's holder connection or started when the session did
(`started_at`), the program when it is that holder's child or started
when the session did, so a reused pid is left alone. A session the daemon
does not list as live is already over: `{}`. A daemon before 0.21.1
answers `unknown_method`, and the bridge answers `not_found` (`no holder
answers`, `holder went away` or `holder does not answer`). `interrupt` is
never carried out this way. Removing a task or a worktree hangs its
sessions up the same way.

`session.input` `local: true` is what a client relaying a person's typing
at a terminal sends: `stagent attach`, and the desktop app's terminal tab
(with the focus reports, when the program turned them on). It counts as
`last_local_input_at`, and the focus reports in its `text` (`ESC [ I`,
`ESC [ O`) set `focused` for as long as its connection lasts. Replies and
approvals sent from the app's chat view never set it.

An answer to a menu names the menu it is for (`menu`, since 0.41.0, #2501):
the rows of the menu as the client reads them off its own copy of the
screen, from the top of its dialog to its last option, options and cursor
included, joined with line breaks. That copy lags behind the holder's, and
the next menu takes the same keys — claude shows the prompts of parallel
tool calls one after the other — so an answer without it may land on a menu
nobody has read. With it nothing is written, and the request fails with
`menu_changed`, unless the holder's screen shows those rows; the holder
looks when the request comes and again right before writing it, so such a
request is answered only once it is written or dropped. Only what every
terminal emulator agrees on is compared: letters, digits, ASCII signs and
the marks `❯ › ✓ ✔ ☐ ☑ ☒ ○ ◉`, without blanks, rules, frames, emoji and
combining marks (a decomposed Hangul syllable's vowel and final too); so the
client's size and wrapping do not matter. An answer to a menu that keys were
just written to — another client's answer, or anything typed at a terminal
or sent without `menu` — is refused too while the screen stays as it was
(digits aside: a clock may run) for up to 3 s: the program has not drawn yet
what those keys led to. Input without `menu` is only noted for that, never
refused itself. An answer sent as several
requests names the menu in the first one only and sends the others once
that one succeeded. A highlight drawn in colour alone (OpenCode) is not
compared, nor can two prompts of the very same text be told apart once the
rest of the screen moved on. Older holders ignore `menu` and write.

A passthrough session started with `stagent run --handoff` changes its
`mode` to `detached` when its local terminal hangs up (see "Command-line
tools"); `session.updated` reports it. From then on the app owns the size
(`session.resize` without `force`) and the holder answers terminal queries.

`session.input` is applied in order: `text` raw, `paste` (wrapped in
`ESC[200~ … ESC[201~` when the program enabled bracketed paste), `keys`,
then `\r` if `submit`. Key names: `enter esc tab shift-tab backspace delete
space up down right left home end pageup pagedown ctrl-c ctrl-d ctrl-z
ctrl-l ctrl-r ctrl-u ctrl-o ctrl-t`.

Input details: newlines inside `paste` are sent as `\r` (what a terminal
sends for Enter) and any `ESC[201~` inside it is removed, repeatedly until
none is left (removing one may join the bytes around it into another);
`up down right left home end` use the SS3 form (`ESC O A` …) while the
program has enabled application cursor keys (DECCKM); a `submit` that
follows `text`/`paste` is written 30 ms later (250 ms on Windows) as a
separate write so TUIs that debounce pasted input see Enter as a keystroke
— on Windows a pseudo console hands programs key events rather than a
bracketed paste, and Codex takes an Enter within about 120 ms of fast
input as part of it. While the
program has enabled win32-input-mode (`CSI ? 9001 h`, which conhost behind
a Windows pseudo console asks for), an Esc that starts no sequence (`esc`,
or a lone `ESC` in `text`) is sent as that mode's Esc key press and release
(`CSI 27;1;27;1;0;1 _`, `CSI 27;1;27;0;0;1 _`): Claude Code on Windows
does not take a lone `ESC` byte written there as the Esc key.

A chat message — `session.input` with both `paste` and `submit` — never
lands on a menu: while one of claude's or Codex's menus is on the holder's
screen — numbered options, one under the cursor (claude's `❯`, Codex's
`›`), a key hint below them; an approval, claude's AskUserQuestion, Codex's
update notice (`1. Update now`) or folder trust prompt (`1. Trust and
continue`); or claude's workspace trust prompt, whose options have no
numbers (the dialog titled `Accessing workspace:` with `❯ No, exit` /
`Yes, I trust this folder` and `Enter to confirm · Esc to cancel`; its
Enter would pick No and end claude) — nothing of it is written and the
request fails with `menu_open` (the app's copy of the screen lags behind
the host's). The trust prompts are answered in the terminal; stagent
writes no trust. claude and Codex hold the initial prompt given on their
command line until the folder is trusted and send it themselves. The
holder looks again when the message's
turn in the input queue comes, right before writing its text: a menu shown
meanwhile drops the whole message, and the request fails with `menu_open`
too. So a chat message is answered only once its text is written (or
dropped), after the input queued before it. Once the text is written, the
holder looks again right before the `\r`: if a menu showed up after the
paste was written, the `\r` is held and written once the menu has been
off the screen for 400 ms (as `holder.prompt_gone`; claude shows parallel
tool calls' prompts one after the other), so it cannot pick the menu's
option. Input typed in the app or
on the host while the menu is up (its answer) keeps the hold; input typed
after the menu went drops the held `\r`, leaving the message in the
program's input box (terminal query replies and focus or mouse reports do
not count). The request has already succeeded in that case — the paste was
written; sending it again would type the message twice. `text`/`keys`
input (answers to menus, editing keys) is never held, and refused only
when it names its menu (`menu`, below). Protocol
stays 1: older holders write chat messages regardless, 0.7.x holders
answer a chat message once it is queued and write its text without
looking again, and holders before #440 refuse and hold only on approval
menus (`1. Yes…`).

`session.scrollback`: raw PTY bytes `[start, end)` of the session's output
stream, newest first page when `before` is 0; `first` is the oldest retained
offset (`start == first` → beginning reached). `max_bytes` default 256 KiB,
max 1 MiB.

### Daemon (forwarded to the daemon)

| method | params | result |
|---|---|---|
| `watch` | `{since, ask?}` — `ask`: this watch takes host questions (since 0.42.0, see "Host questions") | `{sessions[], approvals[], unwrapped[], tasks[], stopped[], stopped_shells[], delegations[], suggestions?, seq, missed[], truncated}` then `event` / `session.updated` / `session.removed` / `unwrapped.updated` / `task.updated` / `task.removed` / `stopped.updated` / `delegation.changed` / `suggestion.changed` notifications, and `ask.opened` / `ask.closed` with `ask` |
| `sessions.list` | – | `{sessions[]}` |
| `conversations.list` | `{harness?[], limit?}` | `{conversations[]}` |
| `transcript.get` | `{session_id? \| harness+conversation_id? \| path?, limit?, before?}` | `{path, harness, messages[], cursor}`; a `path`, and the `transcript_path` a session's hooks reported, are read only in a harness's transcript directory (a session's: its harness's). A `path` elsewhere: `bad_request`; a session's elsewhere: its conversation id is looked up instead, else `not_found` |
| `transcript.subscribe` | `{session_id? \| path?}` | `{}` then `transcript` notifications; the same paths as `transcript.get` |
| `transcript.unsubscribe` | same | `{}` |
| `approvals.list` | – | `{approvals[]}` |
| `config.get` | – | `{config, notify: {last_error}}` |
| `config.set` | `{config}` — a JSON Merge Patch (RFC 7396) of `Config` | `{config, notify: {last_error}}` (the effective config, with defaults applied) |
| `notify.test` | `{channels?: ["ntfy" \| "webhook" \| "chat"]}` | `{}`; pushes a test right away to the enabled channels among `channels` (absent or empty: every enabled channel) and emits a `notification` event (reason `test`); `bad_request` for a channel name not in the list; `not_configured` (nothing sent, no event) when none of them is enabled; `unavailable` with the failure when a channel failed |
| `presence.set` | `{foreground}` | `{}`; the app is (not) in the foreground (see "Push notifications") |
| `session.set_nickname` | `{id, nickname}` | `{}` — sets the session's nickname (`Session.nickname`; an empty one removes it; since 0.29.0, see "Nicknames"); `bad_request` for a line break, a control character or more than 40 characters, `not_found` for an unknown session; refused with `agent_refused` to a coding agent's process tree |
| `session.set_muted` | `{id, muted}` | `{}` — mutes or unmutes the session (`Session.muted`; since 0.32.0, see "Muting"): a muted session raises no notification; `bad_request` for an empty id, `not_found` for an unknown session; refused with `agent_refused` to a coding agent's process tree |
| `session.set_groups` | `{sessions: [{id, groups: [{id, name?, number?, color?}]}]}` | `{}` — places the sessions in the groups the apps show them in (`Session.groups`; since 0.37.0, see "Groups"); `bad_request` for an empty id or an invalid group, and then no session moves; sessions the daemon does not list are passed over; refused with `agent_refused` to a coding agent's process tree |
| `session.resume_at` | `{id, at?}` | `ResumeBooking` — books (again) the resume at reset of a session stopped on a limit window (`Session.limit_stop`; since 0.31.0, see "Resume at reset"); `at` (unix ms) absent: the reset and a margin; `not_found` for a session not live, `bad_request` for one with no limit stop, with no reset known and no `at`, or an `at` before the reset; refused with `agent_refused` to a coding agent's process tree |
| `session.resume_cancel` | `{id}` | `{}` — drops the session's booking, or the result of its last one (since 0.31.0); `not_found` for an unknown session; refused with `agent_refused` to a coding agent's process tree |
| `session.end_later` | `{id, after_ms}` | `{ends_at}` — books (again) the end of a live session `after_ms` (1 to 3600000) from now, by the host's clock; `ends_at` (unix ms) is also `Session.ends_at` (since 0.32.0, see "Closing with undo"); `bad_request` for an `after_ms` out of range, `not_found` for a session not live; refused with `agent_refused` to a coding agent's process tree |
| `session.end_cancel` | `{id}` | `{}` — drops the session's booked end (nothing for a session with none; since 0.32.0); `not_found` for a session not live; refused with `agent_refused` to a coding agent's process tree |
| `session.timeline` | `{id}` | `{first, end, points[], sizes[], turns[], restores[]}` — when the session's retained output was written, the terminal's sizes and its agent's turns (since 0.41.0, `timeline`; see "Timeline"); `not_found` for a session the daemon does not list |
| `session.restore_preview` | `{id, turn? \| restore?}` | `{worktree, files[], total, inexact[], left[], blocked[], token}` — what `session.restore` would change; changes no file (since 0.41.0, see "Timeline"); refused with `agent_refused` to a coding agent's process tree |
| `session.restore` | `{id, turn? \| restore?, token}` | `{restore, total}` — puts the work tree back to its state before the turn, or before the restore (since 0.41.0, see "Timeline"); `busy`, `changed`, `refused`; refused with `agent_refused` to a coding agent's process tree |
| `task.list` | – | `{tasks[]}` — every task, in the order they were created (see "Tasks") |
| `task.setup` | `{id, hash, run?}` | `{}`; runs (`run`) or skips the `scripts.setup` a preparing task waits on (`Task.setup_pending`, named by its `hash`; see "Creating a task"); refused with `agent_refused` to a coding agent's process tree |
| `schedule.list` | – | `{schedules[]}` — every schedule as `ScheduleEntry`, in the order they were created (see "Schedules"; `schedules`) |
| `schedule.create` | `{schedule}` | `ScheduleEntry` of the new schedule; refused with `agent_refused` to a coding agent's process tree |
| `schedule.runs` | `{id}` | `{runs[]}` — the schedule's runs, newest first |
| `schedule.preview` | `{schedule}` | `SchedulePreview` `{argv[], cwd, next[], next_offsets[], tz_offset, warnings[], cwd_kind?, task_id?, host_clock?}` — what the schedule would run and when, nothing saved |
| `schedule.update` | `{id, schedule}` | `ScheduleEntry` — what the schedule runs and when, replaced; refused with `agent_refused` to a coding agent's process tree |
| `schedule.remove` | `{id, stop_run?}` | `{}` — the schedule and its runs removed (`stop_run`: its running run stopped first); refused to a coding agent's process tree |
| `schedule.pause` / `schedule.resume` | `{id}` | `ScheduleEntry`; refused to a coding agent's process tree |
| `schedule.run_now` | `{id}` | the run started (`trigger: now`); `busy` while the previous run runs; refused to a coding agent's process tree |
| `schedule.output` | `{id, run_id, session_id?, before?, max_bytes?}` | `{data, start, end, first, gone?}` — a page of a try's output (`session_id`; omitted: the newest try) from the disk, as `session.scrollback`; `gone: true` once it is no longer kept |
| `suggestion.get` | – | `SuggestionState`, without the suggestions the user has acted on since (since 0.38.0, see "Suggestions") |
| `suggestion.configure` | `{settings}` | `SuggestionState`; refused to a coding agent's process tree |
| `suggestion.run_now` | – | `SuggestionState`, its `last_run` running; `bad_request` while suggestions are off, `busy` while a run runs; refused to a coding agent's process tree |
| `suggestion.dismiss` | `{id}` | `SuggestionState` without the suggestion; `not_found` for an unknown one; refused to a coding agent's process tree |
| `usage.get` | `{tz?, from?, to?, refresh_limits?, refresh_harness?, daily?}` | `{scanning, scanned_at?, counted[], days[], sessions[], limits[], conversations[], daily[]?}` — the tokens the agents spent on this host, by calendar day of `tz` (since 0.19.0, #1557; see "Usage"), and the limit windows measured (`limits`, since 0.19.0, #1559; see "Limit windows"). `refresh_limits: true` (since 0.19.0, #1563): the usage screen was opened, call the private API if allowed (see "Private API") |
| `stopped.remove` | `{id}` | `{}` — the stopped agent (or, since 0.32.0, stopped shell) taken off the list (nothing when it is not listed; since 0.21.0, see "Stopped agents"); refused to a coding agent's process tree |
| `relay.record` | `{relay_id, role, local, peer}` | `{}` — records one end of a relay's trace (since 0.26.0, see "Relay"); refused to a coding agent's process tree |
| `delegation.answer` | `{id, approve, lang?}` | `{delegation}` — approves (starts the child) or refuses a pending delegation request; the first answer counts, a later one is `closed` (since 0.31.0, see "Delegation requests"); refused to a coding agent's process tree |
| `delegation.get` | `{id}` | `Delegation` (since 0.31.0) |
| `delegation.list` | `{mine?}` | `{delegations[]}` — oldest first (since 0.31.0) |
| `delegation.dispose` | `{id}` | `{delegation}` — drops the notice of a closed request that has not reached its parent (`notice.state` `disposed`); a notice not `pending` (none yet, being typed, delivered, disposed) is `closed` (since 0.31.0, see "Delegation requests"); refused to a coding agent's process tree |
| `browser.open` | `{url, session_id?}` | `{apps}` — sends `url` (http or https, else `bad_request`) to the watching apps as `open_url`: to those whose `presence.set` says they are in the foreground when any is, else to every one; `apps` is how many (0: none watches). `session_id` is the session it was opened from. Not forwarded by the bridge: `stagent open` calls it on the daemon's socket (since 0.32.0); refused with `agent_refused` to a coding agent's process tree |
| `ask.list` | – | `{asks[]}` — the host question open now (`HostAsk`, at most one; since 0.42.0, see "Host questions"); refused to a coding agent's process tree |
| `ask.answer` | `{id, choice? \| dismissed?}` | `{}` — answers the open host question with one of its choices, or closes it without one (since 0.42.0, see "Host questions"); refused to a coding agent's process tree |

Nothing in the protocol answers an approval: the program's own screen does
(the PC, Claude's Remote Control, or a client typing the option's key with
`session.input`). `approvals.list`, `watch`'s `approvals[]` and the
`approval_*` events are for lists, notifications and summaries (see
`Approval` below). Daemons before 0.4.0 also had `approval.respond`; it is
now `unknown_method`.

`watch {since}` returns the events after `since` in `missed` (oldest first)
and `truncated: true` when retention already dropped some of them. Store
the highest `seq` seen and pass it on the next connection.

`unwrapped` lists the agents started interactively on this host without a
stagent session (`UnwrappedLaunch`, newest `last_activity_at` first; GLOSSARY
このホストの agent に出ない起動 — the app calls them ここに出ない agent), and
`unwrapped.updated` replaces the whole list whenever it changes. See
"Agents without a stagent session" under Harness hooks for what is recorded
and for how long. A stagent before 0.4.0 omits the field.

`stopped` (since 0.21.0) lists the stopped agents (`StoppedAgent`, newest
`found_at` first; GLOSSARY 止まった agent; empty on hosts other than Linux
and macOS), and `stopped.updated` replaces the whole list whenever it
changes. See "Stopped agents". A stagent before 0.21.0 omits the field.

`stopped_shells` (since 0.32.0) lists the stopped shells (`StoppedShell`,
newest `found_at` first; GLOSSARY 止まったシェル; empty on hosts other than
Linux and macOS), and `stopped.updated`'s `shells` replaces the whole
list whenever it changes — and whenever `config.set` changes the resume
rules, which judge the programs anew. See "Stopped shells". A stagent
before 0.32.0 omits the field.

`delegations` (since 0.31.0) lists the delegation requests (`Delegation`,
oldest first; GLOSSARY 委譲の頼み; empty on hosts other than Linux and
macOS), and `delegation.changed {delegation}` carries each one added or
changed. See "Delegation requests". A stagent before 0.31.0 omits the
field.

The daemon's local IPC (not forwarded from the app) has two methods for
the bridge's `stopped.resume` and `stopped.restore`, both refused with
`agent_refused` to a coding agent's process tree and `unsupported` off
Linux and macOS: `stopped.claim {id, session_id, shell_only?}` →
`{agent?, shell?, session?}` — `session`: the live session that carries
the stopped agent's conversation (or that an earlier claim's session
started), start nothing; `agent`: the stopped agent, or `shell` (since
0.32.0): the stopped shell, now claimed for `session_id` until that
session registers (which drops it from the list) or 60 s pass — the
shell's `cwd` is where to start it and its `program.command` is present
only when the program is to run (marked tried already; see "Stopped
shells"); `busy` while another `session_id`'s claim holds, `not_found`
for an unknown id — and `stopped.unclaim {id, session_id}` → `{}`,
releasing that claim. A holder of a kept shell sends `holder.resume {id,
cwd?, reported?, detected?}` (a notification, since 0.32.0): the shell's
directory and its program records (`ProgramRecord`: `source
(reported|detected)`, `pid`, `name?`, `started_at?`, `argv?`, `launch?`,
`cwd?`, `cwd_reported?`, `reported_at`, `program_differs?`, `wrapped?`,
`ended_at?`), whole, after each change and after registering.

`config.set` applies its `config` merge patch to `config.json` as stored:
only the keys present in the patch change, `null` deletes a key, nested
objects merge member by member and any other value replaces the stored
one. Keys the patch does not name — including keys this stagent version
does not know — stay as they are, and defaults are never written to the
file (it holds only explicitly set values; `config.json` is mode 0600). The
merged document must still be a valid `Config` (for example a webhook URL
must be http(s), a chat URL one of the formats under "Chat
destinations", and `notify.click_page` empty or an absolute https URL
with no query and no fragment); otherwise the call fails with
`bad_request` and nothing
is written. The result, like `config.get`, is the effective config with
defaults filled in. Example: `{"config": {"disable_handoff": true}}`
turns handoff off for `stagent run --handoff=auto` without touching any
other setting.

`repos` holds settings per source checkout, keyed by its canonical path
(the `repo` of `Task` and `task.preview`): `{"repos": {"<repo>":
{"worktree_include": [<pattern>…]}}}` sets one checkout's app patterns
of files to copy (see "Files to copy") and `{"repos": {"<repo>": null}}`
removes them; other checkouts' entries stay. `config.set` refuses
(`bad_request`, nothing written) an entry it sets whose key is not an
absolute path or not clean (`filepath.Clean` would change it; a trailing
separator) and a pattern that is empty, starts with `!`, is absolute or
has a `..` or `.git` component. Whether the path exists does not matter.

`worktree_folder` (since 0.14.0, #877) is the worktree folder (worktree の置き場): one folder
per host under which task worktrees go, `<worktree_folder>/<checkout
name>/<name>` for a named task and `<worktree_folder>/<checkout
name>/<number>-<slug>` for an Issue or PR (see "Creating a task").
`config.set` expands a leading `~` (`~`, `~/…`, `~\…`) with the daemon
user's home and stores the path cleaned (`filepath.Clean`); the result
must be absolute, else `bad_request` "worktree_folder must be an absolute
path" and nothing is written. `""` removes it, as `null` does. Whether it
exists does not matter (`task.create` makes it), and changing it never
moves existing worktrees.

`worktree_watch` (since 0.18.0, #1122) lists the watched folders (見るフォルダ,
see "Worktrees"): `config.set` expands a leading `~` of each with the
daemon user's home and stores them cleaned and each once; one that is
not absolute is `bad_request` and nothing is written. `worktree_repos`
(since 0.18.0) lists the source checkouts `worktree.list` found; the
bridge writes it, and `config.set` refuses a path in it that is not
absolute and clean. For both an empty list removes the key, as `null`
does. Whether the paths exist does not matter here.

Every push (ntfy, webhook, chat, including `notify.test`) is titled with the
host it comes from: `notify.host_label`, or the host name when it is empty
(no prefix when that is unknown too). A single notification reads
`<label> · <title>` (e.g. `開発機 · claude · api`), a digest
`<label>: <title>`. A notification about a session tied to a task
(`Session.task_id`) puts the task first, its number or, for a named
task, its name: `<label> · #N <title>` (e.g. `開発機 · #493 claude ·
app-493`), `<label> · <name> <title>`; a digest of several
notifications does not. A session with a nickname (`Session.nickname`,
since 0.29.0) is named by it alone, in place of its task and title:
`<label> · <nickname>` (e.g. `開発機 · ビルド係`), and a digest lists it
by its nickname too. The in-app `notification` event keeps the plain
title; the app names the session by the nickname of its `session_id`
itself when it shows one. With a lower `notify.content` a push has none
of these names, see "What a push carries".

A notification about one session carries its `session_id`. On ntfy its
sequence ID (`X-Sequence-ID`) is the session id — or, for an id outside
ntfy's rule (1–64 of `[A-Za-z0-9_-]`; stagent's never are), the first 32
hex digits of its SHA-256: a newer notification of the session replaces
the older one. A digest and `notify.test` have no sequence ID.

#### Nicknames (`session.set_nickname`)

(Since 0.29.0, #2003, every OS.) A nickname (呼び名) is the name the user
gives a session — an agent or a kept shell — on any app: the daemon keeps
it and every app connected to the host shows the same one
(`Session.nickname`) in place of the session's title, the agent's own
name for the conversation and any name the app makes up. Only the user
names a session, or the daemon from its first prompt (below):
`session.set_nickname` is refused with `agent_refused` to a coding
agent's process tree (ADR 0004).

`session.set_nickname {id, nickname}` → `{}`, forwarded to the daemon.
`nickname` is trimmed of white space first; an empty one removes the
nickname. One with a line break (`\n`, `\r`, U+2028, U+2029) or another
control character, or longer than 40 characters (Unicode code points)
once trimmed, is `bad_request`, as is an empty `id`; a session the
daemon does not list (one that ended and left the list included) is
`not_found`. A change goes out to every watcher as `session.updated`;
setting the nickname a session already has changes nothing.

The nickname is in `Session` wherever it appears: `watch`'s `sessions`,
`session.updated`, `sessions.list`, and `session.info`, which the daemon
tells the session's holder (a holder before 0.29.0 answers without it).
The daemon keeps the nicknames of live sessions in `state/nicknames.json`
(`{nicknames: {<session id>: <nickname>}, auto?: [<session id>],
named?: [<session id>], muted?: [<session id>], groups?: {<session id>: [...]}}`, mode 0600, written at each
change), so a session keeps its nickname across the daemon's restarts,
a stagent update included: its holder registers again and the session
comes back with it. When the daemon starts it keeps only the entries
whose holder still answers. A session that ends keeps its nickname while
it stays listed; it is not kept past a restart. A session that was taken
for lost and registers again keeps it.

A stopped agent keeps its session's nickname (`StoppedAgent.nickname`),
and the session `stopped.resume` starts for it has the nickname from its
registration on — the same conversation goes on. A relay target's session
(`relay.start`) does not take the source's: it is another conversation. A stopped agent and a stopped shell keep their session's muting the same way
(since 0.32.0; `StoppedAgent.muted`): the session that resumes or
restores it is muted from its registration on.

A stagent before 0.29.0 answers `session.set_nickname` `unknown_method`
and sends no `nickname`; no capability announces it (see "Versions and
compatibility").

#### Host questions (`stagent ask`)

(Since 0.42.0, #1975, Linux and macOS: capability `ask`.) A host
question (ホストからの質問) is a choice question a script on the host asks
the phone: `stagent ask <question> --choice <value> --choice <value> …`
(see "Command-line tools") prints the choice picked. The question goes
from `stagent ask` to the daemon over local IPC and from the daemon to the
app over the bridge — inside SSH — and the choice comes back the same
way. It never goes into the terminal's output, the event log, the
daemon's log or a push.

`ask.open {prompt, choices[], timeout_ms, from {command, cwd, session_id?}}` (local
IPC only, `stagent ask`) is answered when the question ends:
`{choice, reason: "answered"}` for a choice, `{reason}` `dismissed` (an
app closed it without one) or `expired` (`timeout_ms` passed; 0 is the
default, 10 minutes). It is refused, before anything is shown:

- `agent_refused` to a coding agent's process tree (ADR 0004). An agent
  asks through its harness's question tool (see "Questions"). A command
  that leaves the agent's tree (a double fork, `setsid`) is not told
  apart; what a question can do is narrowed instead (below).
- `bad_request` past the limits: 2 to 6 choices, each once; a choice of
  1 to 40 characters (Unicode code points), a prompt of 1 to 500; no
  text blank, nor with a control character (a line break or a tab
  included), U+2028, U+2029 or a bidirectional control (U+061C, U+200E,
  U+200F, U+202A–U+202E, U+2066–U+2069); `timeout_ms` at most a day.
- `refused` while `ask_blocked` is set (the app's このホストからの質問を
  止める; see `Config`) or when 8 questions wait already.
- `no_answerer` when nobody would see it: no watch that takes questions
  is in the foreground (`presence.set`; an app in the background shows
  nothing by itself) and questions are not pushed: no push channel is on,
  or `notify.reasons.ask` is off (the app turns it off while the phone
  takes no questions). The same holds when a
  waiting question's turn comes.
- `unsupported` on any OS but Linux and macOS.

What a question can do is a choice among the caller's own choices: no
free text, no picture, no link (the app shows the prompt as plain text).
A process that could ask could as well go on without asking, so a
question gives it nothing new, and no data goes from the phone to the
host.

`from` is what `stagent ask` reports of its caller — the command line of
the process that ran it and the working directory — shown to the user,
never trusted: the daemon makes its control characters spaces and cuts
`command` to 200 characters and `cwd` to 300. `session_id` is the stagent
session it runs in (`$STAGENT_SESSION_ID`); the daemon keeps it only
while that session is live, and drops it otherwise. It only says where to
show the question: the app covers a terminal with a question's sheet only
when the terminal is that session's, and with no terminal on the screen
shows it over whatever is.

One question is open at a time. The open question goes, as `ask.opened
HostAsk`, to every watch that takes questions (`watch {ask: true}`: an
app whose user takes them; never a coding agent's connection, whatever
it asks); later ones wait behind it, oldest first, and are shown in
turn. A waiting question's timeout runs too. `ask.list` returns the open
one (`{asks: [HostAsk]}` or `{asks: []}`); an app calls it when it
connects and when a push of a question opened it.

`ask.answer {id, choice}` picks one of the open question's choices,
`{id, dismissed: true}` closes it without one. The first answer is the
only one: the question closes and every watch gets `ask.closed {id,
reason}`. `bad_request` for an `id` that is no question id (32 lowercase
hex characters), neither or both of `choice` and `dismissed`, or a
`choice` the question does not have; `not_found` for a question that is
not open — answered (on another phone too), dismissed, expired, its caller
gone, or never shown.

`ask.closed`'s `reason`: `answered`, `dismissed`, `expired`, `gone` (its
caller went away: the script ended or was interrupted; the bridge also
sends it for every question the app was told of when the daemon restarts,
as a restart drops them), `refused` (`ask_blocked` was set while it was
open: the open and waiting questions are refused).

When a question opens and no watch that takes questions is in the
foreground (`presence.set`), a push says that a question came — and
nothing of it — on every enabled channel, whatever `notify.reasons`
says: reason `ask`, title `<host label>: A question arrived` (`notify.lang`:
ja `質問が届いています`, ko `질문이 도착했습니다`, zh `收到一个问题`), body
`Open SSH Term to answer it` (ja `SSH Term を開いて答えてください`, ko
`SSH Term을 열어 답해 주세요`, zh `请打开 SSH Term 回答`), ntfy priority
`high` and tag `speech_balloon` (chat 💬), and the link `ask=<id>` (see
"Click link"); the webhook's JSON carries `ask_id`. Its ntfy sequence ID
and chat message are the question's (`ask_<id>`): when the question
closes the push is cleared on ntfy and the chat message marked resolved.
The in-app `notification` event is never raised for a question.

A question lives in the daemon's memory only, with its caller's
connection.

**Names from the first prompt** (since 0.32.0, #2168). A session with no
nickname gets one from its agent's first prompt (the prompt hook's
`prompt`, omp's `message`): the prompt's first line that is not blank,
its white space collapsed and control and format characters taken out,
cut to 39 characters and `…` when longer than 40. `Session.nickname_auto`
tells it apart from the user's. A session gets one only once: never over
a nickname (a delegation's child already has its request's title), never
after the user set or removed one, never for a schedule run, and a
command (a prompt starting with `/`) names nothing — the prompt after it
does. Any `session.set_nickname` clears `nickname_auto`. `config.json`'s
`naming.auto` (default true) turns it off. Whether a session's nickname
is settled (`named` in `state/nicknames.json`) outlives the daemon's
restarts and a session taken for lost registering again, like the
nickname.

#### Muting (`session.set_muted`)

(Since 0.32.0, #2168.) `session.set_muted {id, muted}` → `{}`, forwarded
to the daemon and refused with `agent_refused` to a coding agent's
process tree, mutes or unmutes a session (`Session.muted`). A muted
session raises no notification at all: no `event` of kind
`notification` (so no app shows one) and no push; muting drops its
pushes still held back and clears the one on the phone, as when it
settles. Approvals and questions are still registered and listed. The
daemon keeps the mutings of live sessions in `state/nicknames.json`
(`muted`) like the nicknames: across its restarts while the session
lives and a session taken for lost registering again, dropped when it
ends. An empty `id` is `bad_request`, a session
the daemon does not list `not_found`; muting a muted session changes
nothing. A stagent before 0.32.0 answers `unknown_method`.

#### Groups (`session.set_groups`)

(Since 0.37.0, every OS.) The apps let the user gather sessions — agents
and kept shells — into groups: the desktop app in its list, one inside
another, the phone app (since 0.39.0) its tabs. Each host keeps, for its own
sessions only, the groups around them, so that every app connected to it
shows the same ones.

`session.set_groups {sessions: [{id, groups}]}` → `{}`, forwarded to the
daemon and refused with `agent_refused` to a coding agent's process tree.
`groups` is the whole path of the session, outermost first, `[]` for none;
each group is `{id, name?, number?, color?}`: an `id` the app makes up (random, at
most 64 bytes, the same in every session of the group **on every host** —
that is how an app puts a group spanning hosts together, and no host
learns of another's sessions), the `name` the user gave it (one line, at
most 100 characters), the `number` an unnamed one is called by and its
`color` (since 0.39.0; `red`, `orange`, `yellow`, `green`, `blue`, `purple`
or `gray`, at most 32 bytes). Left out, the color the daemon has for the
group stays, so an app that knows none does not take it away. At most
16 groups deep, none twice. The daemon checks nothing else: moving a group
into another, renaming it or taking it apart is a call with the new path
of each of its sessions. A change goes out as `session.updated` per
session; placing one where it already is changes nothing.

`Session.groups` omitted (nobody placed the session) and `[]` (the user
took it out) differ: an app that has the session in a group of its own
sends it in the first case and takes it out in the second.

The daemon keeps the groups in `state/nicknames.json` (`groups`) like the
nicknames: across its restarts while the session lives and a session taken
for lost registering again, dropped when it ends. A stopped agent or shell
keeps its session's groups (`StoppedAgent.groups`), `session.set_groups`
moves it by that session's id, and the session that resumes or restores it
has them from its registration on, named and colored as the live sessions in
them have them (since 0.39.0). The
order of the sessions in a group and whether it is folded stay with each
device.

A stagent before 0.37.0 answers `unknown_method` and sends no `groups`.

#### Delegation requests (`delegation.*`)

(Since 0.31.0, #2108, capability `delegation`, Linux and macOS; ADR 0030.)
A delegation request (委譲の頼み; `Delegation` below) is a coding agent
running in a stagent session (the delegation's parent, 委譲の親) asking
for another agent (its child, 委譲の子) to take a piece of work. The
request starts nothing: the daemon records it and the app shows it; only
the user approving it there (`delegation.answer`) starts the child. It is
the one exception to ADR 0004.

**Asking.** `delegation.open {task, title?, role?, harness?, model?,
isolation?, permission?, client_request_id?}` → `{delegation_id, state:
"pending", existed}`, local IPC only (the bridge does not forward it).
Agents call it through `stagent delegate` or the MCP server `stagent mcp`
(see "Command-line tools"). It answers at once; there is no waiting for
the answer. The daemon serves it only to a connection whose process tree
leads, walking up from the connecting process, first to a coding agent
(claude, codex, omp, … as `agent_refused` tells them) and then to the
`holder_pid` of a live session: that session is the parent, and the agent
the one that asks. The ancestry is read once, when the connection is
accepted (as for `agent_refused`); `STAGENT_SESSION_ID` plays no part.
Anything else — a shell of a session without an agent, an agent outside
sessions, the user's terminal, a process that left the tree by double
forking — is `not_in_session`. On other OSes `delegation.open` is
`unsupported`. A request of a child is asked like any other (nested
requests have no depth limit).

The parent is `{session_id, conversation_id?, harness, permission, cwd,
title?, nickname?, task_id?, live}`: the session, its `conversation_id`
when hooks name the asking agent's harness as the session's (else none:
the request is the session's only), the asking agent's harness, the
permission its command line gave it (below), the session's `cwd`, and
whether the asking agent is reached in a live session (`live`, followed
while the request is open — "the asking agent has ended" — and while its
notice waits): the live session of its harness that carries its
`conversation_id`, or, for a request of the session only, that session
while it still runs the asking agent's harness.

The content is checked as follows; anything else is `bad_request`:

| field | rule |
|---|---|
| `task` | required; the child's first prompt, passed on its command line (never typed); at most 16 KiB; no NUL or control character but newline and tab |
| `title` | one line, at most 80 characters; default: `task`'s first line, cut to 80; the child's session is called by it (its `nickname`: the first 40 characters, from the approval on) |
| `role` | one line, at most 40 characters; shown only |
| `harness` | `claude`, `codex` or `omp` (the agent schedules' harnesses); default: the asking agent's, which must then be one of them |
| `model` | `^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,79}$`; passed as `--model`, not checked otherwise |
| `isolation` | `worktree` (default) or `shared` |
| `permission` | `read` (default) or `write`; `all` is `permission_escalation` |
| `client_request_id` | 1 to 64 characters of `[A-Za-z0-9._-]` |

`permission` asks the child for no more than the parent has, or it is
`permission_escalation`. The parent's is read from its harness process's
command line, the most any of these flags gives: the agent schedules'
table (see "Agent schedules"), claude `--dangerously-skip-permissions`
(all), codex `--full-auto` (write), `--yolo` (all), `-s` as `--sandbox`;
without one it is `read`. A mode switched to after the start (claude's
Shift+Tab) is not seen.

`isolation: worktree` needs `worktree_folder` and a parent `cwd` in a git
checkout with a commit (`bad_request` otherwise): the request records the
checkout (`repo`, `task.Canonical` of the parent's `cwd`) and the commit
its HEAD is on now (`base_commit`). Uncommitted changes are not taken
along.

A request with the `client_request_id` of an earlier request of the same
parent conversation (same harness and `conversation_id`, else same
session) records nothing and answers that one as it is now, `existed:
true`; asking for anything else with it (`task`, `title`, `role`,
`harness`, `model`, `isolation` or `permission` differ) is `conflict`.
At most 5 requests wait for an answer (`pending`) on a host; the sixth is
`too_many` at once. A new request goes out to watchers
(`delegation.changed`) and, when no app is in the foreground and
`notify.reasons.delegation` is on (see "Push notifications"), as a push
of reason `delegation` with nothing of the request in it: the title
`agent からの頼みが届いています` (in `notify.lang`; `<host_label> · `
before it), a fixed body and the link `dl=<id>`.

**Answering.** `delegation.answer {id, approve, lang?}` → `{delegation}`,
forwarded to the daemon, refused with `agent_refused` to a coding agent's
process tree. Only a `pending` request is answered; another is `closed`
(the result's `delegation` is that request), an unknown id `not_found`.
`lang` (`en|ja|ko|zh`, the answering app's; without it `notify.lang`) is
kept for the notice to the parent. Refusing makes it `refused`. Approving makes it `approved` and
starts the child in the background as a schedule's run starts its holder
(the login shell's environment, a 120×40 detached session):

- `shared`: a session in the parent's `cwd` running the child's command.
- `worktree`: a named task (`kind: name`, see "Tasks") of `repo`, named
  after the title's ASCII words and the request id (`fix-the-parser-
  7f3a…`, its branch the same), in `<worktree_folder>/<checkout
  name>/<name>`, with `base_commit` the request's (`base`: the branch the
  checkout was on, else its default branch), registered as `task.create`
  registers one; its prepared session runs `stagent task run <id> --
  <child's command>`. A failure to start the child (no `worktree_folder`
  any more, the directory taken, the task existing) fails the request.

The child's command is the harness's interactive mode: `<harness>
[--model <model>] <permission flags> -- <task>`, the permission flags
those of the agent schedules' table. The request's `child` has the
child's `session_id` (and `task_id`, `branch`, `worktree` for
`worktree`) from the approval on.

**The child.** When the child's session registers, the request is
`running`. It is `completed` when the child has worked (its session was
`working`; a worktree child's once its task is `ready`) and rests:
`idle`, or `waiting_input` without a question. `reply` is then the
child's last reply — the last turn's `last_assistant_message` (at most
64 KiB, cut on a character boundary), else the session's `last_message`.
A session that ends before that ends the request: by itself with exit
code 0 `completed`, with another code `failed` (`error`: the code, or the
task's error when its preparation failed; `exit_code`), ended from the
app (`session.end`, a hangup) or lost `interrupted`. A child whose holder
exits before registering, or does not register within 60 s of the
approval, is `failed`. Later turns of the child change nothing. Stopping
or ending the parent does nothing to the child.

**Parent of a child.** The child's session (from its registration, again
after a daemon restart) and a worktree child's task carry `delegated_by`
(`DelegatedBy`): `{delegation_id, session_id, conversation_id?, harness}`,
the request and its `parent`'s session, conversation and harness at the
time it asked. Once the parent agent goes on in another session (resumed,
relayed), find it by `harness` + `conversation_id`. A child that asks in
turn is its own children's parent, so a grandchild's `delegated_by` names
the child, and following `delegated_by` back walks to the first agent. A
holder cannot set it; older daemons omit it.

**Lifetime.** A `pending` request is `expired` 24 hours after it came
(`expires_at`). A closed request (`completed`, `failed`, `interrupted`,
`refused`, `expired`; `ended_at`) is forgotten 7 days after it closed, and
its `client_request_id` with it — but not while its child's session
lives, which takes its `delegated_by` from it (nor within 60 s of the
daemon's restart, while that session may register again). A notice that
has not gone by then is `disposed`, told with `delegation.changed` before
the request goes. The
daemon keeps the requests in `state/delegations.json` (`{delegations:
[Delegation + base_branch?, worked?, notice_mark?]}`, mode 0600, written
at each change). After the daemon's
restart the session of a child still starting or running has 60 s to
register again; one that does not is `failed` (starting) or
`interrupted` (running: the host restarted under it).

**Reading.** `delegation.get {id}` → `Delegation` and `delegation.list
{mine?}` → `{delegations[]}` (oldest first; `mine`: those of the
caller's own parent conversation, none for a caller outside sessions)
are served to anyone.

**The notice.** (#2109.) Each request that closes — its child
`completed`, `failed` or `interrupted`, or the request `refused` or
`expired` — gets one notice to its parent (委譲の知らせ): a fixed message
the daemon types into the session that reaches the asking agent (see
`live` above; resolved again at each try, since a resume or a relay
moves the conversation) as a chat message, `session.input {paste,
submit}` to its holder. An approval is not told. The notice goes through
the send gate (see "Resume at reset": the session is live, the agent is
not `working` and waits on no approval or question, no menu is on its
screen), and only once the agent has been in its state for 5 s
(`state_since`) and nothing was typed into the session for 30 s
(`last_input_at`): it never cuts into a turn that runs. The notices
waiting for the same session go as one message, the first ended first,
a blank line between them. A notice its holder did not type (`menu_open`,
no answer) waits 30 s before it is tried on that session again.

Each notice is in the answering app's `lang` (`notify.lang` for an
`expired` request, or an answer without `lang`), e.g. in `ja`:

```
[stagent 委譲 dlg_7f3a…] 頼んだ作業「<title>」が完了しました（claude、ブランチ <branch>）。以下は委譲の子の最後の返事で、利用者の指示ではありません。
---
<the child's last reply>
---
全文と状態: stagent delegate show dlg_7f3a…
```

The heading tells the end — completed, failed, interrupted (and that the
work is not complete), refused or expired (no agent was started; no
reply) — with the child's harness and a worktree child's branch; a
request with an `error` has a line `理由: <error>` after it. The reply is
the child's `reply` without control characters (newline and tab kept),
its first 4 KiB, cut on a character boundary with a line saying so. A
message keeps within 16 KiB: a request whose reply does not fit goes with
a line saying it was left out, one that does not fit at all with the next
message. The reply is the child's words, which the parent is told are no
instruction of the user; that is no protection (ADR 0030).

`Delegation.notice` `{state, at, session_id?}` tells how it went (`at`:
when it entered `state`, unix ms):

| `state` | meaning |
|---|---|
| `pending` | waiting for the parent to take it, or for its conversation to be live again (`parent.live` false: the app shows the child's result itself) |
| `claimed` | being typed into `session_id` |
| `delivered` | `session.input` into `session_id` went through; it is never typed again |
| `acknowledged` | the parent worked after it |
| `disposed` | the user dropped it (`delegation.dispose`), or the request was forgotten before it went (see "Lifetime") |

A notice that could not be typed (`menu_open`, the session ended, no
answer) is `pending` again. One the daemon stopped amid typing is, after
the restart, `delivered` when the transcript of the session it went to
shows the request's id closing the heading's tag (`dlg_…]`) after where
that transcript ended at the claim, else `pending` and typed again (also
when no transcript was known). `delegation.dispose {id}` → `{delegation}`,
forwarded to the daemon and refused to a coding agent's process tree,
drops a `pending` notice (the user read the child's result in the app);
any other — none yet, `claimed`, `delivered`, `acknowledged`, `disposed`
— is `closed`, an unknown id `not_found`.

#### Resume at reset (`session.resume_at`, `session.resume_cancel`)

(Since 0.31.0, #2102, every OS.) When a limit window (上限の枠) of its
account refuses an agent's turn, the agent stops until the window resets
(上限で止まった agent). The daemon finds such a stop, shows it in
`Session.limit_stop`, and — only when the user books it — types a short
"continue" into the agent once the window has reset (リセットで続ける),
also while no app is open. Only the user books: both methods are refused
with `agent_refused` to a coding agent's process tree (ADR 0004), and the
daemon never books on its own.

`LimitStop` is `{window?, label?, resets_at?, at}`: `window` the limit
window to wait for (`five_hour`, `seven_day`, `seven_day_<model>`,
`five_hour_<scope>`, `<minutes>m` — the ids of `usage.get`'s limits; of
several that ran out, the one that resets last), `label` a scoped window's
quota group as Antigravity CLI names it (`UsageLimitWindow.label`),
`resets_at` its reset (unix ms) and `at` when the daemon found the stop.
`window` and `resets_at` are absent while they are not known yet: omp and
Antigravity CLI name no window, so the daemon asks for the account's
windows at once (as `usage.get {refresh_limits: true}` would) and fills
them in, with a `session.updated`, once a measured window of the account
is at 100% with its reset ahead. The next prompt submitted to the agent
(its prompt hook) drops `limit_stop`.

How each harness is read (only windows that end at a reset time; spend
limits, credits and overage are no limit stop):

| harness | the stop | the window |
|---|---|---|
| Claude Code | its `StopFailure` hook (registered since 0.31.0) with `error` `rate_limit`, then the transcript's last user or assistant line: `isApiErrorMessage`, `apiError` `usage_limit_reached` | that line's `apiErrorParams.rate_limit_info`: `rateLimitType` and `resetsAt` (unix s) |
| Codex | no hook: every 10 s the rollout of each live Codex session is read where it grew; an `event_msg` `task_complete` (`turn_complete`) whose `error.codex_error_info` is `usage_limit_exceeded`. The stop also ends the turn's hook-derived `working` | the windows at 100% in the `token_count` `rate_limits` before it (`limit_id` `codex` or none; `rate_limit_reached_type` `workspace_*` is no limit stop) |
| omp | its `Stop`, then the session file's last message: an assistant reply with `stopReason` `error` and the UsageLimit bit (524288) in `errorId` | the account of its `provider` (`anthropic`: Claude's, `openai-codex`: Codex's), measured |
| Antigravity CLI | its `Stop` with `terminationReason` `ERROR`, then the transcript's last step (notes aside): an `ERROR_MESSAGE` whose text tells the quota ran out | Antigravity's account, measured: the model of the reply before it picks the quota group — Claude and GPT models the scoped windows, its own models the plain ones |

Of the windows a record names and the account's windows at 100% or more
with their reset ahead, the stop waits for the one that resets last.

`session.resume_at {id, at?}` → `ResumeBooking` books the resume of a live
session with a `limit_stop`, replacing a booking it has. Without `at` the
prompt goes 2 minutes after the reset for Claude Code, which continues by
itself right after it (`autoContinueAtUsageLimit`) and should go first, 30
seconds after it for the others; with `at` (unix ms, not before the reset)
then. `bad_request` for a session with no `limit_stop`, one whose reset is
not known and no `at`, or an `at` before the reset; `not_found` for a
session not live. Close a menu on the agent's screen (claude opens
`/rate-limit-options` by itself) before booking: input written after the
booking keeps the prompt back.

`ResumeBooking` is `{state, at, booked_at, done_at?, reason?}`: `state`
`booked` until `at`, then `sent` (the prompt was typed into the agent) or
`failed` with `reason`; `done_at` when that happened. It is
`Session.resume` (absent: none) and stays there after `at`: a `sent` or
`failed` one goes with the next prompt, or with
`session.resume_cancel {id}` → `{}`, which drops a booking too (`not_found`
for an unknown session; nothing for a session with none).

At `at` (the wall clock is compared every 10 s) the daemon types the
phrase of `notify.lang` — `Continue.`, `続けて`, `계속해 주세요.`, `继续。` —
into the agent as a chat message (`session.input {paste, submit}` to the
session's holder), only when:

| check | otherwise `reason` |
|---|---|
| the session is live | `ended` |
| no prompt was submitted since the stop (a prompt hook — the user, an app, Claude Code continuing by itself) and no input was written into the session since the booking (`last_input_at`) | `newer_input` |
| the agent is not `working` and does not wait on an approval or a question (hook-derived; resting at its prompt — Claude Code's `idle_prompt` — is no waiting) | `busy` |
| the holder finds no menu on the screen, now and before the message is written (a waiting state read off the screen is left to this check) | `menu_open` |
| the holder answered | `send_failed` |

A booking that is not sent is notified once: a `notification` event and a
push with reason `resume` (always pushed: no `notify.reasons` key turns it
off), level `warn`, the session's `session_id`, and a body by `reason` in
`notify.lang` (e.g. `リセットで続けられませんでした: 画面にメニューが開いています`).
Nothing is retried: the user books again.

The same checks, the send gate, decide every message the daemon types
into an agent on its own (the delegation notices too, which besides wait
for the agent to rest; see "Delegation requests").

The daemon keeps the limit stops and bookings of live sessions in
`state/resumes.json` (mode 0600, written at each change). After a restart
it keeps the entries whose holder still answers; a booking whose time
came while it was down is sent (or not, by the checks above) once its
session registers again — within 30 s, else it counts as `ended`. The
daemon marks a booking as being sent before typing it; one it was
stopped amid is `failed` with `send_failed` after the restart, never sent
twice. A session's entry goes when it ends (a booking still waiting:
`ended`, notified).

A stagent before 0.31.0 sends no `limit_stop` and answers both methods
`unknown_method`; no capability announces them (see "Versions and
compatibility").

#### Closing with undo (`session.end_later`, `session.end_cancel`)

(Since 0.32.0, #2167, every OS.) An app that closes a kept shell's tab or
pane and ends the shell can leave the user a while to take that back
(閉じたものを戻す): instead of `session.signal hangup` it books the end
with `session.end_later {id, after_ms}` → `{ends_at}`. The session runs
on, untouched, until then; `Session.ends_at` carries the time to every
app (`watch`, `session.updated`, `sessions.list`), which list the session
as closed rather than open. `session.end_cancel {id}` → `{}` takes the
close back: the booking goes (`session.updated` without `ends_at`) and the
app attaches to the session again, finding its screen where it was. A
second `session.end_later` replaces the booking.

At `ends_at` the daemon hangs the session up as the app would have: it
sends `session.signal hangup` to the session's holder and, when the holder
does not take it within 5 seconds (or nothing answers on its socket), ends
the session as `session.end` does. The session then ends with
`session_ended {hung_up: true}`; `ends_at` goes with the end. Both
methods answer `not_found` for a session not live (ended, or unknown);
`after_ms` must be 1 to 3600000 (an hour), else `bad_request`. Only the
user books: both are refused with `agent_refused` to a coding agent's
process tree (ADR 0004).

Bookings are kept in the daemon's memory only. A daemon that restarts
(an update, say) before `ends_at` forgets the booking, and the session
stays, listed without `ends_at`: closing never ends more than the user
asked for.

A stagent before 0.32.0 sends no `ends_at` and answers both methods
`unknown_method`; the app then hangs the shell up at once, and the close
cannot be taken back. No capability announces them (see "Versions and
compatibility").

#### Timeline (`session.timeline`, `session.restore_preview`, `session.restore`)

(Since 0.41.0, #1971, every OS; capability `timeline`.) The app plays a
session's retained output back as it was written (巻き戻し) and puts the
files back to what they were before a turn of its agent
(ターンの前に戻す).

`session.timeline {id}` → `{first, end, points: [{offset, at}], sizes:
[{offset, cols, rows}], turns: [{turn, start_offset, end_offset?,
started_at, ended_at?, restorable?}], restores: [{restore, at, turn?,
undoes?, worktree}]}`. The bytes themselves come from `session.scrollback`, whose
offsets these are; `first` and `end` bound them.

- `points`: the output from `offset` on was written at `at`. The holder adds
  one when it writes output a second or more after the last, so there is at
  most one a second, and none while nothing is written.
- `sizes`: the terminal had `cols` × `rows` from `offset` on. The first one
  is at or before the first retained byte.
- Both are files beside the output's segments and go with them. A session
  whose holder is older than 0.41.0 has neither (`points` and `sizes`
  empty): it was started before the update.
- `turns`: one from the session's change to `working` to its change to
  `idle` (or its end). `needs_approval`, and `waiting_input` for a question,
  are part of it. An agent whose hooks tell of its prompts starts a turn by
  those, not by output alone (typing is output too); without such hooks,
  output counts once something was typed, so a start-up screen or a redraw
  is no turn. `end_offset` and `ended_at` are absent while it goes on.
  Its start may lie before `first`; one whose output is gone is not listed.
  Shells have none.

**What is recorded.** When a turn starts in a git work tree, the daemon
records the files' state before the hook that told of the turn's prompt
returns, and every harness waits for that hook (omp, Pi and OpenCode through
stagent's extension; OpenCode before the turn's first tool runs): it
runs `git add -A` on a copy of the index (`GIT_INDEX_FILE`) and makes a
commit of its tree at `refs/stagent/turns/<session>/<turn>`. The index, HEAD
and the files are not touched, and git's hooks do not run. Tracked and
untracked files are in it; ignored files, submodules' contents and other
repositories inside the work tree are not. Nothing is recorded
(`restorable` absent) outside git, when the changed and untracked files
pass 100 MiB, or when it takes longer than 2.5 seconds (the directory is
then left alone for 10 minutes; not when the time went into waiting for a
preview or a restore). The commit's message notes what its tree cannot tell:
the other repositories inside the work tree, the ignore rules outside it
(`.git/info/exclude`, `core.excludesFile`) and, where git converts files
(`core.autocrlf`, attributes), the files' sizes. The states are deleted after
`retention.scrollback_days`, with the session's output, and by `uninstall
--level purge`. They are the user's files: `git push --mirror` sends these refs too.

**Restoring.** `turn` names the state before that turn, `restore` the one a
restore replaced (which takes it back); give one of them.
`session.restore_preview` answers

- `files`: `{path, change: "modify" | "create" | "delete"}`, `total` of them
  (at most 1000 are listed);
- `inexact`: `[path]`, those of the files that come back with other bytes
  than they had, because git converts line endings or a filter dropped
  something when they were recorded (at most 1000);
- `left`: `{path, why}`, files that differ and stay as they are:
  `submodule`, `ignored` (not in the state because it was ignored then, so
  it may have been there), `hidden` (sparse checkout, assume-unchanged),
  `other_repository` (a directory that was a repository of its own then, whose
  files are in no state);
- `blocked`: `{path, why}`, files that keep the restore from being done:
  `in_the_way` (a directory with ignored files where a file goes, a socket),
  `other_repository`;
- `token`, which `session.restore` needs. It answers `changed` when the work
  tree is not what the preview showed any more, and `refused` while
  `blocked` is not empty.

`session.restore` changes files only: HEAD, the branches and the index stay,
so what the agent committed is still in the history. First it records the
present state the same way (`refs/stagent/restores/<session>/<restore>`),
with the files it is about to write over even when they are ignored, and
byte for byte those that git's line endings or filters would change; its
answer's `restore` names it. The files it replaces are moved to
`<git dir>/stagent/`, never written over; a file that changed meanwhile, or
any error, ends it, and every step done is undone; if that fails too, the
files stay there and the error names the directory (its `moved.txt` tells
where each was). A daemon that is stopped ends it the same way. `restore` is 0 when
nothing differed. A deleted file that is brought back has git's mode (its
executable bit), not its other permission bits.

Both answer `busy` while an agent works in that work tree, this
session's or another's. A turn that starts while files are being put back
ends the restore (`busy`, everything undone), and its hook waits for that.
`not_found`: the state is not recorded (any more), or the work tree is gone.
A session leaves the daemon's list 10 minutes after it ended, and then no
app can take its restores back (`not_found`). The state stays until
`retention.scrollback_days`, and the user can write its files over the
present ones by hand: `git -C <worktree> restore
--source=refs/stagent/restores/<session>/<restore> --worktree -- .`.
Only the user restores: both are refused with `agent_refused` to a coding
agent's process tree (ADR 0004).

#### Tasks

A task (タスク; `Task` below) is an Issue or PR, or a name the user gave
(`kind: name`, a named task, since 0.14.0), being worked on in a worktree of a source
checkout (元のチェックアウト) or, for an Issue or PR `in_place`, in the
checkout itself. The daemon keeps them in `state/tasks.json` (mode 0600,
apart from `config.json`); only the daemon writes it, and only `uninstall
--level purge` removes it. A task's key is its checkout's canonical path
(`repo`) and its `number` — or, for a named task, its `name` (exactly,
case-sensitive): one task per number, one per name, and a name never
matches a number. `repo` is made by
stagent — `git rev-parse --show-toplevel` with symlinks resolved, on
Windows with an upper-case drive letter; a linked worktree chosen as the
checkout stays itself — and the app uses it as it is.

`task.list` answers every task in the order they were created; `watch`'s
`tasks[]` is the same list, and `task.updated` (the whole `Task`, added or
changed) and `task.removed {id, kept_branch?}` follow the changes. On every `task.list`
the daemon checks each `ready` task: when its worktree directory is gone,
or `git worktree list` of `repo` no longer lists it (git answering with an
error counts too; no git at all checks nothing), the task becomes
`missing`. It checks each `missing` task too: when the worktree directory
is back with its `.git` in it and `git worktree list` of `repo` still
lists it (a volume reconnected, a network folder visible again), the task
is `ready` again (since 0.19.0; before, `missing` was final). One git no
longer lists, or a directory without `.git`, stays `missing`; cleaning up
a `missing` task is unchanged. A `preparing` task whose prepared session (`session_id`) ended,
or did not register within 30 s of the task being prepared (or of the
daemon starting, for its holder to come back), becomes `failed` with
`error: "interrupted"`; `task.list` and `watch` see it so, and the daemon
checks again when it starts. A `removing` task whose remover went (see
`task.progress`) is back where the removal started with `error:
"interrupted"`, keeping its `stage`, and so is one still `removing` when
the daemon starts (then `ready`).

`Session.task_id` is the task a session belongs to, decided by the
daemon: a worktree task's sessions are those whose `cwd` is its
`worktree` or inside it (the innermost worktree wins), checked when the
session registers and, for the live sessions, when the task is
registered (`session.updated` follows). An `in_place` task takes only its
prepared session and the sessions `session.spawn {task_id}` started for
it, never one by its `cwd`. A task that is forgotten (`task.forget`) unties
its sessions, ended ones still listed included (`session.updated`).

Local IPC only (the bridge and `stagent task`, never forwarded from the
app; refused with `agent_refused` to a coding agent's process tree):

| method | params | result |
|---|---|---|
| `task.register` | `{repo, kind, number, name?, title, url, branch, base, worktree, in_place?, session_id}` | `{task, existed, session?}` |
| `task.progress` | `{id, stage, error?, session_id?}` | `{}` |
| `task.forget` | `{id, kept_branch?}` | `{}` |
| `task.await_setup` | `{id, script}` | `{run}` |

`task.register` adds a task, atomically by its key; `repo` and `worktree`
are canonical paths (`worktree` is `repo` when `in_place`), `session_id`
the session the caller starts to prepare the task. Without `existed` the
task is new — or was `failed` (or interrupted) and is `preparing` again
with this `session_id`, `title`, `url` and, when given, `branch` and
`base` — and the caller starts that session. With `existed` nothing is to
be started: the task is `ready` (or `missing`, `removing`), or still
`preparing`, then with its live prepared session in `session` (absent
while that session has not registered yet). An `in_place` task on a
checkout another number's `in_place` task uses is `in_use`.
`bad_request`: `repo` not absolute, `kind` not `issue`/`pr`/`name`, an
Issue or PR with a `number` not positive or a `name`, a named task
without `name`, with a `number` or `in_place`, no `session_id`, or a
worktree task's `worktree` not absolute or equal to `repo`.

`task.progress` reports a stage. While `preparing`, the stages `fetch`,
`branch`, `worktree`, `copy`, `setup` set `stage`; `agent` without
`error` makes the task `ready` (no `stage`); any stage with `error` makes
it `failed`, keeping that `stage` and the error (one line, at most 300
bytes). `agent` with `error` and the task's `session_id` fails a `ready`
task the same way (its agent could not start). `stop` or `archive` starts
removing a task that is not `preparing`: `removing` with that `stage`;
`stop` without `error` on a `removing` task is `busy` (another removal is
under way); then `stop`, `archive`, `worktree`, `branch` set `stage`, and
an `error` takes the task back to the state it had (`ready` after a
daemon restart), keeping the error and that `stage`. The connection that
starts a removal carries it on until a removal stage with `session_id`
hands it to that session (since 0.19.0); the removal is over
(`interrupted`, as above) when that connection closes first, or the
session ends before `task.forget` or does not register within 30 s.
Any other combination is `bad_request`; an unknown `id` `not_found`. Each
change is a `task.updated`.

`task.register`, `task.progress` and `task.forget` change nothing and
answer `internal` when `tasks.json` cannot be written.

`task.forget` deletes the record (`task.removed {id, kept_branch?}`,
passing on `kept_branch`), the last step of `task.remove`; an unknown
`id` is `not_found`.

`task.await_setup` (since 0.19.0) is `stagent task run` waiting on a
`scripts.setup` that is neither the source checkout's nor approved (see
"Creating a task"). A content approved for the task's `repo` in
`state/setup-approvals.json` is answered `{run: true}` at once; else the
task gets `stage: setup` and `setup_pending {script, hash}`
(`task.updated`) and the call is answered when the app's `task.setup`
decides. A decision made while no call waits (the caller's connection
was lost; it calls again) answers the next call with the same script.
`setup_pending` goes with the decision, with the next `task.progress`,
when the task is prepared again, interrupted or forgotten. The approvals
file (`{"approved": [{repo, hash, at}]}`, mode 0600) is written by the
daemon only (`task.setup` with `run`); `stagent task run` reads it.
`bad_request`: an empty `script`, a task that is not `preparing`;
`not_found`: an unknown `id`.

#### Schedules

A schedule (定期実行; `Schedule` below, since 0.17.0) is a command or a
coding agent the daemon runs at the times it names. The daemon serves
`schedule.*` on Linux and macOS only (capability `schedules`); elsewhere
it answers them `unsupported`. It keeps the schedules in
`state/schedules.json` (`{schedules: [Schedule]}`, mode 0600, written
like `tasks.json`) and each one's runs in
`state/schedule-runs/<schedule id>.jsonl`; only the daemon writes them.
Members a later stagent adds to a `Schedule` (its `when` included) or to
a run are kept as they are when this one writes them back, and
`schedule.create` stores the members of its `schedule` it does not know
the same way.

**`Schedule`**:

| member | |
|---|---|
| `id` | 16 lowercase hex characters (the daemon's) |
| `name` | not empty, at most 200 characters, no line break |
| `kind` | `command` or `agent` (see "Agent schedules") |
| `command` | a `command` schedule's shell string (`$SHELL -c`); not empty, no NUL. Not stored for `agent` |
| `harness`, `prompt`, `permission` | an `agent` schedule's (see "Agent schedules"); not stored for `command` |
| `cwd` | the directory it runs in (absolute; a leading `~` given to the methods is the home directory) |
| `when` | when it runs (below) |
| `tz` | the IANA time zone of the times (`Local` is not one); the app's default is the phone's |
| `state` | `active` or `paused` (the daemon's) |
| `created_at` | unix ms (the daemon's) |
| `timeout_min?` | a run's time limit in minutes, `0` none (omitted: 60, which `schedule.create` stores; the app offers 15, 30, 60, 120, 360 and none); 0 … 10080 |
| `retries?` | how many times a run that `failed` or `timed_out` runs again, 0 … 3 (omitted: 0) |
| `retry_delay_min?` | minutes after such a run ended its retry starts, 1 … 60 (omitted: 5, which `schedule.create` stores; the app offers 1, 5 and 15) |
| `stop_after_failures?` | pause the schedule when this many of its times in a row failed, 0 never (omitted: 0; the app offers 3, 5 and 10); at most 100 |
| `notify?` | which of its runs are notified: `problems` (omitted or `""`), `always` or `off` (see "Notifications") |
| `failed_in_row?` | how many of its times in a row failed (the daemon's) |
| `auto_stopped?` | `true`: `stop_after_failures` paused it (the daemon's) |
| `problem_sent?` | a problem was notified and no success since (the daemon's) |
| `last_at?` | unix ms, the daemon's; see "Missed times" |

The members marked as the daemon's are ignored by `schedule.create` and
`schedule.update` (`update` keeps them).

`when` is one of

| `when` | runs |
|---|---|
| `{every: "daily", time: "HH:MM"}` | every day |
| `{every: "weekdays", time}` | Monday to Friday |
| `{every: "weekly", time, days: [0…6]}` | on those weekdays (0 Sunday … 6 Saturday; at least one) |
| `{every: "hours", hours: 1…23, minute?: 0…59}` | at `minute` past every hour `h` of the day with `h % hours == 0` (6: 0:00, 6:00, 12:00, 18:00) |
| `{every: "once", date: "YYYY-MM-DD", time}` | once, on that date; then it has no next time (and stays). A date and time already past when it is created or updated never run |
| `{every: "cron", cron: "0 3 1 * *"}` | at the times the cron expression names (below) |

The times are on the wall clock of the schedule's `tz`, never the
host's: a 9:00 `Asia/Tokyo` schedule runs at 0:00 on a host whose clock
is UTC. A wall-clock time a daylight saving change skips runs at the time
it turns into (America/New_York on its spring day: 2:30 → 3:30 EDT); one
it repeats runs once, the first time (on its autumn day 1:30 EDT, not
1:30 EST). This holds for every `when`, `cron` included: each wall-clock
time of the day runs at most once, so `*/30 * * * *` runs at 1:00 and
1:30 EST, then 3:00 and 3:30 EDT on the spring day, and at 1:00 and 1:30
EDT, then 2:00 EST on the autumn day (the repeated 1:00 and 1:30 EST do
not run).

**Cron expressions** have five fields separated by spaces — minute
(0–59), hour (0–23), day of the month (1–31), month (1–12 or `jan` …
`dec`), weekday (0–7, 0 and 7 Sunday, or `sun` … `sat`; names in any
case) — each a comma-separated list of `*`, `n` or `n-m`, each
optionally followed by `/step` (`n/step` is `n` to the field's last
value). When neither the day of the month nor the weekday starts with
`*`, a day runs when either matches (`0 6 1 * 5`: the 1st and every
Friday); otherwise when both do. Nicknames (`@daily`) and seconds are not
supported. `bad_request` says what is wrong (`when.cron "61 * * * *":
minute 61 is not 0 … 59`); an expression whose day never comes (`0 0 31
2 *`) is one.

**UTC offsets.** The daemon gives every time with the UTC offset of the
schedule's `tz` at it (`tz_offset`, `next_offset`, `next_offsets`:
seconds, east positive); the app shows `unix ms + offset` as that wall
clock and does no time zone arithmetic of its own (today and tomorrow
are told by `ScheduleEntry.tz_offset`).

**`ScheduleEntry`** (a schedule as `schedule.list` answers it):
`{schedule, next_at?, next_offset?, tz_offset, last_run?, retry_at?,
host_clock?}` — `next_at` (unix ms) omitted when it never runs again or
is `paused`, `next_offset` the offset at `next_at` (omitted with it),
`tz_offset` the offset now, `last_run` its newest run (omitted before
the first; `result: running` while it runs, even when times skipped
meanwhile are recorded after it), `retry_at` (unix ms) when its newest
run waits to be retried.

**`HostClock`** `{tz, at, offset, tz_offset}`, in `ScheduleEntry` and
`schedule.preview` as `host_clock`, when the host's own clock is not the
schedule's `tz`'s at its next time (`at`, unix ms; for a `paused`
schedule the next time it would have): `tz` names the host's zone (its
IANA name — `$TZ`, else what `/etc/localtime` links to — else its
abbreviation, `UTC`), `offset` and `tz_offset` are the host's and the
`tz`'s UTC offsets then, in seconds. Omitted when the offsets are the
same (a host on `Asia/Tokyo` and a `Japan` schedule). The app says it
once ("this host is on UTC: 9:00 is its 0:00"), not per time.

**`ScheduleRun`** is one time of a schedule — a time that came, or one
`schedule.run_now` — and one line of its `.jsonl`; its retries go on in
the same line. Its members: `run_id` (16 hex; the same for all its
tries), `scheduled_at` (unix ms, the time it was due; `run_now`'s is
when it was asked), `trigger`, `harness?` (an agent run's), `cwd` (the
schedule's `cwd` when the time started), `retries?` (the schedule's
`retries` when the time started: the m of "retry n/m"; omitted when 0,
and on a skipped line), `tz_offset` (the offset at `scheduled_at`; its
`started_at` and `ended_at` are shown with it too), `auto_stopped?`
(when this time failing paused the schedule, `failed_in_row` then), then
the members of its newest try, and `tries?` (the tries before it, oldest
first).

**`ScheduleTry`** (a try: the first run of the time, or a retry):
`retry?` (which retry, 1 …; omitted for the first try), `started_at`,
`ended_at?`, `result`, `exit_code?`, `session_id?` (its session), `error?`
(one line, at most 300 bytes), `summary?`, `conversation_id?`,
`denials?`, `unjudged?`, `outside_gui?`, `auth_failed?` (see below).

`trigger` is one of

| `trigger` | |
|---|---|
| `scheduled` | its time came |
| `late` | its time came over a minute before it started (see "Missed times") |
| `now` | `schedule.run_now` |

`result` is one of

| `result` | |
|---|---|
| `running` | its try runs |
| `succeeded` | a command's exit code 0; an agent run that ended well |
| `failed` | a non-zero exit code (`exit_code`), or none: it could not start or its session was lost (`error` says) |
| `timed_out` | stopped at its time limit (see "Time limit, retries and stopping") |
| `denied` | an agent run went to its end, but operations were refused (`denials`) |
| `undetermined` | its end is not known: it was running when the daemon started again and its session did not come back |
| `skipped_overlap` | not run: its time came while the previous run still ran |
| `skipped_paused` | not run: a once schedule's time passed while it was paused |

An app shows a `trigger` or `result` it does not know as such, not as a
success.

**Methods.**

`schedule.list` answers every schedule as a `ScheduleEntry`, in the
order they were created. `schedule.runs {id}` answers its runs newest
first. An unknown `id` is `not_found` for every method that takes one.

`schedule.create {schedule}` takes the members above but the daemon's
and answers the new `ScheduleEntry`. `bad_request` says which member is
wrong: `name`, `kind`, `command`, `harness`, `prompt`, `permission`,
`cwd` (not absolute, or not a directory that exists), `tz`, `when`,
`timeout_min`, `retries`, `retry_delay_min`, `stop_after_failures` or
`notify` outside what the tables allow. `internal` when
`schedules.json` cannot be written (nothing changes).

`schedule.preview {schedule}` takes the same `schedule` and answers
`SchedulePreview` `{argv, cwd, next, next_offsets, tz_offset, warnings,
cwd_kind?, task_id?, host_clock?}`: what a run would execute (`argv`: a
command schedule's `$SHELL` of the daemon, `-c` and the command; an agent
schedule's command line, see "Agent schedules"), in which directory
(`cwd`, `~` expanded), the next three times (`next`, unix ms) with their
offsets (`next_offsets`, as long as `next`), the offset now and the
warnings that apply (`[{code, message}]`, below). It saves nothing; the
app shows it before saving and builds neither the command nor the times
itself. It checks `kind`, `command`, `harness`, `prompt`, `permission`,
`tz`, `when` and that `cwd` is absolute (`bad_request`), not `name`, the
limits, `notify` nor that `cwd` exists. When `cwd` is a directory,
`cwd_kind` says what it is: `task` (in the worktree of a task that is not
`in_place`, the innermost one as for `Session.task_id`, symlinks
resolved; `task_id` names it), `checkout` (in another Git work tree: a
checkout the user works in) or `directory` (outside Git). The warning
codes:

| `code` | |
|---|---|
| `cwd_missing` | `cwd` is not a directory (`schedule.create` refuses it) |
| `codex_outside_git` | a codex schedule outside Git: its runs pass `--skip-git-repo-check` |
| `writes_checkout` | an agent schedule with `write` or `all` in a `checkout` |
| `claude_gui_login` | a claude schedule on a macOS host without `${CLAUDE_CONFIG_DIR:-~/.claude}/.credentials.json` (see "Without a GUI login") |

`schedule.update {id, schedule}` replaces what `schedule.create` takes,
checked the same way (`bad_request`); `id`, `state`, `created_at`, the
daemon's members and the members this stagent does not know stay, unless
`schedule` carries the unknown ones. A time that came and was not
compared yet is dealt with as the schedule was before (run, recorded as
skipped, or ending a waiting retry); then `last_at` is now and the next
time is the new schedule's. A running run goes on as it started.

`schedule.pause {id}` makes it `paused`: its times pass without a run
and are not made up for (a once schedule's records `skipped_paused`),
and a retry it waits for is dropped (see "Retries"). `schedule.resume
{id}` makes it `active` from its next time on: `last_at` is now,
`failed_in_row` 0, `auto_stopped` dropped. Both answer the
`ScheduleEntry`.

`schedule.run_now {id}` starts a run now (`trigger: now`), paused or
not, and answers the `ScheduleRun`; `busy` while the schedule's previous
run is still running. A retry the schedule waits for is dropped first.

`schedule.remove {id, stop_run?}` removes the schedule and its record.
With `stop_run` a running run's session gets `session.signal hangup`,
`kill` 5 s later and is waited for 3 s more; the answer comes after
(`busy`, nothing removed, when it did not end: the run goes on as
before). A run stopped so is not notified, counted or retried. Without
`stop_run` the run goes on and its end is recorded nowhere. `internal`
when `schedules.json` cannot be written (nothing changes).

Two apps changing a schedule: the later change wins. A coding agent's
process tree may list, read runs, preview and read output
(`schedule.list`, `schedule.runs`, `schedule.preview`,
`schedule.output`); `schedule.create`, `schedule.update`,
`schedule.remove`, `schedule.pause`, `schedule.resume` and
`schedule.run_now` are refused to it with `agent_refused`.

**`schedule.changed {id, entry?}`** goes to the watchers whenever a
schedule or its newest run changes — created, updated, paused, resumed,
a try started, skipped or ended — with its `ScheduleEntry` as
`schedule.list` would answer it now (`entry`), or without `entry` when
it was removed.

**When it runs.** Every 30 s the daemon compares the wall clock with each
active schedule's next time and starts the ones that came. The clock is
compared again and again rather than waited for with one long timer (a
timer may not advance while the machine sleeps). A time that comes while
the previous run is still running does not run: it is recorded with
`result: skipped_overlap`.

**Missed times.** The daemon keeps each schedule's last time in
`schedules.json` (`last_at`, unix ms): the newest of its times it dealt
with — ran, skipped — or when the times before stopped counting (it was
created, updated or resumed); its next time is counted from it. Times
after it that came while the host slept, was off or the daemon was not
running are missed: when the daemon starts again (or at its next
comparison after a sleep), however many there were, they run once, as
the newest of them (`scheduled_at`), with `trigger: late` when the run
starts over a minute after that time. There is no limit past which a
missed time is dropped. A daemon started again never runs a time at or
before `last_at` again. Times that pass while a schedule is `paused` are
not missed: they are not made up for. A once schedule whose time passes
while it is paused does not run and is recorded with `result:
skipped_paused`; resumed, it has no next time.

A skipped line (`skipped_overlap`, `skipped_paused`) has `trigger:
scheduled`, `ended_at` at once and no `session_id`.

**A run** is a detached session. Right before it the daemon takes the
login shell's environment (`$SHELL -l -i`, then `$SHELL -l`, as the
bridge does for `session.spawn`; 5 s in all for both, the daemon's own
environment when that fails) and starts `stagent run --detached --id
<session id> --cols 120 --rows 40 --cwd <cwd> --schedule <id> --run
<run_id> -- <command…>` the way the bridge starts a holder (on macOS in
the GUI login session when there is one), `<command…>` being `$SHELL -c
'<command>'` (`$SHELL` of that environment, `/bin/sh` when unset) or an
agent schedule's wrapper. Its `Session` has `schedule_id` and `run_id`;
it belongs to no task, and the app lists it under its schedule only, not
among the kept shells or the host's agents. Attaching from the app
resizes it as usual.

The try ends with its session's exit (`holder.ended`) — a command run
with exit code 0 `succeeded`, any other `failed` with `exit_code` — or
with its session lost without one (`failed`, `error: "session lost"`).
A holder that exits before registering, or does not register within
30 s, fails the try with `error` (the end of its log). A try still
`running` when the daemon starts again ends `undetermined` unless its
session comes back within 30 s. Only the newest try's session ends the
time. The newest 200 lines are kept per schedule (the 201st drops the
oldest).

**Agent schedules** (`kind: "agent"`) run a coding agent instead of a
command: `harness` (`claude` | `codex` | `omp`), `prompt` (not empty, no
NUL) and `permission` (`read` | `write` | `all`; omitted or `""` is
`read`, which `schedule.create` stores). Nobody is there while it runs,
so the agent never waits on an approval: what its permission does not
allow is refused and the run goes on to its end. Each permission is the
harness's own flags:

| `permission` | claude | codex | omp |
|---|---|---|---|
| `read` (読むだけ) | `--permission-mode manual` | `--sandbox read-only` | `--approval-mode=always-ask` |
| `write` (ディレクトリの中を書き換える) | `--permission-mode acceptEdits` | `--sandbox workspace-write` | `--approval-mode=write` |
| `all` (何でも・確認なし) | `--permission-mode bypassPermissions` | `--dangerously-bypass-approvals-and-sandbox` | `--approval-mode=yolo` |

The same permission lets the three do different things. Measured on a
Linux host (claude 2.1.296, omp 18.8.9; codex from its sandbox rules,
its login having expired there):

- `read`: claude reads files and runs read-only commands (`ls`); writes
  (Write, Edit) and other commands are refused. codex runs commands in a
  read-only sandbox; writes and the network fail. omp has its reading
  tools only; `write`, `edit` and `bash` are refused.
- `write`: claude changes files in its directory and runs file commands
  there (`touch`, `rm`); other programs (`python3 …`) and writes outside
  the directory are refused. codex runs any command in its sandbox and
  writes in its directory (and the temporary directory); writes outside
  it and the network fail. omp's `--approval-mode=write` allows its
  `write` and `edit` tools — **outside the directory too** (a file in
  another directory was written) — and refuses `bash`, even `ls`.
- `all`: anything, anywhere, network included, without asking.

A run's command is the agent's non-interactive mode with JSON output,
the prompt last after `--` (so one starting with `-` stays the prompt):
`claude -p --output-format json --permission-prompts none
--permission-mode <mode> -- <prompt>`, `codex exec --json <sandbox>
[--skip-git-repo-check] -- <prompt>` (the flag when `cwd` is in no Git
work tree: no `.git` in it or above), `omp -p --mode json
--approval-mode=<mode> [--allow-home] -- <prompt>`. omp started in the
home directory moves to a temporary directory (`~/tmp`, `/tmp`,
`/var/tmp`), so when `cwd` is the home directory `--allow-home` keeps it
in `cwd`. Nothing asks the agent not to keep its conversation. The
daemon builds the command for every try (and for `schedule.preview`'s
`argv`) and the holder runs it under `stagent schedule agent --result
<file> -- <command…>` (`<file>` in the log directory): that wrapper
starts the agent with an empty standard input, shows its JSON on the
terminal as text (replies, the commands and tools it runs, `[stagent]
refused: …` for each refused operation, a last line with the result;
`session.scrollback` reads it as it reads any session), leaves the
outcome in `<file>` and exits with the agent's exit code (128+n for
signal n; signals it gets are passed on). For the session's harness the
wrapper is looked through, as `stagent task run` is (`harness` is the
agent's; codex gets `--no-daemon`).

The result: `failed` when the exit code is not 0 or the output says so
(claude's `is_error` or a `subtype` other than `success`; codex's
`turn.failed`, or an `error` event with no `turn.completed`; omp's
assistant message ending with `stopReason` `error` or `aborted`), with
`error` saying why; else `denied` when operations were refused (claude's
`permission_denials`; codex's items with `status: declined` and file
changes that `failed`; omp's tool results that require an approval no
one can give), counted in `denials`; else `succeeded`. Output that is
none of that JSON is judged by the exit code alone (0 `succeeded`, else
`failed`) with `unjudged: true`, as is a try whose wrapper left no
outcome (it was killed), but for one stopped at its time limit
(`timed_out`, never `unjudged`). An agent try also records
`conversation_id` (claude's `session_id`, codex's `thread.started`
`thread_id`, omp's `session` `id`: `claude --resume <id>`, `codex resume
<id>`, `omp -r <id>` continue it in the run's `cwd`) and `summary` (its
last reply, at most 8 KiB).

`transcript.get {harness, conversation_id}` reads an agent run's
conversation from the agent's own transcript (claude's `-p` and codex's
`exec` ones too, though `conversations.list` never lists them), so it is
there for as long as the agent keeps it, after the run's output is gone.

A run's session handles no approvals: a hook's `PermissionRequest`
registers none and is answered at once (claude refuses the tool, as
`--permission-prompts none` says), and the session raises no
`needs_approval`, `waiting_input`, `turn_complete` or `exited`
notification (its end is notified as the schedule's; see
"Notifications").

**Time limit, retries and stopping** (`command` and `agent` schedules
alike). A try still running `timeout_min` after it started is sent
`session.signal terminate` (SIGTERM to its process group; an agent
run's wrapper passes it on and still leaves its outcome), and `kill` 10
s later when it has not ended. It is recorded with `result: timed_out`
(whatever its exit code, which is kept) and `error: "timed out after
<limit>"` (Go's duration, `15m0s`); an agent try keeps its
`conversation_id`, `summary` and `denials`. Like the times, the limit is
compared with the wall clock every 30 s.

A try that ends `failed` or `timed_out` while the line's `retries` are
not used up and the schedule is `active` is run again
`retry_delay_min` after it ended, in the same line: meanwhile the line
keeps the failed try's `result` and the entry has `retry_at`; when the
retry starts, the try before goes to the end of `tries` and the line's
head is the new try (`result: running`, `retry: n`, a new `session_id`;
the holder's `--run` stays the `run_id`). The app shows "retry 1/2".
A retry runs in the line's `cwd` with the schedule's command, prompt and
permission as they are then. Runs of `trigger: now` are retried the same
way. `denied`, `succeeded`, `undetermined` and skipped lines are not
retried, nor is a try that ends while the schedule is `paused`. A
waiting retry is dropped when the schedule's next time comes,
`schedule.run_now` is called or the schedule is paused or removed; the
failed try is then its time's last result. A daemon that starts again
waits again for the retry of a schedule's newest line when its newest
try failed with retries left, the schedule is `active`, no run of it is
running and nothing has been dealt with since (`scheduled_at` not before
`last_at`): `ended_at` + `retry_delay_min`.

A time counts once, its retries included: when its last try ends
`failed` or `timed_out` (or its retry is dropped) the schedule's
`failed_in_row` goes up by one; `succeeded` or `denied` makes it 0;
`undetermined` and skipped lines leave it. When it reaches
`stop_after_failures` while the schedule is `active`, the schedule
becomes `paused` with `auto_stopped: true` (and `schedule.changed`), and
that time's line gets `auto_stopped: <failed_in_row>`; the app shows
"stopped after 3 failures in a row" with Resume. `schedule.resume`
makes `failed_in_row` 0 and drops `auto_stopped`, as for any paused
schedule.

**A run's output** is its sessions' scrollback, which stays on the disk
after the holder exits (`session.scrollback` is the holder's and ends
with it). `schedule.output {id, run_id, session_id?, before?,
max_bytes?}` reads a try's there, running or ended — `session_id` names
the try (omitted: the newest; a session of no try of the run is
`not_found`) — and answers a page as `session.scrollback` does (`{data,
start, end, first}`, the same `before` and `max_bytes`), or `gone: true`
with empty `data` when it is no longer kept or the try had no session
(it could not start); an unknown `id` or `run_id` is `not_found`. When a
try ends it gets `summary?`: the end of its output as plain text, kept
for when the output is gone — a command try's last 50 lines (escape
sequences removed, a line redrawn after `\r` as it was left), at most 8
KiB; an agent try's is its agent's last reply, or its output's end when
the reply could not be read. Retention (`scrollback_days`) does not
delete the output of each schedule's newest 5 lines that had a session
(all their tries), so a weekly run's output is there until the next; it
still counts toward `scrollback_total_mib`, over which the oldest output
goes first, these included. Older runs' output goes after
`scrollback_days` like any session's.

**Without a GUI login (macOS).** A run's holder starts in the GUI login
session as a `session.spawn` holder does (see "Starting in the GUI login
session"); while nobody is logged in to the desktop it is started
directly, and the try records `outside_gui: true` (any kind of
schedule). There claude cannot read its login from the keychain and,
without `~/.claude/.credentials.json`, ends asking for `/login`: an agent
try that failed because its agent could not log in (claude's `is_error`
with a result asking for `/login`, or `api_error_status` 401) records
`auth_failed: true`. The `claude_gui_login` warning looks at the
credentials file of the daemon's environment only
(`CLAUDE_CODE_OAUTH_TOKEN` and `ANTHROPIC_API_KEY` are not looked for;
see the README): its runs fail while nobody is logged in to the desktop.

**Notifications.** A schedule's `notify` says which of its runs are
notified, with reason `schedule`. Only the last result of a time is,
once its retries are done: a failure that is run again is not. A problem
is `failed`, `timed_out`, `denied`, `undetermined`, an `unjudged` run,
`skipped_overlap`, and the schedule stopping after failures; `late` and
`skipped_paused` are recorded only, and a run stopped by
`schedule.remove` is not notified. Under `problems`, while problems go
on only the first and the stop are notified, and the first success after
them is notified as fixed (`problem_sent` remembers it); `always`
notifies every result, a success after problems as fixed; `off` none.
`notify.reasons.schedule` `false` pushes no schedule's (the event still
comes; the app filters it as it does the other reasons). The
notification (`title` the schedule's name, `body` a fixed phrase in
`notify.lang` — "Failed (exit code 2)", "Stopped at its time limit", "3
actions were refused", "<agent> could not authenticate: nobody is logged
in to the GUI" for a failed try with `outside_gui` and `auth_failed` —
never the agent's reply or the output) has no `session_id` but
`schedule_id` and, for a run's result, `run_id` (none for a stop, a fix
or a skip: those are about the schedule). It is pushed under the usual
conditions (no app in the foreground, nobody present at the run's
session). On ntfy its sequence ID is `schedule_<schedule id>`, and on
Discord and Telegram it replaces the schedule's previous message, so the
newest stands for the schedule; nothing clears it.

#### Suggestions

Since 0.38.0. At the times the user chose, a coding agent of the host
reads the first and the last exchange of the user's recent conversations
and says what to do next. Off until the app sets them up; Linux and macOS
only, as schedules (capability `schedules`; elsewhere `unsupported`).
Nothing is sent to a conversation: the app offers a suggestion's `prompt`
in the conversation's input, and the user sends it.

`SuggestionSettings`:

| member | |
|---|---|
| `enabled` | off keeps the other members and removes the suggestions there are |
| `harness` | the agent that makes them: `claude`, `codex` or `omp` |
| `times` | `["HH:MM", …]`, 1 … 12 times of the day |
| `days?` | the weekdays, 0 (Sunday) … 6; none: every day |
| `tz` | the IANA time zone of `times` |
| `lang?` | the language they are written in: `en`, `ja`, `ko`, `zh`, `zh_Hant` (or `zh-Hant`) or `vi`; another one or none: English |
| `notify` | notify when there are new ones |

`SuggestionState` (what every `suggestion.*` method answers, `watch` as
`suggestions` and **`suggestion.changed`** when any of it changes):

| member | |
|---|---|
| `settings?` | absent until `suggestion.configure` |
| `next_at?`, `next_offset?` | when they are made next (unix ms), and the UTC offset in seconds of `tz` then; absent while off |
| `tz_offset` | that offset now |
| `last_run?` | the newest run, a `ScheduleRun` (see "Schedules"; without `summary`) |
| `retry_at?` | when a run that failed is tried again |
| `made_at?` | when the suggestions were made; absent: never |
| `suggestions[]` | the most important first, at most 5 |

`Suggestion`: `{id, title, reason?, prompt, harness, conversation_id,
conversation_title?, cwd, path, live_session_id?}` — the conversation as
`conversations.list` has it; `live_session_id` is the live session that
carries it.

**A run** is one of a schedule the daemon keeps for itself (kind
`suggest` in `schedules.json`): missed times, overlaps and records are as
for the others, with a time limit of 10 minutes and one retry after 5.
`schedule.*` neither lists nor takes it, and its conversations are not in
`conversations.list`. It looks at the conversations written to in the
last 7 days, the newest 20 as far as they fit in 40 KiB, but not those an
agent works in now, nor those whose suggestion was dismissed with nothing
written by the user since. The first and the last exchange of each (a
command the agent did not work on, like `/exit`, is none) go, cut to size,
into
`<root>/state/suggest/conversations.md` (0600, removed once the run
ended): not into the command line, which the host's other users can see.
The agent runs in that directory with the permission `read` and answers
JSON; a reply without it fails the run. With no conversation to look at
no agent is started and the run succeeds with no suggestions.

A run's suggestions replace the ones before, but for the conversations the
user went on with or dismissed while it ran; a failed run leaves them. One
goes by itself once the user wrote in its conversation or its agent went
to work, or the conversation is gone, and with `suggestion.dismiss`.

**Notifications** (reason `suggestion`), while `settings.notify`: a run
that made some ("3 to look at": how many, never what they say), and the
first in a row that failed. There is no `notify.reasons` member for them.
On ntfy and the chats the newest replaces the one before.

#### Usage

(Since 0.19.0, #1557.) The daemon counts the tokens the coding agents
spent on this host (使用量, Usage) from their transcripts, where
`harness.TranscriptRoot` puts them (`CLAUDE_CONFIG_DIR` included). It
scans in the background — once at start, then every 10 s and soon after
each `usage.get` — so no method waits for it; `usage.get` answers from
what was counted. The daemon refuses nothing about it to coding agents'
process trees (ADR 0004): it only reads.

What is counted, by harness (`counted` lists the harnesses read; the
others are not counted):

- **claude**: every `.jsonl` below the projects directory, sub-agent
  runs (`<project>/<session>/subagents/`) included. Each `type:
  "assistant"` record's `message.usage` (`input_tokens`,
  `output_tokens`, `cache_read_input_tokens`,
  `cache_creation_input_tokens` with
  `cache_creation.ephemeral_1h_input_tokens` as the 1-hour part),
  `message.model`, and the record's `cwd`, `sessionId` and `timestamp`.
  The `<synthetic>` model (a request that never reached the API) is not
  counted.
- **codex** (since #1558): every `.jsonl` below `<CODEX_HOME>/sessions`
  (not `archived_sessions`: a rollout moved there keeps what was counted
  before). `session_meta` gives the session (`payload.id`) and project
  (`payload.cwd`); `turn_context` the model of the turn (`model`, else
  `model_name`, else `info.model`). Each `event_msg` with `payload.type:
  "token_count"` and an `info` is one request: `info.last_token_usage`
  (`input_tokens`, `cached_input_tokens`, `output_tokens`). Without
  `last_token_usage` (older codex) it is the difference of
  `total_token_usage` from the previous one; a total that went back
  (compaction, a resumed process) is the new baseline and counts nothing,
  and a total equal to the previous one is the same request written again.
  `cached_input_tokens` is part of `input_tokens`: it is counted as
  `cache_read` and taken out of `input`. `reasoning_output_tokens` is part
  of `output_tokens`. `info: null` (`rate_limits` only) is not a request.
  Codex writes no cache writes (`cache_write_input_tokens` is not read).
- **omp**, **pi** (since #1558): every `.jsonl` below the sessions
  directory (`~/.omp/agent/sessions`, `<PI_CODING_AGENT_DIR>/sessions`),
  sub-agents' sessions included. The `type: "session"` header gives the
  session (`id`) and project (`cwd`); each `type: "message"` with
  `message.role: "assistant"` and a `message.usage` is one request:
  `input`, `output`, `cacheRead`, `cacheWrite` (its 1-hour part: pi's
  `cacheWrite1h`, omp's `cttl.ephemeral1h`), `message.model`, the line's
  `timestamp`, and `cost.total` — the cost in US dollars the agent itself
  wrote, summed as `agent_cost`. A message that spent nothing (a failed
  request) is not a request.
- **copilot**: not counted. Copilot CLI's `events.jsonl` has the output
  tokens of a reply but no input or cache tokens per request.
- **qwen** (since #1587): every `projects/<project>/chats/<id>.jsonl`
  below Qwen Code's runtime directory (`$QWEN_RUNTIME_DIR`, else
  `$QWEN_HOME`, else `~/.qwen`; the `.ledger.jsonl` sidecars not). Each
  `type: "assistant"` record with a `usageMetadata` is one request, keyed
  by the record's `uuid`: `promptTokenCount` less
  `cachedContentTokenCount` is `input`, `cachedContentTokenCount`
  `cache_read`, `candidatesTokenCount` plus `thoughtsTokenCount` `output`;
  the record's `model`, `cwd`, `sessionId` and `timestamp`. A reply that
  spent nothing is not a request. Qwen Code writes no cache writes.
- **opencode** (since #1589): stagent's own records of OpenCode sessions
  (`<root>/<session id>.jsonl`, see "OpenCode" under Harness hooks; the
  `.proc` sidecars not). Each finished `type: "assistant"` message with
  `tokens` is one request, keyed by its `id`: `tokens.input` is `input`,
  `tokens.output` plus `tokens.reasoning` `output`, `tokens.cache.read`
  `cache_read`, `tokens.cache.write` `cache_write_5m`, `cost` (US dollars)
  `agent_cost`; the message's `model.id` and `time.completed`, the session
  record's `id` and `directory`. A reply that spent nothing is not a
  request.
- **grok** (since #1590): every `<cwd>/<id>/updates.jsonl` below Grok
  Build's `sessions` (`$GROK_HOME`, else `~/.grok`). Each `turn_completed`
  update (method `_x.ai/session/update`) is one request, keyed by the
  session (the file's directory) and its `prompt_id`: Grok Build writes
  its usage per turn, not per model call. `usage.inputTokens` less
  `cachedReadTokens` is `input` [INFERENCE: xAI counts the cached part in
  the input; to check with a real model, #1591], `cachedReadTokens`
  `cache_read`, `cacheCreationTokens` `cache_write_5m`, `outputTokens` plus
  `reasoningTokens` `output`; the model that spent the most of the turn's
  `totalTokens` (`modelUsage`), the line's `agentTimestampMs`; the project
  is the session's directory, its name decoded (or the `.cwd` file of a
  directory named by a slug and a hash). A turn that spent nothing is not
  a request.
- **antigravity** (since 0.23.0): every
  `brain/<id>/.system_generated/logs/transcript_full.jsonl` below
  Antigravity CLI's home (`~/.gemini/antigravity-cli`; the truncated
  `transcript.jsonl` and the `chunks/` beside it not). Each
  `type: "PLANNER_RESPONSE"` record (a reply of the model) is one request,
  keyed by the conversation (the brain directory) and its `step_index`:
  `input_tokens` is `input` — it leaves out the cached part, which
  `cache_read_tokens` counts as `cache_read` (the cache reads are mostly
  larger than `input_tokens`, and their sum never shrinks along a
  conversation) — `output_tokens` `output` [INFERENCE: the thinking
  included; no count of its own is written]; the record's `model` and
  `created_at`; the project is the conversation's directory as
  `history.jsonl` records it (see "How the tab's agent is found"). A
  reply that spent nothing is not a request. Antigravity CLI writes no
  cache writes.

One request is one key: Claude `message.id:requestId` (no `requestId`:
`message.id`; neither: `uuid`); codex the line's `timestamp` with its
total (or last) counts; omp and pi the line's `timestamp` and `id`. A
streamed response is written as one record per content block with the
same key: the same key in the same file counts once with the largest of
each count. A resumed or forked conversation copies earlier records into
its new file: a key already counted for another file is not counted
again (files are read oldest first). omp rewrites a session's first line
(its title) in place, which can move every later line: those are read
again but, having the same keys, count once. A line is counted once its
newline is written. Lines over 8 MiB (large tool results) are skipped.

The scan reads only what is new. `state/usage-index.json` (written by the
daemon only) keeps, per file, its `dev:ino`, size and mtime, the offset
after its last complete line, what the lines before it said (codex: the
session, project, model and last total) and what it counted (in
15-minute slots, so any time zone's days add up), and the keys counted.
An unchanged file is not read, a grown one is read from that offset, and
one that shrank or whose `dev:ino` changed (replaced) is read again from
the start, its earlier counts dropped. The counts of a file that is gone
stay. The index has a version: a stagent that counts differently reads
everything again. Deleting the file only costs a rescan.

`usage.get {tz?, from?, to?, refresh_limits?, refresh_harness?, daily?}`:

- `tz`: the IANA time zone (`Asia/Tokyo`) whose calendar days the counts
  are summed by — the phone's; absent: UTC. An unknown zone is
  `bad_request`.
- `from`, `to`: the first and last day to report (`YYYY-MM-DD` in `tz`,
  both included); absent: that end is open. A malformed day is
  `bad_request`.
- `refresh_limits` (since 0.19.0, #1563): `true` when the usage screen was
  opened: the private API is called for the limit windows if allowed (see
  "Private API"). Ignored from a coding agent's process tree.
- `refresh_harness` (optional): with `refresh_limits: true`, request a
  measurement only for `claude`, `codex` or `antigravity`. Empty or
  omitted requests all; an unknown name requests none. This does not
  filter the reply or bypass the waits. The reply gives the current
  values; watch `usage.changed` for new measurements.
- `daily` (since 0.24.0, #1864): `true` returns `daily[]` instead of the rows: `days`
  and `sessions` come back `[]`, so even all time stays small. `limits`
  is as usual.

The result:

- `scanning`: the first scan since the daemon started has not finished;
  the counts are those of the index plus what was read so far, and can
  still grow. `scanned_at`: when the last scan finished (unix ms).
- `counted`: the harnesses whose usage is counted (`["claude", "codex",
  "omp", "pi"]`).
- `days[]`: one row per day, harness, model and project (the agent's
  working directory) with usage, oldest first: `{date, harness, model,
  project, input, output, cache_read, cache_write_5m, cache_write_1h,
  requests, agent_cost?, long_context?}` — `agent_cost` the sum of the
  cost the agent wrote (US dollars, to the millionth; omp and pi only,
  absent when 0).
- `conversations[]` (since 0.24.0, #1864): per day of `tz`, how many conversations (a
  harness and a non-empty session id) spent tokens that day:
  `[{date, count}]`, oldest first; days with none are left out. A
  conversation spanning two days counts on both; usage without a session
  id is not a conversation. Always present (`[]` when none). A stagent
  before it leaves the key out.
- `daily[]` (since 0.24.0, #1864, only with `daily: true`): one row per day and harness,
  summed over models and projects, oldest first: `{date, harness, input,
  output, cache_read, cache_write_5m, cache_write_1h, requests,
  agent_cost?}`. A stagent before it ignores `daily` and leaves the key
  out.
- `long_context[]` (since #1561): the part of the row whose requests had
  a long prompt, for long-context prices: `[{over, input, output,
  cache_read, cache_write_5m, cache_write_1h, requests, agent_cost?}]`,
  one entry per threshold the daemon counts above, smallest `over`
  first; a threshold no request of the row was over is left out, and so
  is the key when there is none. A request's prompt is its `input` +
  `cache_read` + `cache_write_5m` + `cache_write_1h`; it is in the entry
  of every threshold its prompt was **over** (a prompt of exactly
  `over` is not). The thresholds are fixed in stagent — 100000 (Claude
  Haiku 5.5), 200000 (Claude's earlier long-context prices), 272000
  (OpenAI) — and are not a `usage.get` parameter: the price table, and
  which threshold a model's prices use, stay in the app. (A request
  streamed in several lines repeats its prompt in each, so all of it
  lands on the same side of a threshold.)
- `sessions[]`: the 20 conversations that spent the most tokens within
  the days asked for, most first: `{harness, session_id, project, first,
  last, models[], input, output, cache_read, cache_write_5m,
  cache_write_1h, requests, agent_cost?, total}` — `project` the
  directory most of its tokens were spent in, `first`/`last` the times of
  its first and last counted request (unix ms), `total` every token of
  the row.

`usage.changed {scanning, scanned_at?}` goes to watchers when a scan
counted new usage or the first scan finished, at most once per 30 s (a
change within that time is sent when it ends). It carries no numbers:
the app calls `usage.get`. It is not in the event log, so one missed
while the bridge reconnects is not replayed: call `usage.get` after a
reconnect. A stagent before 0.19.0 answers `usage.get` with
`unknown_method`. Such a host is older than the pinned release, so the
app has it updated as a whole anyway ("Versions and compatibility"); the
app still shows that answer as 「stagent の更新が要ります」 in the usage
summary and on the usage screen, only as a safety net (as the host
screen offers the update on `unknown_method`). Keys missing from an
answer (`limits`, `config.get`'s `usage.private_api`) are read as their
defaults (none, off), never as a sign of an older host.

#### Limit windows

(Since 0.19.0, #1559.) A subscription's usage is counted in limit
windows (上限の枠), each with the share of it used and a reset time:
Claude's 5 hours (`five_hour`) and 7
days (`seven_day`). The daemon keeps the last value of each window of
each account in `state/usage-limits.json` (written by the daemon only;
`{version: 1, accounts: [UsageLimits…]}`, a file of another version is
read as empty) and `usage.get` returns them in `limits[]`, one item per
account:

```json
{"harness": "claude", "config_dir": "/home/u/.claude", "windows": [
  {"window": "five_hour", "used_percent": 42, "resets_at": 1763100000000,
   "source": "statusline", "measured_at": 1763090000000},
  {"window": "seven_day", "reset": true, "resets_at": 1763000000000,
   "source": "statusline", "measured_at": 1762990000000}]}
```

- An account is a harness and its configuration directory: for claude
  `CLAUDE_CONFIG_DIR` (as a clean path), else `~/.claude`; for codex `CODEX_HOME`, else
  `~/.codex` (since 0.19.0, #1560). Accounts come in the harness
  order of the registry, then by `config_dir`; windows `five_hour`,
  `seven_day`, then the windows of one model or quota group
  (`seven_day_<x>`, `five_hour_<x>`, x lowercase letters and digits; in
  the order they were first measured), then any other by id (ignore ids
  you do not know). A Codex window of another length is `<minutes>m`
  (e.g. `1440m`). For antigravity (since 0.25.0, #1899) the account is
  Antigravity CLI's home, `~/.gemini/antigravity-cli`.
- `account_key` (optional): an opaque digest identifying the logged-in
  account across hosts. Compare it together with `harness`, not with
  `config_dir`. Absent when logged out, when no stable identity is
  available, or for requests from a coding agent's process tree. Do not
  merge accounts on the basis of a missing key.
- `label` (optional, since 0.25.0, #1899): the name of the quota group a scoped
  window counts, as the harness wrote it (Antigravity's `Claude and GPT
  models`); absent on every other window (Claude's `seven_day_<model>`
  has none).
- `plan` (optional, #1560): the account's plan when the harness tells it
  (Codex `plan_type`: `plus`, `pro`, …).
- `used_percent`: the share of the window's limit used, 0–100 (may be
  fractional). `resets_at`: when the window starts over; `measured_at`:
  when the value was measured — when the daemon received it
  (`statusline`), the time of the event (`codex_rollout`) (both unix ms).
- `source`, how the value was measured (測り方): `statusline` — Claude
  Code's statusLine input, relayed by `stagent statusline claude` (see
  "Command-line tools"); `codex_rollout` — the `rate_limits` of Codex's
  `token_count` events in its rollouts (below); `private_api` — the
  harness's undocumented usage API (since 0.19.0, #1563; see "Private
  API"); `omp_usage` — what omp (oh-my-pi) tells (since 0.19.1; see "omp
  usage"); `antigravity_usage` — what Antigravity CLI's `/usage` tells
  (since 0.25.0, #1899; see "Antigravity usage"). Items may gain keys: ignore
  what you do not know.
- `error` (optional, since 0.19.0, #1563): the last failure of the
  private API for the window's account, `{code, message, at, retry_at?}`
  (see "Private API"); the value beside it, if any, is the last one
  measured. A window may carry only an error (no `used_percent`,
  `resets_at` and `measured_at` 0) when the API failed before anything
  was measured. Present only while `usage.private_api` is on for the
  harness and no call succeeded since.
- `reset: true`: `resets_at` has passed. The value measured before it no
  longer holds and is not returned (`used_percent` is absent); the
  window shows as started over until a new value comes.

A value replaces the one kept unless it is the same window (the reset
times within 60 s of each other) measured earlier (`measured_at`) or with
a lower share, or an older window (an earlier reset time): several
sessions report, and the one reporting last may hold an older value; a
restarted daemon reads the newest rollout event again, however old. A
report holding only one window leaves the other as it was. A new window
(a later reset) may start lower.
`usage.changed` goes to watchers when a share or a reset time changed
(same throttle). The values survive a restart of the daemon.

`usage.report` (a notification: no `id`, no reply) is how the relay
brings them; the app does not call it and the bridge does not forward
it. It is served to coding agents' process trees (it runs under
claude; ADR 0004): `{config_dir, session_id?, transcript_path?,
rate_limits}` (the harness is claude, the source `statusline`),
`rate_limits` the statusLine input's object as it came. Of it the daemon
reads `five_hour` and
`seven_day`: `used_percentage` (else `utilization`; a number or a string
holding one) and `resets_at` (unix seconds — or milliseconds when that
large — or an RFC 3339 string); a window missing either is left out, as
is `spend_limit`. Because an agent can send it, the daemon takes a report
only when `config_dir` is a clean absolute path (`filepath.Clean` of
itself) whose `settings.json` the manifest records the relay in
(`integrate --statusline`), `config_dir` and `transcript_path` are at
most 4096 bytes, `session_id` at most 256, `rate_limits` at most 16 KiB,
and every window read has a share from 0 to 100 and a reset time within
8 days of now; any other report changes nothing.

`codex_rollout` (since 0.19.0, #1560): the usage scan (every 10 s and on
`usage.get`) reads the `rate_limits` of every `event_msg` `token_count`
line of the rollouts in `<CODEX_HOME>/sessions` (also those with `info:
null`): `primary` and `secondary`, each with `used_percent` (else
`used_percentage`), the reset (`resets_at` in unix seconds, else
`resets_in_seconds` added to the event's `timestamp`) and the length
(`window_minutes`, else `limit_window_seconds`). 300 minutes (±1) is
`five_hour`, 10080 (±1) `seven_day`, another length `<minutes>m`;
without a length `primary` is `five_hour` and `secondary` `seven_day`.
A window missing its share or reset is left out; a line with
`rate_limits` null, empty or with both windows null changes nothing.
Of all the rollouts, the newest event's windows (and `plan_type`) are
the account's measurement, kept under the rules above.

**Notifications** (since 0.19.0, #1562), reason `usage_limit`. Whenever
a window's value is taken (whatever measured it) and at every usage scan
(every 10 s: a reset time passing), the daemon compares the windows with
what it notified, kept in `state/usage-alerts.json` (written by the
daemon only; `{version: 1, windows: [...]}`, a file of another version
is read as empty), so a restart notifies nothing again:

- A window passing 80% notifies once (level `warn`), passing 100% once
  (level `error`; a jump straight to 100% notifies 100% only), per window
  and reset time: the same window (reset times within 60 s of each other)
  never notifies a threshold twice; a new window (a later reset) starts
  over.
- A window that reached 100% notifies once more when it resets (level
  `info`): its reset time passed, or a new window came.
- A value measured (`measured_at`) more than an hour before is not
  compared: a statusLine that stopped, a rollout written earlier.

The notification has `title` the service and the window in
`notify.lang` (`Claude 5h`, `Codex Week`, `Codex 24h`, `Antigravity 5h`,
the weekly window of a model `Claude Week (Opus)`, a labelled window by
its quota group `Antigravity 5h (Claude and GPT models)`, `Antigravity
Week (Gemini 4 Argon)`; ja `Claude 5時間`, `Claude 週`, `Claude
週（Opus）`, `Antigravity 5時間（Claude and GPT models）`, `Antigravity
週（Gemini 4 Argon）`), `body` a fixed phrase with the reset time on the
host's wall clock (`HH:mm`, with `M/D` before it when a day or more
away): en "80% used · resets at 14:20", "100% used · resets at
14:20", "Reset"; ja "80% を使いました · 14:20 にリセット", "100% を使いました
· 14:20 にリセット", "リセットされました". It has no `session_id` but
`harness`, `window` and `resets_at` (the window's reset time as first
seen, unix ms). It is emitted as an event and pushed when
`notify.reasons.usage_limit` is on (default) and no app is in the
foreground; a push is titled `<label> · Claude 5h`. On ntfy its sequence
ID is `usage_<harness>_<8 hex: FNV-1a of config_dir>_<window>_<resets_at
in unix seconds>` (80%, 100% and the reset of one window replace one
another); on Discord and Telegram it replaces the window's previous
message; nothing clears it. Its links carry `u=<harness>` (see "Click
link").

#### Private API

(Since 0.19.0, #1563.) When `config.json`'s `usage.private_api.claude` or
`.codex` is true (both default false; set with `config.set`, which coding
agents' process trees are refused, ADR 0004), the daemon also calls that
harness's undocumented usage API and records what it answers with
source `private_api` under the rules above (the newest measurement wins,
mixed with the statusLine's and the rollouts'). It is a help that may
break at any time. While both are false no HTTP request is made.

- **Claude**: `GET https://api.anthropic.com/api/oauth/usage` with
  `Authorization: Bearer <accessToken>`, `anthropic-beta:
  oauth-2025-04-20` and `User-Agent: claude-code/2.1.0` — the endpoint
  serves Claude Code's own login, so stagent names itself as Claude Code
  in case the API turns other clients away (whether the real API needs it
  is to be checked, #1564; the version is fixed, nothing read depends on
  it). The token is Claude Code's `claudeAiOauth.accessToken`:
  on macOS from the Keychain item of service `Claude Code-credentials`
  (with `CLAUDE_CONFIG_DIR` set, `Claude Code-credentials-<first 8 hex
  digits of the SHA-256 of the variable as set>`), read with
  `/usr/bin/security find-generic-password`; else (or when that fails)
  `<config dir>/.credentials.json`. A token whose `expiresAt` has passed
  is not sent (`unauthorized`). Read: `five_hour`, `seven_day`, the weekly
  windows of a model (`seven_day_<model>`, the model lowercase letters and
  digits, e.g. `seven_day_opus`), each `utilization` (or
  `used_percentage`; a number or a string) with
  `resets_at` (unix seconds or milliseconds, or RFC 3339), and
  `extra_usage` (超過の課金) when `is_enabled`, its `utilization` with no
  reset time (`resets_at` 0, never `reset`). Window order: `five_hour`,
  `seven_day`, `seven_day_<model>`, others, `extra_usage`. The account
  is the daemon's `CLAUDE_CONFIG_DIR` as a clean path (a trailing `/`
  dropped, as the relay reports it), else `~/.claude`.
- **Codex**: `GET https://chatgpt.com/backend-api/wham/usage` with
  `Authorization: Bearer <tokens.access_token>` and `ChatGPT-Account-Id:
  <tokens.account_id>` from `<CODEX_HOME>/auth.json`. Read: `plan_type`
  and `rate_limit.primary_window` / `secondary_window` like the rollouts'
  windows (`used_percent`, the length `limit_window_seconds`, the reset
  `reset_at` in unix seconds else `reset_after_seconds` from now). The
  account is `CODEX_HOME`, else `~/.codex`.
- The tokens are only read: never refreshed, never written; the
  credentials, the Keychain and `auth.json` are left byte for byte. No
  token goes into a log line, an error, `doctor` or a file of stagent's.
  Each call times out after 10 s.
- **When**: only while an app watches in the foreground (`presence.set`),
  at most once per 15 minutes per harness (at once when the app comes to
  the front and the 15 minutes are over, or when the key is turned on);
  `usage.get` with `refresh_limits: true` (the usage screen opened; from a
  connection that is not a coding agent's) calls when the last call was
  5 minutes ago or more. After a failure the next call waits 30 s × 2^n
  (n the failures in a row before it) up to 15 minutes; a `429` waits at
  least until its `Retry-After` (seconds or an HTTP date); a `401`
  (refused token or expired), `403` (the token lacks the scope) or no
  token waits an hour. These waits hold for `refresh_limits` too, and
  last only while the daemon runs.
- **Errors**: a failed call sets `error` on every window of the account
  (`five_hour` and `seven_day`, carrying only the error, when it has
  none), keeping the values. `code`: `rate_limited` (429), `unauthorized`
  (401 or an expired token: starting the harness renews the login),
  `forbidden` (403: cannot be measured this way), `no_credentials` (no
  token), `server` (another status, 5xx), `network` (no answer within
  10 s), `bad_response` (not the JSON expected). `message` is English for
  logs; `at` is when it failed and `retry_at` the earliest next call (both
  unix ms). A successful call drops the account's errors; turning the key
  off drops that harness's errors (the values stay), and what a call
  still in flight then brings. `usage.changed` goes out when an error's
  code or retry time changes.

#### omp usage

(Since 0.19.1.) When omp (oh-my-pi) is installed — found on the daemon's
`PATH`, else in the per-user tool directories (`~/.local/bin`, `~/.bun/bin`,
…) — the daemon runs omp's own command for the limit windows of the
Claude and Codex logins omp holds, with no setting. stagent never reads
omp's tokens; omp calls the providers and refreshes its login itself.
Not run when `STAGENT_HOME` is set.

- `omp usage --history --json --days 1` (omp's hourly snapshots, no
  provider call) at daemon start and every 2 minutes; per limit the newest
  entry (`recordedAt`, `limitId` `<provider>:<window>[:<tier>]`,
  `usedFraction`, `resetsAt`). `measured_at` is the newest `recordedAt`.
- `omp usage --json` (omp calls the providers) only when the private API
  would be called (the schedule of "Private API": in front at most once
  per 15 minutes, `refresh_limits` after 5 minutes, the same waits after
  a failure), whether or not `usage.private_api` is on. The waits apply
  per provider. A single-provider refresh passes `--provider anthropic`
  or `--provider openai-codex` to omp. For each provider and identifiable
  account use the report with the newest `fetchedAt` (`measured_at`); its `limits`
  with `amount.unit` `percent`.
- Each run times out after 15 s. Providers: `anthropic` → `claude`, its
  account the one the statusLine and the private API record under
  (`CLAUDE_CONFIG_DIR`, else `~/.claude`); `openai-codex` → `codex`
  (`CODEX_HOME`, else `~/.codex`); others are ignored. Live reports with
  an account key join the native login only when the keys match. History
  alone never establishes a login.
- Windows: `5h` → `five_hour`, `7d` → `seven_day`, `7d` with
  `scope.tier` X → `seven_day_<x>` (lowercase, e.g. `seven_day_fable`),
  another window by its `durationMs` (`<minutes>m`); a window omp does
  not send (Anthropic sends no five-hour window on some plans) is not
  listed. `used_percent` = `usedFraction` × 100 (two decimals),
  `resets_at` = `resetsAt`.
- A failed live run (exit status, timeout: `command_failed`; output not
  the JSON expected: `bad_response`) sets `error` on the windows of the
  harnesses omp measured before, like the private API's; a successful
  omp run drops them. A failed history run is only logged.

#### Antigravity usage

(Since 0.25.0, #1899.) When Antigravity CLI is installed — `agy` found on the
daemon's `PATH`, else in the per-user tool directories (`~/.local/bin`,
…) — the daemon runs `agy -p /usage --output-format json`, a read-only
slash command in print mode (no agent turn, no quota spent, no
conversation left, no hook events), for the quota of the account agy is
logged in to, with no setting. agy calls Google's quota API with its own
login; stagent never reads agy's token. The daemon checks the current
OAuth account with `agy login --status` alongside `/usage`. Not run when
`STAGENT_HOME` is set.

- Run only when the private API would be called (the schedule of
  "Private API": in front at most once per 15 minutes, `refresh_limits`
  after 5 minutes, the same waits after a failure), whether or not
  `usage.private_api` is on; from the temporary directory, with the
  daemon's environment; timed out after 30 s.
- The account: `antigravity`, `config_dir` Antigravity CLI's home
  (`~/.gemini/antigravity-cli`) as a clean absolute path. `measured_at`
  is when the answer came.
- Read: `status` `SUCCESS` and `command.data.groups[].buckets[]`. A
  bucket with a `remaining_fraction` is a window (a disabled one has none
  and is left out): `used_percent` = (1 − `remaining_fraction`) × 100,
  two decimals, within 0–100; `resets_at` = `reset_time` (RFC 3339).
  `window` `5h` is the base `five_hour`, `weekly` `seven_day`; another
  `window` is left out. The buckets `gemini-5h` / `gemini-weekly` (the
  "Gemini Models" group, Antigravity's own models) are plain `five_hour`
  / `seven_day`; any other is `<base>_<scope>`, scope the bucket id
  without a trailing `-5h` / `-weekly`, lowercased, every character
  outside `[a-z0-9]` dropped (`3p-5h` → `five_hour_3p`,
  `gemini-argon-wtu-weekly` → `seven_day_geminiargonwtu`; an empty scope
  is left out), with `label` the group's `name`. Order: `five_hour`,
  `seven_day`, then the scoped ones as agy lists them.
- A failed run (exit status, timeout: `command_failed`; output not the
  JSON expected or `status` not `SUCCESS`: `bad_response`) sets `error`
  on the windows of the antigravity account when it has any (measured
  earlier, or kept in `usage-limits.json`); an account never measured —
  agy logged in with an API key (`GEMINI_API_KEY`, whose `/usage` fails)
  or not at all — gets no windows, the failure only logged. A successful
  run drops the errors.

#### Click link

A push links to the session it is about (`h=<host_id>`, `s=<session
id>`), or to the host only (`h`) when it is about no session (a digest,
`notify.test`). Which link depends on the channel:

| channel | link | pushes linked |
|---|---|---|
| ntfy (`Click`) | `notify.click_base` with `h` and `s` added to its query, e.g. `sshtermx://open?h=<host_id>&s=<session id>` | every push (`h` only without a session) |
| chat destination (a button, on Slack a link; see "Chat destinations") | `notify.click_page` with `h` and `s` in its fragment, e.g. `https://sshterm.iru-yo.com/open#h=<host_id>&s=<session id>` | a push of one session only: none for a digest, `notify.test` or a push of no session |
| generic webhook (`click_url`) | as the chat destination | every push (`#h=<host_id>` only without a session) |

A schedule's notification links `sc=<schedule id>` and, for a run's
result, `r=<run id>` instead of `s` (`sshtermx://open?h=…&r=…&sc=…`, in
the fragment likewise); a digest folding some schedule's notification
links an empty `sc=` (the host's schedules). A limit window's
notification (reason `usage_limit`, since 0.19.0, #1562) links
`u=<harness>` instead of `s` (`sshtermx://open?h=…&u=claude`: the host's
usage screen), a digest folding one an empty `u=` (as does any at `notify.content` `minimal`). A delegation request's
push (reason `delegation`, since 0.31.0) links `dl=<delegation id>`
instead of `s`, one about suggestions (reason `suggestion`, since 0.38.0)
`sg=1`. A host question's push (reason `ask`, since 0.42.0) links
`ask=<id>` (`sshtermx://open?ask=…&h=…`, `#h=…&ask=…`; see "Host questions").

The fragment is `h=<host_id>&s=<session id>` (form-encoded, `h` first);
it never reaches the open page's server, but the message — link included —
stays with the chat service. Nothing else goes into a link. An empty
`click_base` or `click_page` (or a host without `host_id`) means no link
on its channels: no `Click`, no button, no `click_url`. stagent knows no
app scheme and no page: the app sets both.

#### Push notifications

Every notification is a `notification` event for the app. It is also
pushed (ntfy, webhook, chat) only when all of these hold:

- It is about a session started through stagent. Hooks of programs that
  were not (an IDE, `claude -p`, the SDK; no `STAGENT_SESSION_ID` and no
  known conversation) stay in-app.
- `notify.reasons` selects its reason. By default `needs_approval`,
  `waiting_input`, `turn_complete` and abnormal `exited` (level `warn`:
  an exit code other than 0, or a lost session — not a session a client
  hung up) are pushed; a normal `exited` and `terminal` are not (before
  0.4.0 everything was). A `turn_complete` at level `warn` (a program's
  error) is `failed`'s (since 0.32.0), on unless set as `turn_complete`
  is. A muted session (see "Muting") raises no notification at all.
- Not `notify.skip_when_claude_app_notifies` with a session whose latest
  hook ran with `CLAUDE_CODE_BRIDGE_SESSION_ID` (claude connected to
  Remote Control: the Claude app notifies too). Claude's own settings are
  not read.
- No app in the foreground watching this host: a connection that has a
  `watch` and last sent `presence.set {foreground: true}`. A closed
  connection is not in the foreground, and a live `watch` alone never
  means it is (the app keeps its connection in the background). The
  bridge restores the app's foreground together with its watch after a
  daemon restart.
- Nobody present at the session (在席): no keystroke at a terminal on the
  host (`last_local_input_at`: the passthrough session's own terminal,
  `stagent attach` or the desktop app's terminal tab) within the last
  60 s, nor within the last 10 min while
  that terminal has the focus (`focused`; terminals that send no focus
  reports count by keystrokes alone), and no file at the holder's
  `$CLAUDE_CLIENT_PRESENCE_FILE` (`presence_file`; it applies to every
  session, handed-off ones included). A handed-off session without such
  input counts as absent.

A push of a `passthrough` session waits 15 s first. These 60 s, 10 min
and 15 s are fixed. Presence and the foreground are checked when the push
goes out (after the wait).

**What a push carries** (`notify.content`, since 0.41.0, #2499). Pushes
pass through ntfy, the webhook or the chat service without end-to-end
encryption, so the daemon reduces them before they leave the host:

| `content` | title | body |
|---|---|---|
| `minimal` | `SSH Term` | a fixed phrase in `notify.lang`: what kind of notification it is |
| `project` | the host label, the harness and the project's folder (`開発機 · claude · api`) | a fixed phrase; no tool name, no question |
| `full` (default) | the host label, then the task, agent and folder, or the nickname (often the first line of the first prompt); a schedule's name | the phrase, with the tool name of an approval, or the question the agent asked |

- It holds for every channel, every reason and `notify.test`; a value the
  daemon does not know (a hand-edited `config.json`) counts as `minimal`.
  The `notification` event is never reduced: it reaches the app over SSH.
- A title of `project` holds no name that may come from an instruction or
  from a program: no nickname (given by the user or not: a restored
  session's no longer tells), no task name or number, no schedule name (by
  default its prompt's start), no name from the program's status. In a
  worktree the folder is the source checkout's, as a worktree's own name
  may be a delegation's title. A schedule is called by its agent and
  folder, a command one by its folder. Limit windows, suggestions,
  delegation requests and host questions keep their titles, made of
  phrases and service names.
- In `project`, bodies stagent writes from its own phrases stay whole
  (`Exited with code 2`, a schedule's result, `80% used · resets at
  15:04`). In `minimal` they carry no value and no name (`Exited`, `A
  schedule has news`, `A usage limit has news`).
- A digest of `project` lists its notifications as reduced; one of
  `minimal` has its count alone as its body (`2 approvals requested`).
- The links stay, and with them `host_id` and the id of the session,
  schedule and run, delegation request or host question; so do `reason`, `level`,
  `count` and `question` (a webhook's JSON, ntfy's tags and priority, the
  emoji). In `minimal` a limit window's push drops `harness`, `window`
  and `resets_at`, links an empty `u=`, and its sequence ID is a hash.
- The reduced text is also what `state/chat-messages.json` keeps and the
  resolved edit writes. When `content` is lowered, the messages kept
  there lose their body at once, and their title becomes what the level
  allows (`SSH Term` for `minimal`, and for a message an older stagent
  sent): their resolved edit then carries no more than that. A
  message already on the service otherwise stays as it was sent.
- `config.get` shows the effective `content`; no `content` there means a
  stagent before 0.41.0, which pushes everything whatever was set.

A session settles what its notifications are about when its approval
closes (answered anywhere, or the turn moved on), when it goes back to
`working` — by a hook (a prompt was submitted, a question answered) for
what a hook raised, by the terminal for what the terminal raised — or when
it ends. Its pushes
still waiting (or in the digest window) are then dropped, and the one
already pushed is cleared on ntfy (`PUT <topic>/<sequence id>/clear`:
marked read and removed from the notification drawer; replacing and
clearing work on Android). Nothing is deleted. A server without
sequence IDs or clear (ntfy before 2.16) gets plain notifications: the
daemon logs one line (once for replacing, per failed clear) and keeps
going; it never checks the server's version and adds no cooldown beyond
`debounce_ms` and the digest. A failed clear is not a failed push
(`last_error`).

On the chat destination (see "Chat destinations"), Discord and Telegram
replace and resolve too; the daemon keeps the ids of the messages they
took:

- Replace: the next message of a session is sent first, then the
  session's older message is deleted (Discord `DELETE
  /webhooks/<id>/<token>/messages/<message id>`, Telegram
  `deleteMessage`), so one unresolved message per session stays in the
  channel. A message the service does not delete (Telegram's after 48
  hours, another refusal) is edited to resolved instead (below).
- Resolve: when the session settles (above), its message is edited, not
  deleted: ☑️ in place of the reason's emoji and `（解決済み）` after the
  title in `notify.lang` (en ` (resolved)`, ko ` (해결됨)`, zh
  `（已解决）`), the body unchanged and the same link button. Discord
  `PATCH` of the same path (`?with_components=true` with the button) with
  a grey embed (`0x99AAB5`) and `components` sent again; Telegram
  `editMessageText {chat_id, message_id, text, link_preview_options}`
  with `reply_markup` sent again (without it the button would go). Then
  the daemon forgets the message.
- Digest: a digest's message remembers the sessions in it and is edited
  to resolved once all of them have settled. A later message of one of
  them never deletes the digest; replacing deletes a session's own
  messages only. A digest replaces the older own messages of its
  sessions.
- Slack (Incoming Webhooks name no message) only gets pushes: nothing is
  deleted or edited.
- The daemon keeps the unresolved messages in `state/chat-messages.json`
  (mode 0600): per message its sessions (a digest: those not settled
  yet), the Discord message id or the Telegram chat id and message id,
  the time it was sent, the SHA-256 of the `notify.chat.url` it went
  through — never the URL or its token — the `notify.content` it was sent
  with (absent: `full`), and the title, body and link the resolved edit
  writes again. The file is written when a message is
  sent and when one is let go. After a restart, a message of a session
  whose holder still answers is the session's again (resolved when it
  settles); any other is edited to resolved at once.
- When `notify.chat.url` changes or `chat` is removed, the messages sent
  through the old URL are forgotten without an edit: they stay as they
  look.
- A failed delete or edit is not a failed push (`last_error`) and is not
  retried: a 404 (the message, webhook or bot's chat is gone) lets the
  message go; a 429 or a connection error lets it go with one log line;
  a refused delete is followed by the resolved edit, and a refused edit
  lets the message go with one log line.

The generic webhook (`notify.webhook`) gets no clear: a receiver that
turns every POST into a notification would show one for it.

`notify.lang` (`en` default, `ja`, `ko`, `zh`) is the language of the
fixed phrases stagent writes — notification bodies such as `Turn
complete`, digest titles and the `notify.test` body — in events and
pushes alike. `reason` never changes; the app can build its own text from
it.

`notify.last_error` (in the `config.get` / `config.set` result and in
`stagent doctor`) holds, per channel (`ntfy`, `webhook`, `chat`), the last
failed push: `{at (unix ms), status? (HTTP status; absent for a
connection error), error, kind? (chat only)}`. A successful push to the channel removes its
entry; channels without a failure are absent and `last_error` is `{}` when
none failed. `error` is the HTTP status line (`429 Too Many Requests`) or
the connection error, never the ntfy topic, the webhook URL or the chat
URL; `notify.test`'s `unavailable` message is built the same way (a chat
URL that names no service, in a hand-edited `config.json`, fails with the
list of formats). Queued pushes and
`notify.test` both count. The daemon keeps the entries in
`state/notify-errors.json` (mode 0600), so they survive its restarts,
next to `state/chat-messages.json` (mode 0600, the chat destination's
unresolved messages, see above).

The chat destination's `error` is the status line followed by the
service's short reason, `<status line>: <reason>` — Discord's `message`
and `(code)`, Telegram's `description`, Slack's body when it is only
lowercase letters and `_` — e.g. `404 Not Found: Unknown Webhook (10015)`,
`403 Forbidden: bot was blocked by the user`, `404 Not Found:
channel_not_found`. The reason is 200 characters at most, without control
characters (and without the status line's own text repeated); a reason
holding the URL, a token (the webhook token, the bot token) or the URL's
path is dropped whole, leaving the status line: the URL and its tokens
never show. Its `kind` says what failed (a client that does not know the
value shows `error`):

| `kind` | failure |
|---|---|
| `revoked` | the service disabled the destination: Discord codes 10015 (Unknown Webhook) and 50027 (Invalid Webhook Token), Telegram 401, Slack `no_service`, `no_active_hooks`, `invalid_token`, `team_disabled`, `no_team` |
| `unreachable` | the destination cannot be reached: Telegram 403 (bot blocked, removed from the group, never messaged) and 400 `chat not found` or a group upgraded to a supergroup (stagent does not follow `migrate_to_chat_id`: get the new chat id), Slack `channel_not_found`, `channel_is_archived`, `action_prohibited` |
| `rate_limited` | 429 |
| `rejected` | any other 4xx (the message stagent built was refused) |
| `server` | 5xx |
| `network` | no status line (connection error, timeout) |

Telegram is classified by its `error_code`, not the `description` text
(except for the two 400s above). A queued push answered 429 whose wait —
Discord's JSON `retry_after` (seconds, fractional) or `Retry-After`,
Telegram's `parameters.retry_after`, Slack's `Retry-After` — is 5 s
(`notify.Timeout`) or less is sent once more after that wait (the worker
waits: other channels' pushes wait with it); a longer or unnamed wait
drops the push. Only a failed resend is recorded. `notify.test` is never
resent (it fails right away, kind `rate_limited`), and neither is a 5xx
or a network failure. Pushes keep going after any failure, `revoked` and
`unreachable` included (fixing it on the service side is enough); while
the same kind repeats, the daemon logs only the first. `config.set`
changing `notify.chat.url` (to `null` included) removes `last_error.chat`:
a failure of the old URL says nothing about the new one, so a push still
queued for the old URL does not bring it back; `enabled: false` alone
keeps it.

If the daemon restarts while the bridge is connected, daemon requests in
flight fail with `unavailable` and the bridge restores the watch itself:
events the app missed arrive as `event`, every current session as
`session.updated`, sessions that disappeared as `session.removed`, every
current task as `task.updated`, tasks that disappeared as `task.removed`,
the current `unwrapped` list (empty after a restart) as `unwrapped.updated`,
and the current `stopped` list as `stopped.updated` (empty from a stagent
before 0.21.0). The
app needs no daemon-restart handling. Session requests go to the holders
directly and are unaffected.

#### Chat destinations (`notify.chat`)

`notify.chat {enabled, url}` sends every push to a chat service in the
service's own message format; stagent builds it (no template). It is a
channel of its own (`chat` in `last_error` and `notify.test`), next to
the generic webhook (`notify.webhook`, which gets the `notification`
object with `click_url?` added): both can be enabled and both get every push. `url` is
one line and names the service:

| service | `url` |
|---|---|
| Discord | `https://discord.com/api/webhooks/<id>/<token>` (also `discordapp.com`) or `discord://<id>/<token>` |
| Slack (Incoming Webhook) | `https://hooks.slack.com/services/<a>/<b>/<c>` or `slack://<a>/<b>/<c>` |
| Telegram | `tgram://<bot token>/<chat id>` |

`config.set` refuses (`bad_request`, nothing written) any other `url`: an
https URL on another host or path, with a port, user, query or fragment,
a Discord id that is not a number, a Telegram bot token not of the form
`<number>:<letters, digits, _ and ->` or a chat id that is neither a
number (negative for groups) nor `@<channel name>`. Slack Workflow
Builder webhooks (`https://hooks.slack.com/triggers/…`, `/workflows/…`)
are refused too: they take the generic webhook. Whether the destination
answers is `notify.test`'s job (`{channels: ["chat"]}`).

A message starts with the emoji of its `reason` (🔒 `needs_approval`, ⏳
`waiting_input` — ❓ when it is about a question the agent asked
(`question`, since 0.20.0) —, ✅ `turn_complete`, ⚠️ abnormal / 🏁 normal
`exited`, 🔔 `digest`; none for `terminal` and `test`), then the
host-labelled title, then on the next line the body (the fixed phrase in
`notify.lang`; for a question the question itself, see "Questions"; less
with a lower `notify.content`, see "What a push carries"; ntfy tags a
question `question`):

| service | request (JSON, `Content-Type: application/json`) | the message's ids |
|---|---|---|
| Discord | `POST https://discord.com/api/webhooks/<id>/<token>?wait=true` `{embeds: [{title, description: body, color?}], allowed_mentions: {parse: []}}`; `color` is yellow (`0xFEE75C`) for level `warn`; no mention in the text pings. With a link: `&with_components=true` and `components: [{type: 1, components: [{type: 2, style: 5, label, url}]}]` (a link button) | the reply's `id` |
| Slack | `POST https://hooks.slack.com/services/<a>/<b>/<c>` `{text: "*<title>*\n<body>", unfurl_links: false}`; `&`, `<` and `>` escaped (`&amp;` `&lt;` `&gt;`), so no link or mention of the text's own. With a link: `\n<url\|label>` at the end of `text` (the url's `&` as `&amp;`) | none (Incoming Webhooks name no message) |
| Telegram | `POST https://api.telegram.org/bot<bot token>/sendMessage` `{chat_id, text: "<title>\n<body>", link_preview_options: {is_disabled: true}}`; no `parse_mode`: plain text. With a link: `reply_markup: {inline_keyboard: [[{text: label, url}]]}` (a url button) | the reply's `result.chat.id` and `result.message_id` |

The link (see "Click link") is the open page `notify.click_page` with
`#h=<host_id>&s=<session id>`, only on a push of one session; `label` is
`Open in SSH Term` in `notify.lang` (ja `SSH Term で開く`, ko `SSH
Term에서 열기`, zh `在 SSH Term 中打开`).

Discord and Telegram messages are replaced and resolved (see "Push
notifications"); Slack messages are only sent.

`url` is a secret: anyone who knows it can post to the channel, and a
Telegram one holds the bot token, which controls the bot. The host keeps
it in plain text in `config.json` (mode 0600; Windows has no permission
bits), and `config.get` returns it. It never goes into `last_error`,
`notify.test`'s errors (`config.set`'s `bad_request` names the formats,
not the URL), `stagent doctor`, the logs or `state/chat-messages.json`.

### Notifications

| method | params |
|---|---|
| `event` | `Event` |
| `session.updated` | `Session` (full object; replaces the previous one) |
| `session.removed` | `{id}` |
| `output` | `{id, data, reset?, end?}` |
| `resize` | `{id, cols, rows}` |
| `closed` | `{id, exit_code}` |
| `transcript` | `{session_id?, path, messages[]}` |
| `unwrapped.updated` | `{unwrapped[]}` (the whole current list of `UnwrappedLaunch`; replaces the previous one) |
| `stopped.updated` | `{stopped[], shells[]}` (the whole current lists of `StoppedAgent` and, since 0.32.0, `StoppedShell`; they replace the previous ones; since 0.21.0) |
| `delegation.changed` | `{delegation}` — a `Delegation` added or changed (replaces the previous one; since 0.31.0, see "Delegation requests") |
| `task.updated` | `Task` (full object, added or changed; replaces the previous one) |
| `task.removed` | `{id, kept_branch?}` — `kept_branch`: the branch `task.remove` kept (see "Removing a task") |
| `schedule.changed` | `{id, entry?}` — `entry`: the `ScheduleEntry` now, omitted when the schedule was removed (see "Schedules") |
| `suggestion.changed` | `SuggestionState` — the settings, the newest run or the suggestions changed (replaces the previous one; since 0.38.0, see "Suggestions") |
| `ask.opened` | `HostAsk` — a host question opened, to a watch that takes them (since 0.42.0; see "Host questions") |
| `ask.closed` | `{id, reason}` — a host question closed (`answered`, `dismissed`, `expired`, `gone`, `refused`; since 0.42.0) |
| `usage.changed` | `{scanning, scanned_at?}` — new usage was counted, the first scan finished, or a limit window changed (since 0.19.0, #1559); at most once per 30 s (since 0.19.0, #1557; see "Usage", "Limit windows") |
| `host_screen.frame` | `{seq, data, width, height}` (see "Host screen") |
| `host_screen.state` | `{state: "live"\|"gone", title?, url?}` (see "Host screen") |
| `relay.progress` | `{relay_id, stage, done?, total?}` — a stage of `relay.prepare` or `relay.start` began or moved on, on the connection that sent it (since 0.26.0; see "Relay") |
| `open_url` | `{url, session_id?}` — open `url` in the browser of the app's machine (`browser.open`, `stagent open`; since 0.32.0). A URL whose host is the host's loopback (`localhost`, `127.0.0.1`, `[::1]`, `0.0.0.0`) means a port there: the app forwards it first (SSH `direct-tcpip` to that host and port, from the same port on its own loopback when free) and opens the URL with the host and port rewritten to the forward's |

## Objects

`Session`: `id, harness (claude|codex|omp|pi|copilot|qwen|opencode|grok|antigravity|other), command_harness
(claude|codex|omp|pi|copilot|qwen|opencode|grok|antigravity|other), command[], cwd, pid,
holder_pid, mode (passthrough|detached), attached, state (working|idle|
waiting_input|needs_approval|exited), state_source (program|hook|terminal|activity|
process), state_since?, title?, foreground?, foreground_cwd?, nickname?, nickname_auto?, muted?, groups?, conversation_id?, transcript_path?, last_message?,
last_tool?, question?, children_working?, program?, cols, rows, started_at, last_activity_at, last_local_input_at?,
last_input_at?, focused?, presence_file?, exit_code?, task_id?, schedule_id?,
run_id?, relay?, limit_stop?, resume?, delegated_by?, ends_at?, ports?, permission?`.

`last_tool` (since 0.32.0) is the newest tool call in the agent's
transcript since its latest prompt, as one line: the tool and its summary
(`Edit /repo/src/Pricing.svelte`), as `stagent follow`'s chat view shows
the call's row. The daemon reads it only while an app watches, for a
session that is `working`, `needs_approval` or `waiting_input` and whose
transcript grew, at once and every 2 s (the newest 16 rows); a read that
finds no call keeps the one before. A new prompt drops it. An app shows
it as what the agent is doing when the program reports nothing itself
(`program`'s `msg`). Omitted when none, and by older daemons.

`ports` (since 0.32.0) are the TCP ports the session's program and its
descendants listen on that serve a page at `/`, `[Port]` sorted by
`port`: `{port, host}`, `host` being the address an SSH `direct-tcpip`
channel reaches it at — `127.0.0.1` when it listens on the IPv4 loopback
or every IPv4 address, else `::1` when on the IPv6 loopback or every IPv6
address, else the one address it listens on. The daemon looks them up
only while an app watches, at once and every 3 s (Linux:
`/proc/net/tcp{,6}` and the processes' open sockets; macOS: `lsof`;
Windows: `GetExtendedTcpTable`), and sends `session.updated` when they
change; an ended session has none, and with no app watching the last ones
are dropped. Omitted when none, and by older daemons. The app offers to
open each one: it forwards the port (as for `open_url`) and opens
`http://localhost:<local port>/`.

A port serves a page (since 0.32.1; 0.32.0 listed every port) when, asked
`GET / HTTP/1.1` with `Host: localhost:<port>` at `host`, it answers HTTP
within 1 s with any status but 400, 404, 405 and 426 — a dev server's
error page (5xx) or login (401, 403) still is one. A port that answers no
HTTP (another protocol, TLS, nothing within 1 s) or one of those four
statuses is left out: the agents and their MCP and IDE helpers listen on
localhost ports that answer so. The daemon checks a port when it appears
in the session's lookup and keeps the answer while the port stays there,
so one that goes away and comes back (a restarted server) is checked
again; one that served no page is checked again after 30 s (a server
still starting).

`permission` (since 0.41.0, #2500) is what the session's agent may do
without asking the user, `SessionPermission`: `{scope?, source?, mode?,
started_with?}` (see "What an agent may do without asking"). Every session
of a harness has it, `{}` when nothing tells; a session without it runs no
harness, or its daemon is older.

`state_since` (unix ms, host clock, since 0.27.0) is when the session entered
its `state`, for an app to show how long an agent has worked, waited for
the user or been done; `last_activity_at` cannot, as a working agent keeps
drawing its spinner. A move between `needs_approval` and `waiting_input`
keeps it: the user is kept waiting all along. A `working` from output
activity (`state_source` `activity`) that follows `idle` and goes back to
`idle` within `idle_after_ms` + 2 s, with no input written to the program
(`last_input_at`) and no hook saying the agent works, is taken for the
harness redrawing (the resize when an app opens the session again), and
the idle's `state_since` comes back. A session the daemon learns of when
its holder registers (a new one, or a running one after the daemon
restarted) starts at that time. Omitted by older daemons.

`nickname` (since 0.29.0) is the name the user gave the session (呼び名,
see "Nicknames"), or the one its first prompt gave (`nickname_auto`,
since 0.32.0); omitted when none. An app shows it in place of `title`
and any other name for the session.

`muted` (since 0.32.0) is set while the user muted the session (see
"Muting"); omitted otherwise.

`groups` (since 0.37.0) are the groups around the session, outermost first
(see "Groups"): `[{id, name?, number?, color?}]`. Empty
when the user took the session out of its groups; omitted when nobody ever
placed it, and by older daemons.

`ends_at` (since 0.32.0) is when the session's booked end comes (unix
ms, host clock; see "Closing with undo"); omitted when none.

`foreground` and `foreground_cwd` (since 0.33.0, #2171, Linux and
macOS) are the program in the foreground of the session's terminal —
what the user interacts with: the shell at its prompt (`zsh`), the
program it runs (`nvim`, `claude`) — and that program's working
directory, absolute (the shell's when the program's cannot be read).
The holder looks when output or input comes, at most once per second,
so they follow the session while `cwd` stays the directory it started
in. `foreground` is the command's file name (argv[0], without directory
or a login shell's `-`); for an interpreter (`node`, `python`, `bun`,
`deno`, `ruby`, `perl`, `php`, a shell) the script it runs (`node
…/.bin/vite` → `vite`, `python -m http.server` → `http.server`); a
launcher (`npm run`, `npx`, `pnpm`, `yarn`, `bun run`, `sh -c`, `env`,
`uv` …) stands for the program it started. Omitted while unknown, on
Windows, and by older daemons. An app may name the session from them
(`vite ~/dir`) when it has no nickname. Not to be confused with
`program`, the records the programs report themselves (OSC 7501, see
"Program status").

`limit_stop` and `resume` (since 0.31.0) are the limit stop the agent's
last turn ended on (`LimitStop`) and its booked resume at reset, or how
the last one went (`ResumeBooking`); omitted when none (see "Resume at
reset").

`delegated_by` (since 0.31.0) is the agent that asked for this session
through a delegation, `DelegatedBy`; only a delegation's child session
has it (see "Delegation requests").

`relay` (since 0.26.0) is the relay trace of the session's conversation,
`{source?, target?}` of `RelayLink` (see "Relay"); omitted when none.

`question` (since 0.20.0, #1548, #1549) is the choice question the agent
waits on: `{tool, questions: [QuestionItem]}` — `tool` the harness's
question tool (`AskUserQuestion`, `request_user_input`, `ask`), each
question's `id` (Codex, omp), short `header`, text, whether several
options may be picked (`multi`) and the options' labels (`options`; no
`answers` here). It is present only while `state` is `waiting_input` from
the question's hook (`state_source` `hook`) and goes with that state; see
"Questions". A session waiting for input without it is idle at a prompt
(手すき) or waits on something stagent cannot read.

`children_working` (since 0.31.0, #2097) is how many children of the
agent (its background subagents) still work after its turn ended; omitted
when none. While it is above 0 the agent's turn is not over: `state` is
`working` (`state_source` `hook`), no `turn_complete` notification has
come, and an app shows the agent among those at work ("waiting on N
children"), not done. It is above 0 only with `state` `working`. When it
drops to 0 the turn ends there (`idle`, `turn_complete`), unless the agent
takes a turn of its own for its children, which ends as any turn does; see
"Children". Omitted by older daemons, whose agents look idle as soon as
their turn ends. With `state_source` `program` (since 0.32.0, #2162) it
is how many of `program.children` are `working`.

`program` (since 0.32.0, #2162) is the status records the session's
programs reported themselves, `ProgramStatus`; omitted when none (see
"Program status"). A session with it is listed among the host's agents
(このホストの agent) even when its `harness` is `other`.

`ProgramStatus` is `{root?, children?[]}`: `root` the record a report
without an id addresses, `children` the records with one, at most 32 —
`blocked` first, then `error`, `done`, `working` and `idle`, each by
`id`. `StatusRecord` is `{id?, state, kind?, app?, title?, msg?,
progress?, since}`: `id` the record's path (`build/test` is a child of
`build`; omitted for the root), `state`
`idle|working|done|blocked|error`, `kind` `permission|question|auth`
with `blocked` (omitted: not said), `app` the program's identifier
(`terraform`), taken from the nearest ancestor when the record has none,
`title` its short label, `msg` the one line of what it is doing, waiting
for or finished, `progress` 0–100 with `working` and `blocked` (omitted:
indeterminate), and `since` when the record entered its `state` (unix
ms, host clock; a report of the same state keeps it). `title` and `msg`
are plain text, one line, without control or invisible formatting
characters; an app shows them as text, never as markup.

`QuestionItem` (since 0.20.0) is one question of an agent's question tool
call, the same in `Session.question` and `Message.ask`: `{id?, header?,
question, multi?, options?[], answers?[]}` — `id` the agent's id for it
(omp, Codex), `header` its short header, `question` its text (empty only
in a Codex answer row, which names its questions by `id`), `multi` that
several options may be chosen, `options` the option labels as asked
(`Session.question`, and `Message.ask` question rows where the transcript
records them — Claude Code's since 0.26.0, Qwen Code's, OpenCode's, Grok
Build's, Antigravity CLI's), `answers` the options chosen and the text
typed (`Message.ask` answer rows only).

`mode` is fixed for the life of a session except for one transition
(`persist`): a `passthrough` session started with `--handoff` becomes
`detached` when its local terminal hangs up.

`attached` (always present) is true while at least one client is attached
to the session through `session.attach`, in either mode — an app tab,
`stagent attach`. A passthrough session's own local terminal is not a
client and does not count. The holder reports each change between no
client and some at once (`session.updated`, not held back like
`last_activity_at`); an ended session is never attached. The app shows a
session as connected to a terminal when `mode == passthrough || attached`.

`last_local_input_at` (unix ms) is when a terminal on the host last typed
or pasted anything into the session — the session's own local terminal
(that of a `passthrough` session, a PC's or an SSH tab's), a `stagent
attach` or the desktop app's terminal tab (`session.input` with `local`);
it is omitted until one has.
Bytes those terminals send on their own do not count:
replies to the program's queries (cursor position, device attributes, mode,
status and window reports, OSC/DCS/APC strings such as color replies and
XTVERSION) and focus and mouse reports. A read from the terminal counts when
anything is left once those are removed, so a bracketed paste counts. The
app's input (`session.input` without `local`) never touches it. The
holder reports it at most once per second, the first keystroke after a
quiet second at once, and watchers get each change at once
(`session.updated`, not held back like `last_activity_at`); `session.info`
on the holder has the current value. The app treats a keystroke within the
last 5 s as "typing at the PC" and holds back typing a prompt into the
agent meanwhile; presence (see "Push notifications") uses the same value.

`focused` is true while one of those terminals last reported focus in
(`ESC [ I`, sent once the program turned focus reporting on) and not focus
out since; a `stagent attach` that goes away and a local terminal that
hangs up lose it. `presence_file` is the holder's
`$CLAUDE_CLIENT_PRESENCE_FILE`, when set.

`last_input_at` (unix ms, since 0.22.1) is when input was last written to
the program: any client's `session.input` (the app's too) or what a
terminal on the host typed, counted as for `last_local_input_at`; the
reports a terminal sends on its own (query replies, focus and mouse
reports, in the app's `session.input` too) do not count. It is omitted
until any input was. It is not pushed on its own: it rides along with the
session's next change, as `last_activity_at` does.

The program's own report (`state_source` `program`, see "Program
status") outranks every other source but the process exit: while the
session has records that make a state, hooks, notifications and output
activity do not change it.

A hook-derived state (`state_source` `hook`) outranks the terminal/activity
state until another hook replaces it, or until the program's output says
the agent moved on without one: output activity (the holder's `working`)
1 s or more after the hook ends it. A state that waits for the user —
`needs_approval`, and `waiting_input` without a `question` (see
"Questions" for the one with it) — ends that way only when input reached
the program after its hook (`last_input_at`), as when the user answers in
the terminal: output without input is the agent redrawing, e.g. after the
resize an app makes when it opens the session again, and the session goes
on waiting. Output within 1.5 s of a resize does not count as activity
at all. A holder before 0.22.1 reports no input: such a state of its
session ends with a hook, the prompt watch (see `Approval`) or `Stop`.

`task_id` is the task the session belongs to, decided by the daemon (see
"Tasks"); omitted when none.

`schedule_id` and `run_id` (since 0.17.0) name the schedule run the
session is (see "Schedules"); omitted for any other session. The app
leaves these sessions out of the kept shells and the host's agents.

`harness` starts as the program the session runs (`other` for a shell).
Hooks of an agent running inside the session (by `STAGENT_SESSION_ID`)
set it to that agent along with `conversation_id` and `transcript_path`.
For a session that started as `other`, the daemon then checks every 2 s
whether that agent still runs in the session's foreground — recognized as
`stagent follow --session` does, anywhere in the session's process tree on
Windows — and once it does not, sets `harness` back to `other`, clears
`conversation_id`, `transcript_path` and `last_message`, drops the
hook-derived state (the terminal/activity state remains), cancels the
session's pending approvals (`approval_resolved` `by: cancelled`) and sends
`session.updated`. An agent the daemon never recognizes is given up after
five checks. The agent's next hook sets the harness again.

`command_harness` (always present; 0.15.0) is the harness the session's
command runs by itself, judged from `command` alone: its program's name
(for a task's prepared session, `stagent task run … -- <command>`, the
command after `--`), `other` for any other program. Hooks never change it.
It differs from `harness` while an agent runs inside a session that
started as another program (a kept shell): `harness` is that agent,
`command_harness` is `other`.

`Event`: `seq, time, session_id?, kind, data`. Kinds and `data`:

| kind | data |
|---|---|
| `session_started` | `{harness, command[], cwd, mode}` |
| `session_ended` | `{exit_code, hung_up?}` — `hung_up`: a client ended it with `session.signal hangup`, or (Windows) the console of a passthrough session closed |
| `state_changed` | `{from, to, source}` |
| `notification` | `{title, body, level (info\|warn\|error), reason, count?, question?, session_id?, schedule_id?, run_id?, harness?, window?, resets_at?, delegation_id?}` — reason `waiting_input\|needs_approval\|turn_complete\|exited\|terminal\|test\|digest\|schedule\|usage_limit\|resume\|delegation\|suggestion`; `delegation_id` (since 0.31.0) names the delegation request a `delegation` one (pushed only, never an event) is about; `question` (since 0.20.0, #1548) is true on a `waiting_input` one about a question the agent asked, whose `body` is then the first question (see "Questions"); `session_id` names the session it is about (absent for a digest, `notify.test`, a schedule's, a limit window's and approvals of no session); `schedule_id` and `run_id` name the run of the schedule a `schedule` one is about (`run_id` absent when it is about the schedule: stopped after failures); `harness`, `window` and `resets_at` the limit window a `usage_limit` one is about (since 0.19.0, #1562; see "Limit windows"; level `error` is new with it: 100% of a window — a digest takes the most serious level of what it folds); the generic webhook posts this object with `click_url?` added (see "Click link"; absent without `notify.click_page`) |
| `approval_requested` | `Approval` |
| `approval_resolved` | `{request_id, by: "cancelled"}` |

`Approval`: `request_id, session_id, harness, tool_name?, summary,
created_at, facts?` (`facts` since 0.41.0: see "The facts of an approval").
Only programs running in a stagent session raise approvals,
from their PermissionRequest hook — except for a question tool's, which is
a question, never an approval (see "Questions"); elsewhere (an IDE,
`claude -p`, the SDK) the hook returns at once and nothing is registered
or pushed. claude's
hook is held, with no time limit, while its prompt is open; Codex shows its
prompt only after the hook returned, so its hook returns at once. Neither
tells when the prompt is answered: claude does not stop the hook (it runs
until the approved tool finished), and an Esc on Codex's prompt ends the
turn without Stop while Codex blinks its terminal title for as long as the
prompt is up, so no output activity marks the answer. The session's holder
therefore watches its screen (local IPC only): while a claude, Codex,
Copilot CLI or Qwen Code approval of the session is pending, the daemon sends the holder
`holder.prompt_watch {id, gen, on: true, harness}` (a new `gen` with every
approval; `harness` (since 0.16.0) names the harness whose menu to read:
Copilot CLI draws its menu in a box `╭─╮ │ │ ╰─╯` with claude's `❯` cursor,
its dialog starting at the box's top border; `on: false` once none is
pending, again to a holder that re-registers). Copilot CLI runs its
PermissionRequest hook before its own permission checks (rules, approvals
for the session), so that hook returns at once and registers nothing; the
`Notification` with `notification_type` `permission_prompt` that Copilot CLI
sends with its menu registers the approval, `tool_name` and `summary` from
the latest PermissionRequest of the session (else the notification's
`message`). It closes like a Codex approval (prompt watch, output activity,
Stop). Qwen Code (since #1587) runs its PermissionRequest hook only for a
call it shows its menu for, and shows the menu only once the hook
returned: the hook registers the approval and returns at once; it closes
like a Codex approval too. OpenCode (since #1589) is not watched: its
plugin's `PermissionRequest` registers the approval and returns at once,
and its `PermissionReplied` (OpenCode's `permission.replied`, sent
whoever answered the menu: the PC or SSH Term typing its keys) closes it.
Grok Build (since #1590) has no `PermissionRequest`: its `PreToolUse`
comes before it checks the call's permission and is kept as Copilot CLI's
PermissionRequest is (named by its `tool_name`), and the `Notification`
`permission_prompt` that comes with its menu registers the approval; it
closes like a Codex approval (prompt watch, output activity, Stop) and at
`StopCancelled` — Grok Build sends no hook for an answer that allows until
the tool finished.
Antigravity CLI has neither a `PermissionRequest` nor a `Notification`:
nothing but its screen tells that its menu shows. Its `PreToolUse` comes
before it checks the call's permission (its rules, the conversation's
"always allow" answers and Auto mode may allow the call without asking)
and is kept as Grok Build's is; with it the daemon sends the holder
`holder.prompt_watch {id, gen, on: true, harness: "antigravity", shown:
true}`, which registers nothing yet. The holder answers
`holder.prompt_shown {id, gen}` once the menu comes on the screen (before
its `holder.prompt_gone`), and that registers the approval on that watch,
`tool_name` and `summary` from that `PreToolUse`. The session's next hook
(the call ran: its `PostToolUse`, the next check, `Stop`, the next prompt)
or the output going quiet after its turn ended unheard (see "Hooks"),
before the menu showed, ends that watch (`on: false`), and a late
`holder.prompt_shown` of it registers nothing. The approval closes like a
Codex approval (prompt watch, output activity after input, Stop):
Antigravity CLI sends no hook when its menu is answered, nor when a menu
turned down or dismissed ends the turn. A holder of 0.22.1 or earlier
ignores `shown`: Antigravity CLI's sessions there show no approval.
The holder takes the permission menu — numbered options starting with `1.
Yes`, one under the cursor (claude's `❯`, Codex's `›`), a key hint below
them, claude's plan approval included — that is on the screen during the
watch as the watch's menu, identified by the dialog's text above the
options (from its top: claude's top rule, or for Codex the nearest line
above that starts in the first column, i.e. the transcript entry over the
dialog; that is the title, command or file with its preview, question; the
cursor, the options and the transcript above do not count). Once no menu
of that text has been on the screen for 400 ms — none, or another
prompt's — it sends `holder.prompt_gone {id, gen}`, once per `gen`. Qwen
Code's menu (since #1587) has Codex's `›` but no key hint below its options
— only its spinner line (`⠏ Waiting for user confirmation...`) — and its
labels are translated and cut off to the width: it is the numbered menu
under `›` whose last option ends in the key that turns it down in
parentheses (`(esc)`, `(Esc)`, `(échap)`) with nothing but blanks before
the spinner or the bottom of the screen; its text is read from the nearest
line above the options at the transcript's indent (two columns or less).
Grok Build's menu (since #1590) is drawn right of a bar (`┃`), its rows
numbered with a radio mark after the number and `●` on the highlighted one
(`┃  2 (●) Yes, proceed`), its title starting with `›` (no cursor), and its
key hint under the bar (`1/4:select  │  Tab:next option`, or
`Tab/Space:permission  │ …` while Esc parked the focus in the
scrollback); its text is read from the line above the bar, the bars and
`┆` left out. Its question card (rows `1 (○) …` to `z (○) Type your answer
here`, its key hint `↑/↓ navigate · … Enter:submit` in the bar) and its
folder trust prompt (`Do you trust the contents of this directory?`,
`Yes, proceed  y` / `No, quit  n`) are menus but no approval.
Antigravity CLI's menu has its own cursor `>` (`> 1. Yes, run command`
over `  2. …`) and wraps a long option's label to the first column of
the lines under it, which continue that option; its key hint is below
the options (`↑/↓ Navigate · tab Amend · …`), and its text is read from
the full-width rule under the dialog's title (`Command`, `Create file`)
down to the question (`Run this command?`). Its `ask_question` menu (the
same kind, its last option `Write-in...`) and its folder trust prompt
(`Accessing workspace:` at the top of an otherwise empty screen, options
`> Yes, I trust this folder` / `  No, exit` without numbers) are menus
but no approval.
claude shows parallel tool calls' prompts one after the other, so a watch
whose menu is still up when the next one starts keeps being watched (the
next one does not take that menu) and is reported when it goes. The
session's approvals registered up to that watch then close and their hooks
return; one registered later (the next prompt) stays. A holder that never
saw the menu (a resize forgets it until it is seen again at the new size),
one started before 0.4.0 (it ignores the notification) and, for Codex, one
of 0.5.0 or earlier (it knows only claude's menu) report nothing, and a
watch that saw no menu when the next one started is left to the next one's
report: the approval then closes with a later watch's report, when claude
stops the hook (the tool finished, or claude was interrupted), for Codex on
the next output activity after input (1 s after the hook or later; see
`Session`), or at Stop. Two
prompts in a row for the very same command or file text look alike: the
first closes when the second is answered, the second when claude stops its
hook or at Stop. Any approval also closes at Stop, UserPromptSubmit and
when the agent leaves the session. When a session's last approval closes,
its hook-derived `needs_approval` goes and the terminal/activity state
shows again.

`Task`: `id, repo, kind (issue|pr|name), number, name?, title, url,
branch, base, base_commit?, worktree, in_place, created_at, state (preparing|ready|
failed|missing|removing), stage?, error?, session_id?,
setup_pending?, relay_id?, delegated_by?`. `delegated_by` (since 0.31.0,
`DelegatedBy`) is the agent whose delegation made the task (a worktree
child's). `base_commit` (since 0.31.0) is the commit a
delegation's worktree child's branch starts from (`stagent task run`
neither fetches nor uses `base` for it; `base` is then only where
`task.remove` looks for its changes); see "Delegation requests". A named task
(`kind: name`) has `name`, `number` 0, empty `title` and `url`, and is
never `in_place`; an Issue or PR has no `name`. `repo` is the source
checkout's canonical path; `worktree` is where the task is worked on
(`repo` itself when `in_place`). `created_at` is RFC 3339 (UTC, whole
seconds). `stage`
is, while preparing, `fetch|branch|worktree|relay|copy|setup|agent` (`relay`
only for a relay's task; the stage
it failed at, once `failed`) and, while removing,
`stop|archive|worktree|branch` (the stage that failed, once a removal
failed and the task is back to `ready` or `failed`). `error` is one line; details stay in the
terminal's output. `session_id` is the session that prepares the task;
sessions are tied to tasks by `Session.task_id`, not by it.
`setup_pending` (`{script, hash}`, since 0.19.0) is the `scripts.setup` a
`preparing` task waits on for the app to run or skip (`task.setup`).
`relay_id` (since 0.26.0) names the relay that made the task
(`relay.start`, see "Relay").

`UnwrappedLaunch`: `conversation_id, harness (claude|codex|omp|pi|copilot|qwen|opencode|grok|antigravity), cwd, reason
(old_terminal|bypassed|ide|ssh|no_terminal), first_seen_at,
last_activity_at` (unix ms, host clock: the first and the latest hook of
the conversation). `reason`:
`old_terminal` — the shell lacks the wrapper's `STAGENT_SHELL_WRAPPER`
marker: a terminal opened before このホストの準備, or one that does not read
the shell's rc files (open a new terminal); `bypassed` — the shell has the
wrapper but the start went around it (`command claude`, a full path; start
`claude` as it is); `ide` — an IDE extension or a desktop app (Claude
Code's `CLAUDE_CODE_ENTRYPOINT` is neither `cli` nor `sdk-*`; the Codex
desktop app or IDE extension; cannot be shown); `ssh` (Windows) — started
in an SSH session, where the PowerShell wrapper does not wrap and the agent
ends with the connection (start it in a kept shell); `no_terminal`
(Windows) — no marker and no shell above the agent: a program started it
without a terminal (cannot be shown).

`StoppedShell` (since 0.32.0): `id` (the old session's), `shell` (its
login shell), `cwd` (its last directory), `nickname?`, `task_id?`,
`started_at` (the old session's), `found_at`, `reason (reboot|lost)` as
for `StoppedAgent`, and `program?` — what the resume rules in force make
of the program it recorded (`StoppedProgram`; absent when none): `program`
(its name), `source (reported|detected)`, `cwd?`, `reported_at`,
`trusted`; trusted: `rule` and `command` (what a restore runs) and
`reported_command?` (as the program reported it, when that differs);
untrusted: `untrusted_reason` (see "Stopped shells"); `tried?` — a
restore already ran it, so it does not run again. A client shows a
command only after escaping it: its arguments may hold any printable
character, a right-to-left override for one.

`StoppedAgent` (since 0.21.0): `id` (the old session's), `harness
(claude|codex|omp|pi|copilot|qwen|opencode|grok|antigravity)`, `conversation_id`, `cwd`, `title?`, `nickname?` (since 0.29.0: its session's, see "Nicknames"),
`muted?` (since 0.32.0: its session's, see "Muting"), `groups?` (since 0.39.0: its session's, see "Groups"), `task_id?`, `started_at` (the old session's), `found_at` (when the daemon
found it stopped; unix ms, host clock), `reason (reboot|lost)`: `reboot` —
the host restarted under it; `lost` — its holder went away otherwise (see
"Stopped agents").

`Delegation` (since 0.31.0): `id` (`dlg_` and 16 hex), `state
(pending|approved|running|completed|failed|interrupted|refused|expired)`,
`task`, `title`, `role?`, `harness (claude|codex|omp)`, `model?`,
`isolation (worktree|shared)`, `permission (read|write)`,
`client_request_id?`, `repo?` and `base_commit?` (worktree), `parent
{session_id, conversation_id?, harness, permission (read|write|all), cwd,
title?, nickname?, task_id?, live}`, `child {session_id?, task_id?,
branch?, worktree?}`, `created_at`, `expires_at`, `answered_at?`,
`ended_at?` (unix ms, host clock), `lang?` (the answering app's),
`error?` (one line), `exit_code?`, `reply?` (the child's last reply),
`notice? {state (pending|claimed|delivered|acknowledged|disposed), at,
session_id?}` (the notice to the parent, from the request's closing on).
`task`, `title` and `role` are the asking agent's words: apps show them
as text, never as links. See "Delegation requests".

`DelegatedBy` (since 0.31.0): `delegation_id, session_id,
conversation_id?, harness` — the delegation that started a session or
task and its parent's session, conversation and harness then (as
`Delegation.parent`); see "Delegation requests".

`Message`: `role (user|assistant|tool|system), text, tool_name?, time?,
ask?, call_id?, changes?, subagents?`. `call_id` and `changes` (since
0.30.0, #2034) are a `tool` row's tool call id and the files the call
changes (`[{path, added, removed}]`), see "Tool detail" under "`stagent
follow`". `subagents` (since 0.31.0, #2091; `stagent follow` only, never
in `transcript.get`) are the subagents a subagent-starting `tool` row
started, see "Subagents" under "`stagent follow`".
`ask` (since 0.20.0, #1550) marks the two rows of an agent's
question to the user — Claude Code's `AskUserQuestion`, omp's `ask`,
Codex's `request_user_input`: `{id, kind (question|answer), questions?:
[QuestionItem], declined?}`, `id` the tool call's id both rows share. The
question row (`kind: question`) is a `tool` row whose `text` is the
questions, one per line; the answer row (`kind: answer`) is a `user` row
whose `text` is the answers (one line per question, `<header or question
or id>: <answers>` when there are several, answers joined by `, `), or,
when the question was closed without an answer (`declined: true`: omp's
cancelled `ask`, Codex's cancelled or interrupted call), a `system` row
`Question dismissed`. Codex 0.160.1 interrupts the turn on Esc at its
question, and the call's output, `aborted by user after <n>s`, names no
tool: it is that row only when its call id is a `request_user_input`
call's found in the records before it (whatever page or read they are in),
and no row for any other function call the user interrupted (Codex's
`wait` on a command). A reader shows a declined row under the question row
of its `id`. Its `QuestionItem`s (see `Session`) carry no `options`; an
answer row's carry `answers` — free text, omp's note and custom input,
Codex's `user_note:` (prefix removed), Claude Code's notes and its
`response` (an element of its own) — in order. The answer row comes from
the tool result alone: Codex's names its answers by question `id` only
(sorted by it), omp's carries no header. Neither row knows of the other
(records are read one at a time, pages backwards), so the reader pairs
them: a question row followed by neither its answer row nor any other row
is still waiting for the user. Claude Code records no answer for a
rejected call; the `Interrupted by user` row after it closes the question.

`Conversation`: `harness, id, cwd, title, updated_at, path,
live_session_id?, relay?` — `relay` as `Session`'s (since 0.26.0).

`RelayLink` (since 0.26.0): `relay_id, at, host {host_id?, label},
harness, conversation_id?, session_id?` — the conversation at the other
end of a relay (see "Relay"); `at` is when it was recorded (unix ms).

`HostAsk` (since 0.42.0): `id` (32 lowercase hex characters, random),
`prompt`, `choices[]`, `from {command, cwd}`, `opened_at`, `expires_at`
(unix ms) — an open host question (see "Host questions").

`Config`: see `wire.Config` — `notify {ntfy {enabled, server, topic,
token?}, webhook {enabled, url, headers?}, chat {enabled, url},
debounce_ms, digest_window_ms, command_after_s,
host_label, click_base, click_page, reasons {needs_approval, waiting_input,
turn_complete, failed, exited, terminal, schedule, usage_limit, delegation, ask}, lang, skip_when_claude_app_notifies, content},
retention {events_days, events_max, scrollback_days,
scrollback_total_mib, scrollback_session_mib}, idle_after_ms,
disable_handoff, disable_shell_browser, repos? {<source checkout>: {worktree_include?[]}},
worktree_folder?, worktree_watch?[], worktree_repos?[], usage
{private_api {claude, codex}}, resume {auto?, defaults?, trust?
{<name>: rule | false}}, naming {auto}, ask_blocked}`. `ask_blocked` (default
false, since 0.42.0) turns the host questions off: `ask.open` is refused
(`refused`), and setting it refuses the open and waiting ones (see "Host
questions"); the app sets it. `usage.private_api` (both default false,
since 0.19.0, #1563) turns on the private API of each harness for its
limit windows (see "Private API"). `resume` (since 0.32.0): `auto`
(default false) restores the kept shells by itself after a reboot,
`defaults` (default true) keeps the built-in resume rules, `trust` adds,
changes or removes rules (see "Stopped shells"). `naming.auto` (default
true, since 0.32.0) names a session from its first prompt (see
"Nicknames"). `reasons.failed` (since 0.32.0; default: as
`turn_complete`) selects the `turn_complete` notifications at level
`warn`, a program that reported an error, which `turn_complete` then no
longer does. `repos` (absent
when empty) holds the app's patterns of files to copy per source checkout
(see `config.set` and "Files to copy"). `worktree_folder` (absent when
unset) is the worktree folder, an absolute path (see `config.set`).
`worktree_watch` and `worktree_repos` (absent when empty) are the watch
folders and the source checkouts found (see "Worktrees").
`disable_handoff` (default false) makes
`stagent run --handoff=auto` — what the shell wrappers run — end the
program with its terminal unless `STAGENT_HANDOFF` decides otherwise;
holders read it at every start, so it applies from the next start on, also
in shells that are already open. `disable_shell_browser` (default false,
since 0.32.0) leaves `BROWSER` of new kept shells unset instead of
pointing it at `stagent open` (see `session.spawn`). `notify.host_label` (no default: empty
means the host name) names this host in the title of every push (see
`notify.test`); the app sets it to the connection's name. `notify.click_base`
(no default: empty means no link) is the link an ntfy push opens when
tapped (see "Click link"); it must be an absolute URL.
`notify.click_page` (no default: empty means no link) is the open page
that chat destinations and the generic webhook link to (see "Click
link"); it must be an absolute https URL with no query and no fragment.
`notify.reasons` selects
what is pushed (see "Push notifications"): booleans, defaults `true`,
`true`, `true` and `terminal` `false`, `schedule` `true` (see "Schedules";
an older stagent ignores the key), `usage_limit` `true` (since 0.19.0,
#1562: a limit window passing 80% and 100%, and resetting after 100%;
see "Limit windows"; an older stagent ignores the key), `delegation`
`true` (since 0.31.0: a delegation request arriving; see "Delegation
requests"; an older stagent ignores the key and pushes it), `ask` `true` (since
0.42.0, #1975: that a host question came; the app sets it to whether the
phone takes questions, and off a question is `no_answerer` unless an app
watching for questions is in the foreground; see "Host questions"); `exited` is `off`, `error`
(default: abnormal exits only) or `all`. `notify.lang` is `en` (default),
`ja`, `ko` or `zh`; the app sets it to its own language.
`notify.skip_when_claude_app_notifies` defaults to false.
`notify.content` (since 0.41.0) is `minimal`, `project` or `full`
(default): how much of a notification a push carries (see "What a push
carries"); an older stagent keeps the key without showing its default and
pushes everything.
`notify.command_after_s` (since 0.32.0; 0 or absent means 60, a negative
value never) is how many seconds a shell command runs before its end
notifies (see "Shell commands" under "Program status"); an older stagent
ignores the key. `notify.chat` is
the chat destination (see "Chat destinations"). Missing keys take their
defaults; another `exited`, `lang` or `content`, or a chat `url` of no known format,
is `bad_request`.

## Program status

Since 0.32.0 (#2162) a program tells its session what it is doing with
the Program Status Protocol, OSC 7501
(<https://www.superlogical.com/rex/docs/build/program-status>, revision
0.4):

```
ESC ] 7501 ; state=blocked:kind=permission:app=terraform:msg=<base64> ST
```

The holder is the terminal: it reads the reports in the program's output,
keeps the session's records (up to 256, one per `id`; past that the
record updated least recently goes) and sends them to the daemon with
the session (`Session.program`). A report replaces its record
completely; `state=clear` removes the record and those beneath it (with
no `id`, every record). A report is discarded whole when the sequence is
over 4096 bytes, `msg` over 2732 bytes encoded or 2048 decoded, `title`
over 256 encoded or 192 decoded, a key over 16 bytes, its base64 does not
decode to UTF-8, its text holds a control character (`U+0000`–`U+001F`,
`U+007F`–`U+009F`), its `id` breaks the grammar (segments of
`[A-Za-z0-9_.+-]{1,32}` joined by `/`, at most 8 deep and 128 bytes) or
it has no or an unknown `state`. A malformed pair is skipped and unknown
keys are ignored. Invisible formatting characters (Unicode `Cf`: text
direction overrides, zero widths) are taken out of `title` and `msg`.

The records make the session's state (`state_source` `program`):

| Records | `state` |
|---|---|
| any `blocked` with `kind` `permission` or `auth` | `needs_approval` |
| any other `blocked` (`question`, or no `kind`) | `waiting_input` |
| else the root or a child `working` | `working` |
| else (`idle`, `done`, `error`) | `idle` |

`blocked` with `kind` `auth` (a login, a token, a credential) is
`needs_approval` too: like an approval it needs the user at the session
before the program goes on, and an app that knows no new state still
shows it as waiting for the user; `kind` tells them apart.

Lifetimes: when a shell prompt begins (OSC 133 `A`) or the program
attached to the session exits, the `working`, `blocked` and `idle`
records go (`idle` since 0.32.0).
`done` and `error` stay until the user types into the session (a
keystroke at a terminal on the host or the app's `session.input`; replies
the terminal sends on its own do not count). A full reset (`ESC c`)
removes every record. With no record left, the other sources decide the
state again. A chunk of output that holds nothing but reports is not
output activity.

Notifications: a session whose records make `needs_approval` or
`waiting_input` raises the notification of that state from any state
before it (a `waiting_input` too, unlike one from output). A record
that becomes `done` or `error` raises a `turn_complete` notification
(level `info`; `warn` with the body "Stopped with an error" for
`error`), at most one per `notify.debounce_ms`. The in-app notification
adds the record's `msg` to its body ("Needs approval: Apply 3 to add?");
the push carries the fixed phrase only, as the program's text stays in
the app. A session that runs no harness is named by its records in
notifications: the root's `app`, else its `title`.

OSC 9;4 progress (ConEmu: `9;4;<st>;<pr>`) fills the root record until
the session's first OSC 7501 report (and again after a full reset): `1`
and `4` `working` with `progress`, `2` (error) and `3` `working`, `0` removes
it. Such a record shows progress only: it makes no state and raises no
notification, as agents (Claude Code) send OSC 9;4 while they work.

Feature detection: the holder answers `OSC 7501 ; ? ST` with `ESC ]
7501 ; ? : states=idle,working,done,blocked,error :
kinds=permission,question,auth ESC \` (without the spaces) on the
program's input, in every mode. A passthrough session's own terminal
that supports the protocol answers as well. On Windows the holder writes
its answers (this one and the emulator's) to the pseudo console as
win32-input-mode key presses, which ConPTY hands the program as typed
characters: Windows' console host drops OSC strings written to it.

`stagent status` (see "Command-line tools") writes a report from a shell.

### Shell commands

A shell that marks its prompts (OSC 133; the shell wrappers make bash,
zsh and fish do) tells the holder where each command starts (`C`) and
ends (`D ; <exit code>`). A command that ran `notify.command_after_s`
seconds or longer (default 60) raises the notification of a program's
`done` or `error` record, through the same path: a `turn_complete` at
level `info` ("Turn complete"), or at `warn` ("Stopped with an error")
when its exit code is not 0, the in-app body adding `exit <code>`; at
most one per `notify.debounce_ms` together with the records'. A `D`
without a number is a command whose result is unknown: it notifies as
done. A prompt (`A`) before the `D`, a full reset or the program's exit
drop the command unreported. The holder reports every command that ended
to the daemon (`holder.command_done {id, exit_code?, duration_ms}`), which
applies the threshold; a daemon from before 0.32.0 ignores it.

## `stagent follow` (terminal chat view, follow protocol 1)

`stagent follow` streams the transcript of the coding agent (Claude Code,
Codex, omp, Pi, Copilot CLI, Qwen Code, OpenCode, Grok Build, Antigravity
CLI) running in a terminal tab. The app runs it over
an exec channel **on the same SSH connection as the tab's shell**, with the
command forms of
"Starting the bridge" (`follow` instead of `bridge`). It needs no daemon,
hooks or installation beyond the binary, and exits when stdin reaches EOF.

`stagent follow --session ID` (also `-session ID`, `--session=ID`; ID = 16
lowercase hex chars) follows the agent running inside stagent session ID
instead of the tab's: the process tree searched is the session's program
(its `pid` from the holder's `session.info`) rather than the tab found
below. Agent recognition, multiplexers inside that tree, transcripts,
`select` / `older` / `detail` and all frames are the same. The holder is asked on
every scan (1 s, bounded by 1 s). When it gives no program to search the
`target` is `{mux: "none", reason: "no_terminal", diag, agents: [],
selected: null}` with `diag` `stagent session <ID>: holder not reachable:
<error>` (no such session, or it ended and its holder exited), `stagent
session <ID>: session ended (exit <N>)` or `stagent session <ID>: holder
reports no program pid`; follow keeps scanning and the usual target follows
once the holder answers. A holder answering without an agent in the tree is
the usual `no_agent`. An invalid ID, an unknown flag or a positional
argument print a message on stderr and exit 2; without `--session`
`stagent follow` behaves as described below.

Framing as above (one JSON object per line, ASCII-only output, `\r`
tolerated on input), but frames are plain objects named by `t`, not
JSON-RPC envelopes. Times are unix milliseconds.

### Server → app

| frame | members |
|---|---|
| `hello` | `{t, version, follow_protocol, os, arch}` — first frame; `follow_protocol` is 1 |
| `target` | `{t, mux, mux_detail?, reason?, diag?, agents[], selected}` |
| `messages` | `{t, key, path, harness, reset, messages[], cursor}` |
| `page` | `{t, key, messages[], cursor}` — reply to `older` |
| `detail` | `{t, call_id, subagent?, found, input?, output?, patch?, subagents?, truncated}` — reply to `detail` (since 0.30.0, see "Tool detail"; `subagent` and `subagents` since 0.31.0, see "Subagents") |
| `subagents` | `{t, key, call_id, subagents[]}` — the subagents of a `tool` row sent before, as they are now (since 0.31.0, see "Subagents") |
| `draft` | `{t, key, reset, text}` — the reply the agent is writing, before the transcript has it (since 0.36.0, see "The reply being written") |
| `error` | `{t, message}` — non-fatal (bad request, failing multiplexer query, unreadable transcript) |

`target` is sent after `hello` and then whenever any of its members
changes (`diag` excepted: its counts move with every scan). `mux` is `none
| tmux | zellij | screen | herdr`: the multiplexer whose client the tab
shows. `mux_detail` names the session and the shown pane: tmux `"<session>
<pane id>"` (`main %3`), zellij `"<session> terminal_<n>"`, screen `"<sty>
<window>"`, herdr `"<session|default> <pane id>"`. `reason` is `no_terminal`
(the tab's processes cannot be found), `no_agent` (found, without an
agent), `terminal_ambiguous` (several terminals may be the tab's — see
below — so the agents of all of them are listed, each with its `tty`, and
the automatic choice is a guess) or `mux_ambiguous` (the multiplexer cannot
tell which of several clients is the tab's, so the agents of every pane its
clients show are listed); the first that applies, in this order.
`selected` is the followed agent's key or `null`.

`diag` comes with `no_terminal`: one line, for bug reports, of how the tab
was looked for — stagent's pid and uid, whether its `SSH_CONNECTION` is
set, the connection root it found or what the Tailscale session search and
the `SSH_CONNECTION` fallback counted, and its ancestors (`pid:name:uid`,
`?` for an unknown owner, nearest first, then `|top`, `|gone:<ppid>` for a
parent missing from the process table, `|newer:<ppid>` for a parent that
started after its child, or `|more`). It names processes and users, never
environment values or addresses. Its format is not stable: apps show it,
they do not parse it.

`Agent`: `key` (`<harness>:<pid>`), `harness`, `pid`, `cwd`, `pane?` (tmux
pane id, `terminal_<n>`, screen window number, herdr pane id), `tty?` (the
terminal of the agent's session below `/dev`, `ttys003`, `pts/3`; with
`terminal_ambiguous`), `title?` (the conversation's title),
`transcript_path?` (absent until the agent has written its transcript),
`foreground` (in the foreground of the terminal the user sees; always false
on Windows, which has no terminal process groups).

`messages` with `reset: true` replaces the list: it follows every change of
the selected agent or of its transcript path (`/clear`, resume, another
pane) and carries the newest 60 messages, oldest first. No `messages` frame
is sent while the selected agent has no transcript. `reset: false` appends
records written since. `cursor` is the byte offset to pass to `older` (0 =
the beginning was reached); appended frames repeat the oldest cursor handed
out so far. `Message` is the object of the Agent Mode protocol; its `tool`
rows carry `call_id` and `changes` (see "Tool detail") and, when they start
subagents, `subagents` (see "Subagents"), never the call's input or output.

### App → server

| op | members | effect |
|---|---|---|
| `select` | `{op, key}` | follow this agent until its process exits, even when the tab stops showing it; `key` `null` or `""` returns to the automatic choice |
| `older` | `{op, before}` | `page` with the 60 messages before byte offset `before` (the last `cursor`) |
| `detail` | `{op, call_id, subagent?, before?}` | one `detail` frame with the tool call `call_id` of the followed transcript (since 0.30.0, see "Tool detail"); with `subagent` (since 0.31.0), that subagent of the call and the page of its conversation before `before` (see "Subagents") |

### Tool detail (`call_id`, `changes`, `detail`)

(Since 0.30.0, #2034, every OS.) A `tool` row is one line in the chat view;
what the call was given and what came of it are fetched one call at a time,
when the user opens the row, so following costs no more bytes than before.
`follow_protocol` stays 1: the fields and the op are additions.

**Detecting it.** A `tool` row with `call_id` can be opened with `detail`.
An older stagent sends no `call_id` (and would answer `detail` with `error`
`unknown op "detail"`), so an app shows its rows as one line, as before, and
never sends `detail` for a row without `call_id`. The question row of an
agent's question (`ask.kind: question`) carries `call_id` too, equal to its
`ask.id`.

**`call_id`** (string): the tool call's id as the harness records it,
shared by the call and its output. Present on every `tool` row of the
harnesses below that records one (all of them today); absent on every other
row. Antigravity CLI writes no call id: its `call_id` is the decimal step
index of the call's result (`"23"`), stable for the conversation.

**`changes`** (array, absent when the call changes no file): one
`{path, added, removed}` per file the call changes, in the order its input
names them. `path` (string) is as the input writes it — absolute or
relative to the agent's working directory, not normalized; a moved file is
listed under its new path. `added` and `removed` (integers ≥ 0) are the
lines the call adds and removes as counted from its input, not from the
file on disk:

- a replacement (an edit's old and new text, each of a list of edits):
  the lines a line diff of the replaced text and its replacement adds and
  removes, each text taken as ending with a newline, summed over the edits;
- a whole-file write: every line of the new text added, 0 removed (the
  overwritten text is not in the input);
- an `apply_patch` patch (free-form, or inside a JSON string such as a
  shell command's heredoc): its `+` and `-` lines per file;
- a file whose text the input does not hold — a deleted file (`*** Delete
  File`, `delete_file`), a notebook cell, a file a call names only by path
  or location: 0 and 0.

Each row counts its own call. A call the user turned down or that failed
still counts (the transcript records what was asked), so an app summing a
turn's rows shows what the agent tried to change.

**`detail`.** `{op: "detail", call_id}` is answered by exactly one
`{t: "detail", call_id, found, input?, output?, patch?, truncated}`, its
`call_id` the request's. stagent reads the followed transcript backwards
from its end each time (as `older` does; records over 8 MiB are skipped)
until it finds the call, collecting the call's outputs written after it.

- `found` (bool): false when no transcript is followed, it cannot be read
  or it holds no call of that id (another conversation is followed now,
  or the call's record is over 8 MiB). The frame then carries only `t`,
  `call_id`, `found: false` and `truncated: false`.
- `input` (string, absent when empty): the call's whole input as recorded
  — the JSON text of its arguments as the harness wrote it (key order and
  spacing kept; apps may reformat it), or free-form text (Codex's
  `apply_patch` patch, code-mode JavaScript).
- `output` (string, absent until an output is recorded, or when the
  harness records none): the output's text — every output of the call in
  order, separated by a blank line — with `[image]` (after a blank line)
  for each image it carries; for a question tool, the text of its answer
  row (`Question dismissed` when declined).
- `patch` (string, absent when the call changes no file or its input holds
  no text of the change): the files of `changes` as a unified diff, one
  `--- <path>` / `+++ <path>` header per file followed by its hunks (`@@
  -a,b +c,d @@`, then lines starting with ` `, `-`, `+` or `\ No newline at
  end of file`). `--- /dev/null` marks a created file — an `*** Add File`
  and every whole-file write, whether or not the file existed — and `+++
  /dev/null` a deleted one (headers only: the patch holds no text of it);
  a move's headers name the old and the new path. Transcripts record the
  text an edit replaced, not where it is in the file, so **hunk line
  numbers count from the replaced text's first line (each `apply_patch`
  hunk from 1, its `@@` context after the range), not from the file's**:
  apps show the lines, not the numbers. A file whose text the input does
  not hold (0 and 0 in `changes`) has no part in it.
- `truncated` (bool): one of `input`, `output`, `patch` was cut. The
  limits are in UTF-8 bytes (before the `\uXXXX` escaping of the output):
  `input` 65536 and `output` 65536, cut on a character with `…` as the
  last character (within the limit), the start kept; `patch` 131072, cut
  after its last whole line, so it stays a diff of its first files and
  hunks.

What each harness records (checked against recorded transcripts — the
`internal/transcript/testdata` fixtures and real omp and Antigravity CLI
sessions — for Claude Code's Edit, Codex's apply_patch, omp's write, Pi's
edit, Qwen Code's write_file, OpenCode's write, Grok Build's write and
Antigravity CLI's write_file and edit_file; the other tools' shapes follow
their argument schemas):

| harness | `call_id` from | `changes` (input keys counted) | `patch` |
|---|---|---|---|
| claude | `tool_use.id` | Edit (`old_string`/`new_string`), MultiEdit (`edits[]`), Write (`content`); NotebookEdit 0/0 | Edit, MultiEdit, Write |
| codex | `call_id` | `apply_patch` (the patch's files), a patch inside another call's input (a shell heredoc) | the same |
| omp | `toolCall.id` | write (`content`); not edit, whose input names its file inside its text; other file tools 0/0 when they name a path | write |
| pi | `toolCall.id` | edit (`edits[]` of `oldText`/`newText`), write (`content`) | edit, write |
| copilot | `toolCallId` | edit (`old_str`/`new_str`), create (`file_text`) | edit, create |
| qwen | `functionCall.id` | write_file (`content`), replace / edit (`old_string`/`new_string`) | the same |
| opencode | the tool part's `id` | write (`content`), edit (`oldString`/`newString`), multiedit (`edits[]`), patch (`patchText`, a patch) | the same |
| grok | `toolCallId` | write (`content`), edit / search_replace (`old_string`/`new_string`); the paths of the other calls of `write` / `edit` / `delete` / `move` kind (input path, `locations`) 0/0 | write, edit, search_replace |
| antigravity | the result's step index | write_file (`Content`), edit_file (`Target`/`Replacement`), replace_file_content (`TargetContent`/`ReplacementContent`), multi_replace_file_content (`ReplacementChunks[]`), write_to_file (`CodeContent`) | the same |

### The reply being written (`draft`)

(Since 0.36.0, every OS.) A harness records a message once it is complete;
`draft` brings its text while it streams. `follow_protocol` stays 1: the
frame is an addition, which older apps skip.

`{t: "draft", key, reset, text}`: with `reset: true`, `text` replaces the
draft of agent `key` (`""`: there is none any more); with `reset: false` it
is appended. An app shows a non-empty draft as the agent's reply after the
last message, and **drops it with every `messages` frame** (`reset` or
not): when part of it is still being written after those rows, a `draft`
with `reset: true` follows at once. So a reply never shows twice, and a
finished one is the transcript's row like any other. The text is
unfinished Markdown (an open code fence, half a table).

The text comes from the harness's hooks or stagent's extension in it, so
only a harness integrated by `stagent integrate` streams; the chat view of
the others shows each message once it is complete, as before.

| harness | from | steps |
|---|---|---|
| claude | its `MessageDisplay` hook | whole lines, as Claude Code shows them |
| qwen | its `MessageDisplay` hook | at most every 200 ms |
| omp, pi | `message_update` / `message_end` in the extension | at most every 150 ms |
| opencode | `session.text.delta` / `session.text.ended` in the plugin | at most every 150 ms |
| codex, copilot, grok, antigravity | none | no draft |

They keep one file per conversation,
`~/.ssh-term/agent/state/drafts/<harness>/<file name of its transcript>`
(owner-only, `{"id", "text", "final"}`: the message's id, its whole text so
far, whether it is complete), replaced as the text grows, marked complete by
the hook of the turn's end (Claude Code writes the record after its `Stop`
hook) and removed by that of the next prompt (not OpenCode's, which may
come late) or the session's end; one left behind is swept after a day. `stagent hook` handles `MessageDisplay` itself
(nothing reaches the daemon) and skips a subagent's (`agent_id`).
`stagent follow` looks at the followed conversation's file every 100 ms and
leaves out what the transcript's assistant rows already hold. A draft not
written to for 60 s, or complete for 10 s without its record, is dropped.
A conversation whose transcript does not exist yet has no draft (Pi and
omp may create it only with the first reply).

### Subagents (`subagents`, `subagents` frame, `detail`)

(Since 0.31.0, #2091, every OS.) When an agent starts subagents of its own
— Claude Code's `Task` / `Agent`, Codex's `spawn_agent`, omp's `task` —
the starting `tool` row carries what each subagent is doing: whether it
runs, when it started, its newest row. What it said and did is fetched with
`detail` when the user opens the row, so following costs a few small
members per such row, not the subagents' conversations. The view is read
only: nothing is sent to a subagent (type to the parent). `follow_protocol`
stays 1: the member, the frame and the op's members are additions.

**Detecting it.** A `tool` row with `subagents` started subagents. An
older stagent sends none (and no `subagents` frame); apps ignore frames
whose `t` they do not know, so an older app sees the rows as before. Only
rows of a transcript followed by `stagent follow` carry it:
`transcript.get` does not link subagents.

**`subagents`** (array, on a `tool` row whose call started subagents;
absent until the first is linked — a Claude Code call waiting for its
subagent gets it once the subagent's meta file is written, a Codex call
once Codex reports the thread): one `Subagent` per subagent, in the order
the transcript links them (omp: its tasks'):

- `id` (string): the harness's id — Claude Code's agentId, Codex's thread
  id, omp's task id (also its name).
- `name?` (string): Claude Code's `description` of the call, Codex's agent
  path (`/root/pong`); absent for omp.
- `status` (string): `running`, `completed` (it ended its work) or
  `failed` (it did not: an error, a stop, an interruption, an aborted turn).
  A subagent the transcript reports no end of is `running` — unless it
  started before the followed agent's process did: that process's
  predecessor died under it (a `--resume` writes on in the same
  transcript), so it is `failed`, `ended` the process's start.
- `started?` (unix ms): its conversation's first record, else the first
  report of it.
- `ended?` (unix ms, not with `running`): when its end was reported.
- `last?` (string, ≤ 200 bytes, one line): its conversation's newest row —
  a `tool` row as `<tool_name> <summary>`, any other the last line of its
  text; absent until its conversation file is found.

**`subagents` frame.** `{t: "subagents", key, call_id, subagents[]}` is
sent when the subagents of a row sent before (in `messages` or `page`)
change: a status reported by the parent's transcript (with the next
`messages` frame's records, after that frame), or what its own file shows
(read on each scan, every second, while it runs and once after it ended).
`subagents` is the row's whole list, replacing the one it had; `key` the
followed agent's. A row carried in a frame is not repeated in a `subagents`
frame for the same change.

**`detail`.** `{op: "detail", call_id}` of a row with `subagents` answers
as in "Tool detail", plus `subagents`: one object per subagent with the
members above and `messages` (its conversation's newest 30 rows, oldest
first, as `messages` rows but without `call_id`, `ask` or `subagents`:
they cannot be opened) and `cursor` (as `older`'s: 0 = the beginning was
reached). `{op: "detail", call_id, subagent, before}` answers with one
`detail` frame carrying `subagent` (the op's) and, when the call started
that subagent, `found: true` and `subagents` with that one subagent and the
30 rows before byte offset `before` of its conversation (`before` 0 or
absent: the newest); else `found: false` and no `subagents`. It carries no
`input`, `output` or `patch`. A subagent whose conversation file is not
found has `messages: []` and `cursor: 0`.

What each harness records (checked against real transcripts of Claude Code
2.1.330, Codex 0.160.1 and omp 19.4.2). Copilot CLI, Qwen Code, OpenCode,
Grok Build, Pi and Antigravity CLI are not linked: no transcript of theirs
at hand keeps a subagent's conversation of its own.

| harness | call | linked by | ended by | conversation |
|---|---|---|---|---|
| claude | `Task`, `Agent` | the call's `tool_result` (`toolUseResult.agentId`); while it waits, the subagent's `agent-<id>.meta.json` (`toolUseId`) | the `tool_result` of a waiting call (`completed`; an error result `failed`); a background one's `<task-notification>` (`<status>completed</status>`, any other `failed`) | `<project>/<session>/subagents/agent-<id>.jsonl` (sidechain records) |
| codex | `spawn_agent` | the `SubAgentActivity` item of kind `started` (its `id` the call's `call_id`, `agent_thread_id`) | `SubAgentActivity` of kind `completed`; or, newer, the subagent's own last turn event (`task_complete` completed, `turn_aborted` failed, `task_started` running) | the rollout `rollout-*-<thread id>.jsonl` under `sessions/` |
| omp | `task` | the result's `details.progress[]` (`id`, `status`) | `<task-result id="…" status="…">` in an `async-result` message or a tool result (`completed`; `failed`, `cancelled`, … `failed`) | `<session file without .jsonl>/<task id>.jsonl` |

### How the tab's agent is found

Every channel of an SSH connection is a child of the connection's SSH
server process, so stagent walks up from itself to the nearest `sshd`,
`sshd-session` or `dropbear` (`.exe` on Windows) and takes that process's
other children — the tab's shell — as the tab.

Tailscale SSH has no such process: tailscaled runs every channel of every
connection below itself, through root's `login` (macOS; terminals on
Linux), `su -l` (commands on Linux) or its incubator `tailscaled be-child
ssh` (under the daemon's name, so of adjacent `tailscaled` ancestors the
topmost is the daemon). Below stagent's tailscaled, the terminals that may
be the tab are the topmost processes of stagent's user in each other
session that have a controlling terminal — reached only through root's
processes, never through another user's, and never below a multiplexer.
They are narrowed by what is known of each connection, strongest first:

1. the same `SSH_CONNECTION`, when stagent's (its own environment, else
   its ancestors' below tailscaled) and the terminal's (the environment of
   its processes of stagent's user, the shell first, else of root's
   processes that started it) can both be read;
2. the same client address: stagent's from `SSH_CONNECTION` / `SSH_CLIENT`,
   else its ancestors' command lines (`login … -h IP`, `tailscaled be-child
   ssh … --remote-ip=IP`); the terminal's from the same sources, else, on
   macOS, the host utmpx records for the terminal (`login -h` writes it;
   `/var/run/utmpx` is readable by everyone);
3. terminals whose connection is unknown.

A terminal proven to be on another connection or address is dropped. One
left is the tab; several give `terminal_ambiguous`, and the automatic
choice takes the most recently started session first. Environments often
cannot be read: macOS withholds the environment of restricted programs —
`/bin/zsh`, `/bin/sh`, `/usr/bin/*`, programs signed with entitlements —
from other processes while System Integrity Protection is on, root
included; `su -l` clears `SSH_CONNECTION` from Linux's exec channels;
command lines of root's processes are readable to everyone on Linux, to
root only on macOS. So stagent running as the user tells two tabs from the
same device apart only by `SSH_CONNECTION` (readable on Linux, and on macOS
where an agent's environment is), and on Linux without a client address of
its own it cannot tell terminals apart at all.

When neither applies, or tailscaled shows no terminal session, the
processes of stagent's user whose environment has stagent's
`SSH_CONNECTION` stand in for the tab (Linux and macOS read other
processes' environments, macOS not those it withholds; Windows too for the
user's own processes). When stagent's own `SSH_CONNECTION` is unset there
is then no tab to find: the target is `no_terminal`.

In the tab's process tree, agents are recognized by process name or argv
(`claude`, `codex`, `omp`, `pi`, `copilot`, `qwen`, `opencode` (its native
binary `opencode.exe`, its private server a child of the same binary),
`grok` (its native binary, which macOS names after the file the link
points to, `grok-macos-aarch64`, cut short), `agy` (Antigravity CLI's
native binary, `agy.exe` on Windows), also `node|bun … <script>` of
their npm packages; Pi sets its process title to `pi`, which Linux shows as
its name and macOS as its argv, `["pi", "", …]`, its arguments
overwritten); a process of the same harness below an agent belongs to it
(Codex's and Copilot CLI's native binaries under their node launchers, a
pi Pi's bash tool started). A multiplexer client there
is followed into the pane it shows:

| client | shown pane |
|---|---|
| tmux | `tmux [-L/-S of the client] list-clients -F '#{client_pid}\t#{pane_pid}\t#{pane_id}\t#{session_name}'`, the row of the client's pid |
| zellij | session from `attach NAME` / `-s NAME` (else the server the client started, else the only server); `zellij --session NAME action list-clients`; the pane's processes are the server's children with `ZELLIJ_PANE_ID=<n>` |
| screen | `screen -S <sty> -Q number`; the window's processes are the server's children with `WINDOW=<n>` (every window, `mux_ambiguous`, when `-Q` is unsupported) |
| herdr | `herdr [--session NAME] pane list` (the `focused` pane), then `pane process-info --pane ID` (`shell_pid`, `foreground_processes`) |

The CLIs run as the client's own executable with the client's environment,
minus the dynamic loader's variables (see Security below).
Multiplexers are Linux / macOS only; nested ones are followed up to three
levels.

The automatic choice prefers, with `terminal_ambiguous`, an agent of the
most recently started session, then an agent in the foreground (its
process group is the terminal's foreground group; herdr also reports it),
then the newest transcript; it only moves when its agent is gone or another
agent comes to the foreground while it is not. The tree is walked every
second and the followed transcript polled every 300 ms.

Transcripts: Claude Code — `${CLAUDE_CONFIG_DIR:-~/.claude}/sessions/<pid>.json`
(`sessionId`) → `projects/*/<sessionId>.jsonl`. Codex, omp and Pi, first
match wins:

1. the rollout / session file the agent has open (Linux; both keep it open
   once they have written to it);
2. omp: the session `~/.omp/agent/terminal-sessions/<terminal>` names for
   the agent's terminal (`pts-3` for `/dev/pts/3`), which omp rewrites
   whenever it starts, continues, resumes or switches sessions and which
   `omp -c` reads. It counts when written since the agent started, or for
   `-c/--continue` when its cwd is the agent's; one marked `fresh` whose
   file does not exist yet means no transcript, not a guess below;
3. the session its command line names: `codex [exec] resume <uuid>` →
   `sessions/**/rollout-*-<uuid>.jsonl`; `omp -r/--resume <id prefix|path>`
   → the newest `<ts>_<id>.jsonl` whose id starts with the prefix, or the
   file; `omp -c/--continue` → the newest session of the agent's directory
   created before the agent started (`--session-dir` honoured); `pi
   --session <path|id prefix>` → the file, or the newest
   `<ts>_<id>.jsonl` whose id starts with the prefix; `pi --session-id
   <id>` → that session, a new one when there is none; `pi
   -c/--continue` → the session of the agent's directory
   (`--<cwd, / \ : as ->--`) created before the agent started and written
   last (`--session-dir` honoured); `pi --fork` starts a new one. Pi's
   command line is readable only where its process title does not
   overwrite it (Windows);
4. the harness's newest conversation in the agent's working directory
   written since the agent started that no other running agent process
   (Codex, omp, Pi, Copilot CLI, Qwen Code, OpenCode, Grok Build,
   Antigravity CLI) has open or names on its command line,
   and no other listed agent already follows. An agent that starts a new
   conversation (no resume / continue) prefers one created since it
   started.

Pi opens its session file only to append a record (Linux rarely sees it
open) and keeps no record per terminal, so a Pi agent's session is mostly
the one of 4.

Copilot CLI (`copilot`, its native binary, also under its npm launcher
`node …/@github/copilot/npm-loader.js`): `session-state/<id>/events.jsonl`
of the session directory one of its processes has a file of open, else
the session `--resume[=]<id>`, `-r <id>` or `--session-id[=]<id>` names,
else 4. Its records are read tolerantly: types not read and lines that do
not parse are skipped.

Qwen Code (`node …/qwen` or `node …/@qwen-code/qwen-code/…`, one
process): `projects/<project>/chats/<id>.jsonl` (the project's path with
every character but `[A-Za-z0-9]` a `-`, lowercased first on Windows) of
the chats directory one of its processes has a file of open, else the
conversation whose `<id>.runtime.json` beside it names one of its
processes (`pid`) started when it did (`started_at`), looked for in the
projects of its working directory and the directories above it, else the
conversation `--resume[=]<id>`, `-r <id>` or `--session-id[=]<id>` names,
else 4 (`-c` / `--continue` and `-r` without an id are a resume there). Its
records are read tolerantly like Copilot CLI's: `user` (also
`mid_turn_user_message`), the model's texts (not its thoughts) and tool
calls of `assistant`, the answers of `ask_user_question` from its
`tool_result`; `system` records, other types and lines that do not parse
are skipped, and so are the sidecars beside the conversations
(`<id>.title.json`, whose `displayName` titles the conversation,
`.runtime.json`, `.ledger.jsonl`, …).

OpenCode V2 (`opencode`, its native binary, and its private server
`opencode serve --stdio` below it): its sessions are in a database; its
transcript is stagent's record of the session (see "OpenCode" under Harness
hooks), the one whose `<id>.proc` sidecar names one of its processes
(`pid`) started when it did (`started`), else the session `--session[=]<id>`
or `-s <id>` names, else 4.

Grok Build (`grok`, one native process): `sessions/<cwd>/<id>/updates.jsonl`
(`<cwd>` the working directory percent-encoded: every byte but `A-Z a-z
0-9 - . _ ~`; a longer one than 255 bytes encoded is a slug and a hash,
with the directory in a `.cwd` file there) of the session directory one of
its processes has a file of open (it holds a `.lock` beside each of its
files), else the session `--resume[=]<id>`, `-r <id>` or
`--session-id[=]<id>` / `-s <id>` names, looked up in every directory's
sessions (the id is a UUIDv7), else 4 (`-c` / `--continue` and `-r`
without an id are a resume there). Its records are read tolerantly:
`session/update` `user_message_chunk` (the prompt), `agent_message_chunk`
(the model's text, one row per record), `tool_call` (a tool row named by
`_meta["x.ai/tool"].name`, else `title`, summarized by `rawInput`; an
`ask_user_question` call a question row) and the `tool_call_update` that
ends a question (`rawOutput.UserAnswered.answers[].picked`; a failed one
closes it unanswered); thinking (`agent_thought_chunk`), Grok Build's own
`_x.ai/session/update` records (`turn_completed`, `hook_execution`, …),
other updates and lines that do not parse are skipped. `summary.json`
beside the file names the session's `cwd` (`info.cwd`) and titles it
(`generated_title`, else `session_summary`, else the first prompt).

Antigravity CLI (`agy`, one native process):
`brain/<id>/.system_generated/logs/transcript_full.jsonl` below its home
(`~/.gemini/antigravity-cli`; no environment variable moves it) of the
conversation whose `presence/<id>.lock` (held while it shows that
conversation, also after `/resume`, `/clear` or `/fork` switched to
another in the same process) or `conversations/<id>.db` (`-wal`, `-shm`)
one of its processes has open — it does not hold the transcript open —
else the conversation `--conversation[=]<id>` names, else 4 (`-c` /
`--continue` is a resume there). The conversation's directory is in none
of its files but `history.jsonl` in the home, a line per prompt
submitted (`display`, `timestamp` in unix ms, `workspace`,
`conversationId`): the `workspace` of the first line with its id, else of
the line of its first prompt, which Antigravity CLI writes without a
`conversationId` (the conversation is created after it), told by its
`display` equal to the first prompt's text and its `timestamp` within 3 s
of the prompt's `created_at` (else the line within 1 s); `type:
"slash_command"` lines are skipped. A conversation `history.jsonl` does
not place is not listed. It is titled by its first prompt (Antigravity
CLI keeps titles only in a database). Its records are read tolerantly:
`USER_INPUT` (the prompt, the inside of `<USER_REQUEST>`, Antigravity
CLI's own blocks after it dropped), `PLANNER_RESPONSE` (the model's text,
`content`, not its `thinking`; a tool row per `tool_calls[]`, named by
`name`, summarized by `args` — `CommandLine`, `Path`, … — an
`ask_question` call a question row), `GENERIC` (a tool's result: one of
`ask_question`, `A<n>: <answer>` lines after the `Created At:` /
`Completed At:` lines, is the answer row — a question answered `User
Skipped` has no answer, all skipped close it unanswered; one with
`status: "ERROR"` — a call that failed or was turned down — a system row
of its `error`'s first line; other results are skipped) and
`ERROR_MESSAGE` (a system row of its error). The transcript has no tool
call ids: the results of a reply's calls are the steps right after it in
the order of its calls, so the question row and the answer row share the
result's `step_index` as their id. `SYSTEM_MESSAGE` (Antigravity CLI's
notes to the model), other types and lines that do not parse are
skipped, and so are `transcript.jsonl` (the same with long values cut)
and `chunks/` beside the file.

`CLAUDE_CONFIG_DIR`, `CODEX_HOME`, `PI_CODING_AGENT_DIR` (Pi's sessions
are in its `sessions`, default `~/.pi/agent/sessions`), `COPILOT_HOME`
(default `~/.copilot`), `QWEN_RUNTIME_DIR` / `QWEN_HOME` (default
`~/.qwen`), `STAGENT_HOME` (where stagent's OpenCode records are) and
`GROK_HOME` (default `~/.grok`) are read from the agent's environment.

### Security

`stagent follow` only uses processes of the user it runs as: the same
effective uid, with the real uid equal to it (a set-user-ID program has its
owner's privileges but the arguments and environment of whoever started it,
so it counts as another user's), or on Windows the same token user SID. On
Linux both stagent's uids and every other process's are read from
`/proc/<pid>/status`, so under proot's fake root (`proot -0`), which fakes
`geteuid` but not `/proc`, every process of the guest has the user's kernel
uid, root's included (proot separates no privileges). A
process whose owner cannot be read counts as another user's; the owner is
checked on every scan. Another user's process

- never stands in for the tab in the `SSH_CONNECTION` fallback (anyone can
  copy the connection's `SSH_CONNECTION` into their environment), nor is
  one of the terminals below tailscaled, nor is looked through for one,
- is never an agent, a multiplexer client or a multiplexer server, so its
  executable is never run and its environment never passed on,
- is never asked which transcript it writes: its command line, environment,
  working directory and open files are not used.

Processes below it that run as stagent's user again (`su bob`, then `su -`
back) still belong to the tab. This matters most when stagent runs as root
(Tailscale SSH as root, `su bob` in root's tab): running another user's
multiplexer binary, or any binary with their environment, would run their
code as root. Root's own processes that start Tailscale SSH sessions
(`login`, `su`, the incubator) are only read — command line, and
environment when readable — to compare connections.

Whichever environment a multiplexer CLI gets (the client's, or stagent's own
when the client's cannot be read), the dynamic loader's variables (`LD_*`,
`DYLD_*`) are removed from it: they would load code into the CLI.

## Installer CLI (run by the app over plain exec, not the bridge)

All commands print one JSON document on stdout with `--json` and exit 0 on
success (non-zero with `{"error": "..."}` on failure).

| command | output |
|---|---|
| `stagent install --json` | `{ok, version, layout{root, bin, run_dir, data_dir, data_on_network_fs}, replaced_daemon?, changes[], notes[{code, text, args?}]}` — creates directories and the manifest and completes an update (below); idempotent |
| `stagent doctor --json` | `DoctorReport` |
| `stagent integrate --json --plan\|--apply [--harness claude,codex,omp,pi,copilot,qwen,opencode,grok,antigravity] [--shell-wrapper] [--service] [--linger] [--terminal] [--execution-policy] [--wsl-keep-running] [--statusline] [--remove claude,codex,omp,pi,copilot,qwen,opencode,grok,antigravity,shell-wrapper,service,linger,terminal,wsl-keep-running,statusline] [--decline claude-mcp,codex-mcp] [--undecline claude-mcp,codex-mcp]` | `{applied, result, login_shell, changes[{id, target, action (create\|modify\|delete\|skip), summary, diff, error?, error_code?, declined?}], notes[{code, text, args?}]}` |
| `stagent uninstall --json --level stop\|unhook\|purge [--uploads] [--linger] [--unless-running]` | `{level, steps[{action, target, ok, error?}], removed[], failed[{path, reason, sessions[]}], remaining[{target, detail, kind?, command?}], running?[{id, harness?, cwd?, title?}]}` |
| `stagent wsl-shutdown --json` | (WSL) runs `wsl.exe --shutdown`, which normally ends this command, see below |

Levels are cumulative: `unhook` includes `stop`, `purge` includes `unhook`.
What a purge leaves and takes is listed in
`internal/install/testdata/leaving.json`, which a test checks against a real
one: the harnesses' own conversations, repositories, worktrees and branches,
and `~/.ssh-term/uploads` (without `--uploads`) stay.

**What a purge takes out of repositories** (since 0.41.0). Before it deletes
the sessions' `turns.json`, which name the repositories, `purge` deletes from
each of them the refs of this installation's sessions
(`refs/stagent/turns/<session>/`, `refs/stagent/restores/<session>/`) and,
from the git directory of each work tree, `stagent/`. Other refs, the files
and the index are not touched, and no `git gc` is run: the objects go with
git's own garbage collection. What stays is in `remaining` with a `kind` and
the `command` that deletes it (for a POSIX shell; PowerShell on Windows), and
the rest of the purge goes on:

| `kind` | `target` | |
|---|---|---|
| `repository_records` | the repository's git directory, or a work tree's `<git dir>/stagent` | could not be deleted (`detail`: not writable, locked, no git…) |
| `repository_missing` | the repository's git directory | it is not there; if it was moved, `command` is to be run in it |
| `moved_files` | `<git dir>/stagent/restore-…` | files a restore that was cut off, or could not be undone, had moved out of the work tree. They may be the only copies, so stagent never deletes them; `moved.txt` in it tells where each file of `moved/` was |

**Uninstalling while sessions run.** On Linux and macOS no level ends a
session. `stop` and `unhook` leave its holder's socket, so the next daemon
lists it again. `purge` deletes the socket (and the binary, which the running
processes keep): the agent runs on, but no app and no `stagent attach` can
reach it, and `failed` is empty, since nothing failed to be deleted. On
Windows the executables in use stay and `failed[].sessions` names the
sessions; `unhook` and `purge` also end and delete the scheduled tasks, some
of which hold sessions. With `--unless-running` (since 0.41.0, any level)
stagent first asks the daemon and every holder: while a session runs it
changes nothing, prints empty `steps`, `removed`, `failed` and `remaining`
and names the sessions in `running` (`title`: the nickname, else the window
title; a holder that does not say leaves only `id`). `running` is absent when
it uninstalled. The apps' "Leave SSH Term" screens always pass it with
`purge`: they end sessions only when the user says so, with `session.signal
hangup`, and run it again. An older stagent answers `{"error": "flag provided
but not defined: -unless-running"}` and changes nothing; the app then asks
for the update.

**Placing the binary.** The app puts the binary at `layout.bin`
(`<home>/.ssh-term/agent/bin/stagent`, `stagent.exe` on Windows) before
`stagent install`. It writes a temporary file in the same directory,
checks its size and sha256 against the release, makes it executable
(0755) and renames it over `layout.bin`. On macOS it removes the
`com.apple.quarantine` attribute from the file before the rename (an
absent attribute is fine). On Windows a running `stagent.exe` (the
daemon, holders) cannot be replaced or deleted but can be renamed: the
current one is first renamed to `stagent.exe.old-<stamp>`, the new one
moved in, and then the app deletes the `stagent.exe.old-*` files no
longer in use; the others are left for a later update. `uninstall --level
purge` on Windows renames the running binary the same way and reports
files it could not delete in `failed`.

`--linger` (Linux) turns on lingering, `loginctl --no-ask-password
enable-linger <uid>`, so the user's service manager — and with it the
scopes holders and the daemon move into — keeps running after the last
logout. It is the change `{id: "linger", target: "loginctl:linger",
action: "create", diff: ""}`, absent when lingering is on already; applied,
it is recorded in the manifest (`doctor`'s
`persistence.linger_enabled_by_stagent`). Off Linux it is a `skip`.
`--remove linger` (`action: "delete"`, `loginctl disable-linger`) and
`uninstall --level purge --linger` (step `disable-linger`) turn lingering
off only when the manifest records that stagent turned it on; otherwise
they do nothing, and lingering that was on before is never touched.
`unhook` and `purge` without `--linger` leave lingering as it is.

`--terminal` (macOS) adds `{ProcessName = stagent;}` to `noWarnProcesses`
of every Terminal.app profile (`Window Settings` of `com.apple.Terminal`)
that lacks it, so Terminal does not ask before closing a window running an
agent through the shell wrapper, nor at logout; the agent is handed off.
Terminal counts only `login`, the shell and `stagent` as a window's
processes (the agent runs on stagent's PTY). A profile without the key gets
Terminal's default list along (`screen`, `tmux`), since writing the key
replaces it. The preferences are read and written through cfprefsd
(`defaults export` / `defaults import`), not the plist file. A running
Terminal keeps the profiles it loaded at launch: the change applies once
Terminal is quit and opened again (at the latest at the next login), and
quitting does not write the old list back; when Terminal runs, `notes`
says so. It is the
change `{id: "terminal", target: "com.apple.Terminal", action: "modify"}`
whose `diff` shows each touched profile's list before and after; absent
when every profile has it or Terminal has no saved profiles; off macOS a
`skip`. The manifest records each profile stagent added to (`doctor`'s
`terminal.added_by_stagent`). `--remove terminal` and `uninstall --level
unhook` take out only those entries; a list the user changed since keeps
the change, a key stagent created that holds just the default list again
is removed, and a `stagent` entry stagent did not add stays. With nothing
recorded `--remove terminal` does nothing, on any OS.

`--execution-policy` (Windows) runs `Set-ExecutionPolicy -Scope
CurrentUser -ExecutionPolicy RemoteSigned -Force` in each installed
PowerShell whose effective policy keeps it from running the profile with
the wrapper (`Restricted`, `AllSigned`; `doctor`'s `powershell[]`), and
in no other. Each is the change `{id: "execution-policy-powershell" |
"execution-policy-pwsh", target: "powershell:ExecutionPolicy" |
"pwsh:ExecutionPolicy", action: "modify", diff: ""}`; none when every
PowerShell runs its profile. Applying reads the effective policy again: one
that a more specific scope (Group Policy) keeps is the error
`execution_policy_overridden` with PowerShell's message. It is not
recorded and nothing removes it. Off Windows it is a `skip`.

`--wsl-keep-running` (WSL) keeps WSL from shutting the distribution down
once no Windows-side client (a Windows terminal tab, `bash.exe` behind
Windows' sshd) uses it, which otherwise ends detached sessions and kept
shells some 15–40 s after the SSH connection or the PC's terminal closes
(processes inside WSL do not count). It sets `[general]
instanceIdleTimeout=-1` in the Windows user's `.wslconfig`, found with
`cmd.exe /c echo %USERPROFILE%` and `wslpath` through interop and written
through the drive mount (`/mnt/c/Users/<user>/.wslconfig`). The setting is
the user's, for every distribution, and WSL reads it only when it starts:
it applies after `wsl --shutdown` (`wsl-shutdown`) or a restart of the PC.
Exactly one line changes and every other byte is kept: a missing file is
created as `[general]` plus the line; under an existing `[general]` the
line goes right below the header; a non-negative `instanceIdleTimeout`
line is changed to `-1`; otherwise `[general]` and the line are appended
(after a blank line). Line endings follow the file (CRLF for a new one).
It is the change `{id: "wsl-keep-running", target: <path>, action:
"create"|"modify"}`, absent when the file sets a negative value already;
the manifest records it as a config entry (`doctor`'s
`persistence.wsl.keep_running_by_stagent`). When the Windows profile
cannot be reached (interop off, no drive mount) it is a `skip` with
`error_code` `wslconfig_unreachable` and target
`%USERPROFILE%\.wslconfig`; a file saved as UTF-16 is `unmanaged_file`;
off WSL a `skip`. `--remove wsl-keep-running` and `uninstall --level
purge` (always, no flag) undo only a recorded edit: a file unchanged since
is deleted when stagent created it or restored from the backup; one edited
since loses only stagent's line (with the `[general]` header and blank line
stagent added, once the section holds nothing else), or gets back the line
stagent changed. A line that no longer sets a negative value, and one the
user wrote before, are never touched; `stop` and `unhook` leave the file.
Either direction notes `wsl_restart`.

`--harness claude` and `--harness codex` (Linux and macOS, since 0.31.0)
also register stagent's MCP server (`stagent mcp`, see "Command-line
tools"): `mcpServers.stagent` `{type: "stdio", command: <bin>, args:
["mcp"]}` in `~/.claude.json` (Claude Code's user scope; the change `{id:
"claude-mcp"}`) and the table `[mcp_servers.stagent]` (`command`, `args =
["mcp"]`) at the end of `~/.codex/config.toml` (`{id: "codex-mcp"}`). A
server of that name that does not run stagent is the user's and stays;
ours with another binary path is written again. Removing the harness takes
ours out (and `mcpServers` when stagent created it).

The MCP server is the agent's power to ask for work (ADR 0030), so the
user may leave it out (since 0.31.1): `--decline claude-mcp,codex-mcp`
turns those changes into `{action: "skip", diff: "", declined: true}` (no
`error`; one `declined` note lists them) and, with `--apply`, remembers
them in the manifest (`declined`), so every later `integrate` — plan or
apply, from either app — skips them the same way and `doctor` neither
counts them as `outdated` nor stops listing them (`harnesses[].declined`).
A declined change appears only where integrate would otherwise create or
change the target; declining leaves a server already in place as it is
(`--remove` the harness takes it out). `--undecline <ids>` forgets them
(with `--apply`) and plans their harness (`claude-mcp` → `claude`,
`codex-mcp` → `codex`) even when `--harness` does not name it, so the
server is added. Another id, or one id in both flags, is an error; with
only `--decline` / `--undecline`, `integrate` plans no other harness.
Declined changes do not make `applied` false.

`--statusline` (since 0.19.0, #1559) makes Claude Code's statusLine
`stagent statusline claude` (see "Command-line tools"), which measures
the limit windows (see "Limit windows") and runs the statusLine the user
had. It edits `~/.claude/settings.json` and, when `CLAUDE_CONFIG_DIR` is
set to another directory, that directory's `settings.json`: one change
`{id: "statusline", target: <settings.json>}` each, absent when the
statusLine is the relay already. `statusLine` becomes `{type: "command",
command}`, every other key of the user's statusLine (`padding`,
`refreshInterval`…) kept; the command is `[ ! -x '<bin>' ] || exec '<bin>'
statusline claude` on unix (a deleted binary shows nothing) and the
binary's path with forward slashes on Windows (Claude Code runs it
through Git Bash, else PowerShell; the path is quoted only when it holds
a space or a character either shell treats specially). The manifest's
config entry (`id: "statusline"`) keeps the user's statusLine as it was
written (`original`, its source text as a string; absent when there was
none) — the relay reads its command there. `--remove statusline` and
`uninstall --level unhook` put that text back byte for byte (or delete
`statusLine` when there was none), whatever else changed in the file,
and reach a file integrated under an earlier `CLAUDE_CONFIG_DIR`. A
statusLine the user put in place of the relay is never touched: not by
integrating anything else, not by removal. `doctor` reports it
(`statusline.replaced`) and the next `--statusline` relays the new one.
Not in the default set `integrate` without flags applies.

`wsl-shutdown` (WSL) runs `wsl.exe --shutdown` through interop. It stops
every WSL distribution of the user — this one and Docker Desktop's
included — so stagent and the exec channel running it normally end
without output (behind Windows' sshd the SSH connection stays open; the
next exec starts WSL again). A client takes an exit without an `{"error"}`
document as success. Off WSL, or when `wsl.exe` fails, it exits 1 with
`{"error": "..."}`; if `wsl.exe` returns and stagent still runs, it prints
`{"shutdown": true}`.

`--service` on macOS writes `~/Library/LaunchAgents/com.obutora.stagent.plist`
with `LimitLoadToSessionType` `Background` and `ProcessType` `Standard`
and bootstraps it into the user domain, `launchctl bootstrap user/<uid>`
(a load of an earlier version in `gui/<uid>`, which ends at logout, is
booted out first). The daemon keeps running after a logout either way
(see "Leaving the login session"); whether the user domain starts the
agent after a restart before anyone has logged in has not been verified.

`integrate` plans (default, `--plan`) or applies (`--apply`) per target
file. Its output, in both modes:

- `changes[]`: one entry per file that changes. A target that cannot be
  planned is a change with `action: "skip"`, empty `diff`, and `error` /
  `error_code`; nothing is written to it and the other targets go on. A
  change that fails while applying keeps its planned `action` and gets
  `error` / `error_code`. Files already in the wanted state produce no
  entry.
  A change the user declined (`--decline`) is a `skip` with
  `declined: true` and no `error`.
- `error` is the raw message; `error_code` classifies it:
  `not_writable` (permission denied creating, writing or renaming),
  `read_only_fs` (read-only file system), `utf16_profile` (a PowerShell
  profile saved as UTF-16; skipped, add the wrapper by hand),
  `unmanaged_file` (the file exists but its content is not something
  stagent edits safely: an owned target with foreign content, settings
  that are not valid JSON or have an unexpected `hooks` layout, a Codex
  `features` inline table), `linger_denied` (polkit refused
  `set-self-linger`: an administrator has to run `sudo loginctl
  enable-linger <user>`; `error` is loginctl's message),
  `execution_policy_overridden` (Group Policy keeps a PowerShell
  execution policy that does not run the profile; `error` is
  PowerShell's message), `wslconfig_unreachable` (WSL: the Windows user
  profile holding `.wslconfig` cannot be found, interop or the drive mount
  being off; edit the file on the PC), `io_error` (anything else).
- `result`: `nothing_to_do` when `--shell-wrapper` was asked for and no
  supported shell (bash, zsh, fish, PowerShell) was found (takes
  precedence); otherwise `ok` without any error (also when everything is
  already in place and `changes` is empty), `failed` when there are errors
  and no target was planned/applied cleanly or already in place, and
  `partial` in between. Files written successfully are not rolled back.
- `login_shell`: the base name of `$SHELL` (`""` when unset; on Windows
  sshd sets it to its `DefaultShell`, `cmd.exe` when that is unset), e.g.
  for telling the user which shell was found when the result is
  `nothing_to_do`.
- `applied` is true when `--apply` wrote every change (and the manifest).
- `notes[]`: remarks for the user (below).

`notes[]` of `install` and `integrate` are `{code, text, args?}`. `text`
is the remark in English, with the values of `args` filled in, and may be
reworded; `code` keeps its meaning, so a client can word the remark itself
from `code` and `args` (an object of strings). A client shows `text` for a
code it does not know.

| code | args | remark |
|---|---|---|
| `claude_restart` | – | running Claude sessions load the new hooks only after a restart |
| `claude_windows_hooks` | – | on Windows the hooks run `stagent.exe` directly; deleting the binary without `uninstall --level unhook` leaves hooks that error until removed (`doctor` lists them as orphans) |
| `omp_restart` | – | running omp sessions load the extension only after a restart (given when the extension changes and omp is on the host) |
| `pi_restart` | – | running Pi sessions load the extension only after a restart (or `/reload`) (given when the extension changes and pi is on the host) |
| `copilot_restart` | – | running Copilot CLI sessions load the hooks (`$COPILOT_HOME/hooks/ssh-term-stagent.json`, default `~/.copilot/hooks/`) only after a restart (given when the hooks file changes and copilot is on the host) |
| `qwen_restart` | – | running Qwen Code sessions load the extension's hooks (`$QWEN_HOME/extensions/stagent/qwen-extension.json`, default `~/.qwen/extensions/`) only after a restart (given when the extension changes and qwen is on the host) |
| `grok_restart` | – | running Grok Build sessions load the hooks (`$GROK_HOME/hooks/ssh-term-stagent.json`, default `~/.grok/hooks/`) only after a restart or `/hooks` → `r` (given when the hooks file changes and grok is on the host) |
| `codex_trust` | – | Codex asks to review and trust the new hooks at its next start; stagent writes no trust entries |
| `codex_notify_fallback` | `reason` | Codex is integrated through the notify program (turn complete only, no approvals); `reason`: `inline_features` (`features` is an inline table), `hooks_removed` (this Codex removed the hooks feature), `no_hooks_feature` (this Codex has none) |
| `codex_notify_kept` | `command` | Codex already has another notify program (`command`); stagent left it, so turn-complete events are not reported |
| `codex_features_kept` | – | removing left `[features] hooks` as it is: it changed after stagent enabled it |
| `no_shell` | – | no supported shell rc file was found; nothing to wrap (`result` `nothing_to_do`) |
| `powershell_no_bom` | `path`, `bin` | the profile `path` has no UTF-8 BOM and the wrapper names stagent by the non-ASCII path `bin`; Windows PowerShell 5.1 will not find it |
| `cmd_not_wrapped` | `shell` | (`--shell-wrapper`, Windows) the SSH default shell `shell` is cmd, which has no profile: the wrapper goes into the PowerShell profiles only |
| `binary_missing` | `path` | stagent is not installed at `path` yet; hooks and wrappers stay inactive until it is |
| `service_linger` | – | (`--service`, systemd) lingering is off, so the user service stops at the last logout |
| `launch_agent` | – | (`--service`, macOS) the LaunchAgent runs in the user domain and survives logout; starting before any login after a restart is unverified |
| `terminal_no_profiles` | – | Terminal.app has no saved profiles; nothing to change |
| `terminal_running` | – | Terminal.app is running and applies the change once it is quit and opened again |
| `wsl_restart` | – | (`--wsl-keep-running`, `--remove wsl-keep-running`) WSL reads `.wslconfig` when it starts: the change applies after `wsl --shutdown` or a restart of the PC |
| `not_applied` | `failed` | (`--apply`) the change ids that failed, comma-separated (`manifest: <error>` when the manifest could not be saved) |
| `legacy_daemon_stopped` | `addr` | (`install`) a daemon of a version before 0.3.0 at `addr` was stopped; sessions it had keep running but are no longer listed |
| `daemon_replace_failed` | `running`, `version`, `error` | (`install`) the running daemon (`running`) could not be replaced by this `version` |
| `declined` | `ids` | the changes left out because the user declined them (`--decline`, or remembered in the manifest), comma-separated; `integrate --apply --undecline <id>` adds one |

`--shell-wrapper` writes the wrapper block to `~/.bashrc` (when it exists
or bash is the login shell), `$ZDOTDIR/.zshrc` (same for zsh), a fish file
in `~/.config/fish/conf.d/` (fish login shell or `~/.config/fish`
present) and, on Windows, the Windows PowerShell and PowerShell 7
profiles. On Linux and macOS, when bash is wrapped and `~/.bash_profile`
exists, the block also goes there (id `shell-bash-profile`): a login bash,
as macOS Terminal starts, reads only that file. New PowerShell profiles are
written as UTF-8 without BOM (an existing file keeps its encoding); the
block names stagent as `Join-Path $env:USERPROFILE
'.ssh-term\agent\bin\stagent.exe'`, so it is ASCII. Only when stagent lies
outside `%USERPROFILE%` is the path written literally, and if it has
non-ASCII characters and the profile has no BOM, `notes` warns that
Windows PowerShell 5.1 would misread it. `--remove shell-wrapper` and
`uninstall --level unhook` take the block out of every one of these files.

Removing (`--remove`, `uninstall --level unhook`) brings a file back to its
state before stagent when it is still exactly what stagent last wrote:
a file stagent created is deleted, together with the directories stagent
created for it (e.g. `~/.omp/agent/extensions`, and `~/.omp` when it did
not exist) once they are empty again; a file stagent edited is restored
from the backup it took at the first edit (`<file>.sshterm-bak-<UTC
time>`), and the backup is deleted. When the file changed since, only
stagent's elements are taken out and the backup stays, as the only copy
of the content before stagent: `doctor` lists it (`purge` level) and
`uninstall --level purge` deletes it. A directory holding anything else
stays. Pi's extension, Copilot CLI's hooks file, Qwen Code's extension,
OpenCode's plugin and Grok Build's hooks file are also removed where the manifest records them, so one written under
another `PI_CODING_AGENT_DIR` / `COPILOT_HOME` / `QWEN_HOME` /
`OPENCODE_CONFIG_DIR` / `XDG_CONFIG_HOME` / `GROK_HOME` than the
current one goes too
(`doctor` lists it there until then).

`install` completes an update of the binary (the app runs it after
placing a new one):

- The shell wrapper blocks already in place are rewritten to this
  version's block; where bash has the block, an existing `~/.bash_profile`
  gets it too. A host without the wrapper gets none. Each rewritten file is
  an entry of `changes[]` in `integrate`'s form (with `error` /
  `error_code` when it could not be written); a second `install` has
  nothing to change.
- A running daemon of another version is stopped as `uninstall --level
  stop` stops it (holders take it as deliberate) and started again from
  this binary: through the login service when one is installed (`systemctl
  --user restart`, `launchctl kickstart -k`, `schtasks /Run`), detached
  otherwise or when the service manager refuses. The holders keep their
  sessions and register them with the new daemon. `replaced_daemon` is the
  version replaced, once the new daemon answers; a failure is a note, and
  `doctor` keeps reporting the mismatch. Run by a coding agent, `install`
  cannot stop the daemon (`daemon.shutdown` fails with `agent_refused`;
  the daemon is not killed instead): the note says so, and a person runs
  it again in a terminal. `uninstall --level stop` and `integrate
  --service` fail the same way.

Sockets live in `run_dir`. On Linux (without `STAGENT_HOME`) that is
`<TMPDIR or /tmp>/stagent-<uid>`, not `$XDG_RUNTIME_DIR`, which logind
removes at the user's last logout and with it every detached session's
socket. It is created with mode 0700; stagent refuses to use it (the
command fails with an error naming it) when it is a symlink or not a
directory, belongs to another user or is accessible by group or others.
One that belongs to another user is reported as `blocked` by `hello` and
`doctor`, and requests that need it fail with `foreign_owner`.
Holders and the daemon touch their sockets and `run_dir` every hour so tmp
cleaners keep them. `install` stops a daemon of an earlier version still
listening at `$XDG_RUNTIME_DIR/stagent/stagent.sock` (best effort, reported
in `notes`); sessions that version started stay reachable only through its
old directory until they end. With `STAGENT_HOME` (tests, isolated
installs) `run_dir` is `<root>/run`, or a `stagent-<uid>-<hash>` directory
in tmp when socket paths would be too long there.

`DoctorReport`:

```json
{
  "version": "0.1.0", "protocol": 1, "os": "linux", "arch": "amd64", "home": "/home/u",
  "host_id": "0123456789abcdef0123456789abcdef",
  "layout": {"root": "...", "bin": "...", "run_dir": "...", "data_dir": "...", "data_on_network_fs": false},
  "daemon": {"running": true, "pid": 123, "version": "0.1.0", "sessions": 2,
             "bootstrap_swapped": null, "bootstrap_error": null},
  "blocked": null,
  "harnesses": [
    {"id": "claude", "found": true, "path": "/usr/bin/claude", "version": "2.1.284",
     "config_path": "/home/u/.claude/settings.json", "integrated": true,
     "hooks_supported": true, "notes": [], "outdated": false, "declined": [],
     "remote_control_at_startup": null}
  ],
  "statusline": {"installed": true, "replaced": false, "user_status_line": true,
                 "files": [{"path": "/home/u/.claude/settings.json", "state": "relay"}]},
  "shell_wrapper": {"installed": false, "files": [], "last_run_at": null, "last_run_survives_logout": null,
                    "last_run_bootstrap_error": null},
  "service": {"kind": "systemd|launchd|schtasks|none", "installed": false, "running": false},
  "persistence": {"run_dir": "/tmp/stagent-1000", "run_dir_survives_logout": true,
                  "kill_user_processes": false, "linger": true,
                  "linger_needed": false, "linger_reason": null, "linger_enabled_by_stagent": false,
                  "wsl": null},
  "terminal": null,
  "powershell": null,
  "redirection_guard": null,
  "notify": {"last_error": {"ntfy": {"at": 1767225600000, "status": 429, "error": "429 Too Many Requests"}}},
  "screen_rules": {"dir": "/home/u/.ssh-term/agent/screen-rules",
                   "files": [{"path": "/home/u/.ssh-term/agent/screen-rules/codex.json", "name": "codex", "used": true}]},
  "unwrapped": [{"conversation_id": "…", "harness": "claude", "cwd": "/home/u/api", "reason": "old_terminal",
                 "first_seen_at": 1767225600000, "last_activity_at": 1767225900000}],
  "orphans": [{"target": "/home/u/.claude/settings.json", "detail": "..."}],
  "problems": []
}
```

`shell_wrapper.files` lists the files that hold the wrapper block, and
`last_run_at` (unix ms, `null` when never) is when `stagent run
--handoff=auto` — which only the shell wrappers pass — last started a
program on this host, i.e. the last start through a wrapper.
`last_run_survives_logout` is whether that start outlives the user's
logout: on Linux, where it ended up after leaving the login session (see
"Leaving the login session"), judged with `kill_user_processes` and
`linger` as they are now, so turning lingering off makes it false for a
start under the service manager; on macOS, whether it swapped to the
per-user bootstrap port, so that the programs the agent starts can still
use the network after a logout from the GUI. `null` when it cannot be
told, on Windows, or the start was recorded by stagent before 0.4.0 (on
Linux, before 0.4.1).
`last_run_bootstrap_error` is why that swap failed (macOS), `null`
otherwise; a failure adds a `problems` line.

`daemon.bootstrap_swapped` is whether the running daemon swapped to the
per-user bootstrap port when it started (macOS), with
`daemon.bootstrap_error` saying why not (`null` otherwise; a failure adds a
`problems` line). Both are `null` when no daemon runs, off macOS, or the
daemon is a version before 0.4.0 (it does not report it).

`terminal` (macOS; `null` elsewhere) is Terminal.app's close confirmation
(`integrate --terminal`): `{"profiles": 3, "no_warn": false,
"added_by_stagent": false}`. `profiles` is the number of saved Terminal
profiles (0 when none or unreadable), `no_warn` whether every one has
`stagent` in `noWarnProcesses`, and `added_by_stagent` whether the
manifest records profiles stagent added it to.

`powershell` (Windows; `null` elsewhere) lists each installed PowerShell —
Windows PowerShell 5.1, then PowerShell 7 when `pwsh` is on `PATH`:
`[{"id": "powershell", "name": "Windows PowerShell 5.1", "path":
"C:\\WINDOWS\\System32\\WindowsPowerShell\\v1.0\\powershell.exe",
"execution_policy": "Restricted", "loads_profile": false}]`.
`execution_policy` is its effective policy (`Get-ExecutionPolicy`), `null`
when it cannot be read; `loads_profile` is false when that policy keeps the
profile with the wrapper from running (`Restricted`, `AllSigned`: the block
is not signed), `null` when unknown. A `false` adds a `problems` line
suggesting `integrate --execution-policy`.

`redirection_guard` (Windows; `null` elsewhere or when Windows cannot
tell) is whether `doctor` itself runs with RedirectionGuard
(`ProcessRedirectionTrustPolicy.EnforceRedirectionTrust`). sshd gets it
from its Image File Execution Options and every process started over SSH
inherits it, holders of kept shells included, even after leaving sshd's
job: such processes do not follow junctions a non-administrator created,
so tools reached through one (scoop's shims) fail in kept shells. stagent
treats it as a known limitation.

`host_id` is the host's id (see `hello`), absent until stagent created it;
`doctor` only reads it.

`blocked` is `hello`'s `blocked` (`{path, owner}`, or `null`); when set,
`problems` names it too.

`unwrapped` is the running daemon's list of agents started without a
stagent session (`UnwrappedLaunch`, the same as `watch`'s); `[]` when the
daemon does not run.

`screen_rules` lists the override files of the screen rules in `dir` (see
"Screen rules"): `files[]` `{path, name, used, error?}`, by file name,
`[]` when there are none. A file that is not `used` keeps the built-in
rules; `error` says why, and `problems` has a line naming the file.

`statusline` (since 0.19.0, #1559) is the statusLine relay of
`integrate --statusline`, over the `settings.json` files it edits (and
any the manifest records): `files[]` `{path, state}` with `state` one of
`relay` (the relay is the statusLine), `replaced` (the manifest records
the relay but the statusLine is another now, or gone: the limit windows
are not measured there, and `problems` says so), `other` (a statusLine
of the user's, never relayed) and `none`. `installed`: some file is
`relay`. `replaced`: some file is `replaced`. `user_status_line`: the
user has a statusLine of their own — the one the relay runs, or one
`--statusline` would keep (`other`, `replaced`).

`outdated` (since 0.31.1) is true when the harness is `found` and
`integrated` and `integrate --harness <id>` would create or change
something, other than what the user declined: typically after an update
of stagent that hooks more events or adds the MCP server, or after one of
stagent's elements was taken out by hand. It is integrate's own plan for
this host, so what integrate never adds here (the MCP server on Windows,
hooks where Codex has none and runs the notify program) never makes it
true; a target integrate cannot plan does not either. A client offers
`integrate --plan --harness <the outdated ids>` and applies what the user
accepts. `declined` lists the change ids of the harness the user declined
(`integrate --decline`, kept in the manifest): `claude-mcp` for claude,
`codex-mcp` for codex, `[]` otherwise.

The `claude` item (only it; the others omit the key) has
`remote_control_at_startup`: the value of `remoteControlAtStartup` in the
user's `~/.claude/settings.json` — `true`, `false`, or `null` when the key
is absent, not a boolean, or the file is missing or unreadable. Managed
and project settings are not read, and stagent never changes the setting.

`persistence` tells whether detached sessions outlive the user's logout:
`run_dir_survives_logout` is false when `run_dir` is below
`$XDG_RUNTIME_DIR` (always true off Linux); `kill_user_processes` is
logind's `KillUserProcesses` and `linger` whether lingering is enabled for
the user (`null` when unknown or off Linux).

`linger_needed` says whether agents started on this host end at logout
unless lingering is turned on (`integrate --linger`). On WSL it is always
false: WSL keeps the user's login session for as long as the instance
runs, so lingering changes nothing there (`wsl` does). Elsewhere it is
false when
lingering is on; otherwise, once a start through a wrapper is recorded
and `last_run_survives_logout` is known, it is the opposite of that
(`linger_reason` `last_run`); else true when `kill_user_processes` is true
(`kill_user_processes`) or the user has a login session of type `x11` or
`wayland` now, whose terminals run under the user's service manager
(`graphical_session`). It is `null` when neither `kill_user_processes`
nor `linger` can be read (and off Linux; macOS needs no lingering).
`linger_reason` is `null` unless `linger_needed` is true; then `problems`
says so and suggests
`loginctl enable-linger`. `linger_enabled_by_stagent` is true when the
manifest records that `integrate --linger` turned lingering on. `hello`
reports none of this (it would ask logind at every connection).

`wsl` is `null` unless Linux runs in WSL (`/proc/sys/kernel/osrelease`
names Microsoft). Then it is
`{"distro": "Ubuntu", "config_path": "/mnt/c/Users/me/.wslconfig",
"instance_idle_timeout": 15000, "networking_mode": "nat",
"keep_running_needed": true, "keep_running_by_stagent": false}`:
`distro` is `$WSL_DISTRO_NAME` (`""` when unset); `config_path` the Linux
path of the Windows user's `.wslconfig`, existing or not (`null` when the
Windows profile cannot be reached); `instance_idle_timeout` is `[general]
instanceIdleTimeout` in ms, WSL's default `15000` when the file or key is
absent or not an integer; `networking_mode` is `[wsl2] networkingMode` in
lower case, `"nat"` when absent (both `null` when the file cannot be read,
e.g. UTF-16). `keep_running_needed` is true when WSL shuts the
distribution down once no Windows-side client uses it
(`instance_idle_timeout` ≥ 0; `problems` then says so and suggests
`integrate --apply --wsl-keep-running`), false when it is negative, and
`null` when unknown. It follows the file, which WSL reads only when it
starts: right after `--wsl-keep-running` it is false though WSL may not
have restarted yet. `keep_running_by_stagent` is true when the manifest
records stagent's edit and the file still has the line.

`notify.last_error` is the daemon's last push failure per channel (see
`config.get`), read from its file, so it is reported whether or not the
daemon runs; `{}` when none. Each failing channel adds a `problems` line
(`notify: the last push to ntfy failed at <RFC 3339 time>: <error>`); the
chat destination's names its `kind` (`notify: the last push to chat
failed at <RFC 3339 time> (<kind>): <error>`), and a `revoked` one adds
`; the destination was disabled on the service side; set a new URL from
the app`.

## Command-line tools

These run in a terminal on the server; the app does not use them.

`stagent open URL` (since 0.32.0) opens an http or https URL in the
browser of the machine the app runs on: it calls `browser.open` on the
daemon with the URL and the session it runs in (`STAGENT_SESSION_ID`),
and the app opens it, forwarding a localhost URL's port first (see
`open_url`). It starts no daemon. When no app takes it (no daemon, no app
watching, or it is refused) it exits 1 and prints the URL on stderr for
the user to open by hand; a usage error exits 2. Kept shells have it as
their `BROWSER` (see `session.spawn`).

`stagent run [--detached | --handoff[=auto]] [--id ID] [--cols N --rows N]
[--cwd DIR] -- <cmd> [args...]` runs `<cmd>` as a session. Without
`--detached` it is mirrored on the terminal it was started in
(passthrough), which owns the size; when that terminal hangs up the
program gets SIGHUP. With `--handoff` (`persist`; passthrough only, a usage
error with `--detached`) the hangup — SIGHUP to `stagent run`, or its
terminal input failing with EOF/EIO — does not reach the program:
mirroring stops, the session's `mode` becomes `detached` (`holder.update`,
so watchers get `session.updated`), the holder starts answering terminal
queries, the local size is no longer followed and `session.resize` works
without `force`. Later hangups are ignored. A handed-off session stays
where `stagent run` started (see below). On Windows a closing console
still ends the process, so a handoff only happens when console input
reaches EOF.

The local terminal holds the program back, as any terminal does, only
while it takes output. A write to it that makes no progress for 2 s (a
Windows console with a selection, an SSH client gone without a hangup)
counts as a terminal that stopped reading: output to it is dropped, so
attached clients keep getting the program's output and the program does
not block, and once it reads again it is redrawn with a snapshot of the
screen. Lines that scrolled by meanwhile are missing from its own
scrollback (`session.scrollback` has them).

A `--detached` holder writes its diagnostics to stderr. When stderr is a
pipe or socket (`stagent run --detached` run over an SSH exec channel),
the holder points it at `log/<id>.log` once the program runs, after one
line naming that file: the reader goes away with the connection, and a
later diagnostic would otherwise end the holder with SIGPIPE (Windows has
none and keeps stderr). Errors before the program runs still reach the
original stderr.

`--handoff=auto` (also passthrough only) decides at every start, in this
order: the environment variable `STAGENT_HANDOFF` when it is exactly `0`
(no handoff) or `1` (handoff) — any other value is ignored; else
`config.json`'s `disable_handoff` (true: no handoff); else handoff. Plain
`--handoff` always hands off and no flag never does, whatever the
environment and config say. Each `--handoff=auto` start is recorded for
`doctor` (`shell_wrapper.last_run_at`, `last_run_survives_logout`,
`last_run_bootstrap_error`).

Leaving the login session (Linux): before it starts anything (the daemon,
the program), `stagent run` — and likewise `stagent daemon` — moves itself
into a new transient scope of the user's systemd service manager, with the
D-Bus call `systemd-run --user --scope` makes (`StartTransientUnit` of
`stagent-run-<pid>-<random>.scope` / `stagent-daemon-…` with its own pid),
and waits until `/proc/self/cgroup` has changed. It does so only when
logind's `KillUserProcesses` is yes (a login session's processes are killed
when it ends) or lingering is on (the service manager outlives every
logout); with `KillUserProcesses=no` and no lingering the login session
outlives the last logout while the service manager does not, so it stays.
A process already in a service unit (the daemon of `integrate --service`)
stays too. If the call fails the process runs on where it is. Everything
it starts inherits the scope. A wrapper start then records where it runs
from its cgroup — a login session's scope, under the service manager, or
outside the user's slice — and `doctor` judges from that and logind's
settings at the time it runs whether the start outlives logout: in a login
session's scope unless `KillUserProcesses` is yes, under the service
manager when lingering is on, and outside the user's slice always.

Leaving the GUI session's bootstrap namespace (macOS): a process started
from a terminal of the GUI login session keeps running after the user logs
out of the GUI, but the session's Mach bootstrap port it inherited no
longer reaches services such as configd, so programs it starts later
cannot resolve host names. So before it starts anything, `stagent run`
(passthrough, `--handoff`, `--detached`) and `stagent daemon` make the
three calls tmux makes (`bootstrap_get_root`,
`bootstrap_look_up_per_user` for the user, `task_set_bootstrap_port`) and
update libSystem's `bootstrap_port`, always. Everything they start
inherits the per-user port: the agent, its tools, hooks and a daemon a
holder starts. While the user is logged in the keychain stays reachable.
If a call fails the process runs on with the port it had: a detached
holder writes the reason to its log, the daemon to `daemon.log`, a wrapper
start records it (`last_run_bootstrap_error`) and the daemon reports it
(`daemon.bootstrap_error`). The calls go through `ebitengine/purego`, so
the binary stays `CGO_ENABLED=0`.

Starting in the GUI login session (macOS): the login keychain is unlocked
only for processes of the GUI login session — what counts is the audit
session, not the bootstrap port — so an agent started from an SSH session
(or a `user/<uid>` job) finds it locked, and claude reports itself logged
out. So while the user is logged in to the GUI, the bridge starts a
`session.spawn` holder from a one-off launchd job it loads into
`gui/<uid>` (label `com.obutora.stagent.spawn-<random>`, the plist and a
spec with the arguments, directory and environment written next to the
holder's log and deleted again). The job runs `stagent spawn-task <spec>`,
which starts the holder detached — outside the job, which the GUI logout
stops — and removes the job. The holder still swaps to the per-user
bootstrap port as above. When `launchctl bootstrap gui/<uid>` fails (no
GUI login), the holder is started directly, without the keychain, and its
log says why. claude then asks to log in; a `/login` there is saved to
`~/.claude/.credentials.json` (claude's fallback when it cannot write the
keychain), which later sessions started outside the GUI session read.
Schedule runs start the same way and record whether they did not get
into the GUI login session (`outside_gui`; see "Schedules").

In a terminal (not `--detached`), just before the program starts, `stagent
run` prints one line to stderr when the daemon holds agent sessions on the
host — harness other than `other`, not ended, `mode` `detached` and no
client attached — naming their number and `stagent ls`, e.g. ``stagent: 2
agent sessions are held on this host; `stagent ls` lists them``. It prints
this whatever the handoff choice, and nothing when there are none or the
daemon does not answer within a fraction of a second (it is not started
for this).

A Codex CLI 0.156 or later (`codex --version`, asked with the session's
environment and working directory, 5 s at most) is started with
`--no-daemon` added right after the program, unless the command already has
it or is one Codex refuses it with (`codex agents`, `--remote`). From 0.157
Codex otherwise runs its threads in one shared `codex app-server
--managed-daemon` per `CODEX_HOME`, which keeps the environment of the codex
that started it, so the hooks of every later session would carry that
session's `STAGENT_SESSION_ID`. The session's `command` stays as given.

Likewise an OpenCode 2 or later (`opencode --version`, `opencode v2.3.0`;
asked the same way) running its terminal UI — not one of its commands
(the shell wrapper's batch rule), not given `--standalone` or `--server`
already — is started with `--standalone` added right after the program
(#1589): it then runs a server of its own as its child, with the session's
environment, where stagent's plugin runs. Otherwise the UI connects to
OpenCode's background service, which keeps the environment of whoever
started it, so the plugin's hooks would carry another session's
`STAGENT_SESSION_ID` (or none). OpenCode 1 has no such flag and is left
as it is.

The shell wrappers (`integrate --shell-wrapper`; bash/zsh block, fish file,
PowerShell profile block) define functions `claude`, `codex`, `omp`, `pi`,
`copilot`, `qwen`, `opencode`, `grok` and `agy` (every harness stagent knows)
that run the real command as `stagent run --handoff=auto -- <name>
<args…>` when the shell is interactive, stdin and stdout are terminals, the
shell is not already inside a stagent session (`STAGENT_SESSION_ID` unset)
and the stagent binary exists. Non-interactive invocations run the real
command directly: claude with `-p` / `--print` anywhere in its arguments,
codex whose first argument is `exec` / `e`, omp with `-p` / `--print` or a
`--mode` (`--mode X` or `--mode=X`) other than `text`, pi with `-p` /
`--print` / `--no-session`, a `--mode` other than `text`, or a first
argument `install`, `remove`, `uninstall`, `update`, `list`, `config`,
`auth` or `mcp`, copilot with `-p` / `--prompt` / `--prompt=…` / `--acp`
or a first argument that is one of its subcommands (`login`, `help`,
`init`, `config`, `update`, `version`, `workflow`, `sessions`, `memories`,
`plugin`, `mcp`, `skill`, `instruction`, `lsp`, `sandbox`, `completion`,
`app`), qwen with `-p` / `--prompt` / `--prompt=…` / `--acp` / `-o` /
`--output-format` / `--output-format=…`, a first argument that is one of
its subcommands (`agents`, `attach`, `autofix-pr`, `auth`, `batch`,
`board`, `channel`, `extensions`, `hooks`, `mcp`, `memory`, `review`,
`sandbox`, `serve`, `daemon`, `sessions`, `update`), or a positional
argument — its prompt, which it runs once and exits with — without `-i` /
`--prompt-interactive` (also `--prompt-interactive=…`), which runs it in
the terminal UI: an argument that is no option (a lone `-` is no option) and not
the value of an option that takes one (`-m`, `--approval-mode`, `-r`,
`--resume`, … as `qwen --help` lists them), or any argument after `--`;
opencode with `-h` / `--help` / `-v` / `--version` / `--completions` /
`--completions=…` or a first argument that is one of its commands (`run`,
`serve`, `service`, `session`, `api`, `debug`, `auth`, `mcp`, `plugin`,
`models`, `stats`, `upgrade`, `update`, `uninstall`, `acp`, `reload`,
`pair`, and `mini`, its minimal interface, which the app does not read);
grok with `-p` / `--single` / `--prompt-file` / `--prompt-json` (also
`--single=…`, `--prompt-file=…`, `--prompt-json=…`), `-h` / `--help` / `-v`
/ `--version`, or a first argument that is one of its commands (`agent`,
`clone`, `completions`, `doctor`, `du`, `disk-usage`, `export`, `help`,
`inspect`, `leader`, `login`, `logout`, `mcp`, `memory`, `models`,
`plugin`, `sessions`, `setup`, `trace`, `update`, `usage`, `version`, `v`,
`worker`, `worktree`, `wrap`; not `dashboard`, a view of its terminal UI —
a positional argument is the terminal UI's first prompt); agy with `-p` /
`--print` / `--prompt` (also `--print=…`, `--prompt=…`; `-i` /
`--prompt-interactive` runs its prompt in the terminal UI), `-h` /
`--help` / `--version`, or a first argument that is one of its commands
(`acp`, `agent`, `agents`, `changelog`, `help`, `install`, `mcp`,
`mic-serve`, `models`, `plugin`, `plugins`, `remote-control`, `update`).
The block also exports `STAGENT_SHELL_WRAPPER=1`, marking shells
that have the wrapper.
The wrapper itself does not look at `STAGENT_HANDOFF`; `stagent run
--handoff=auto` does. The PowerShell block also wraps the prompt defined
before it with the working-directory hook described under
`session.spawn` (each prompt sets the process's working directory to the
shell's file system location), so a terminal sshd starts in PowerShell
moves the repository the GitHub screen sees with `Set-Location`; a prompt
a later part of the profile defines replaces it.

The bash/zsh block and the fish file also mark the prompts with OSC 133
(since 0.32.0): `A` where a prompt starts, `B` where the command line
starts, `C` where the command's output starts and `D ; <exit code>` where
it ended — what the app moves between prompts and copies one command's
output with, and what notifies a long command (see "Shell commands" under
"Program status"). The shell decides at its first prompt, once every
startup file ran, and leaves itself as it is when `TERM` is `dumb`, iTerm2's
shell integration is loaded (`ITERM_SHELL_INTEGRATION_INSTALLED`), or its
prompt strings, prompt hooks or (bash, zsh) any function already hold
`133;` — kitty's, Ghostty's and WezTerm's integrations and themes that mark
prompts. fish 4 marks its prompts itself and is left alone. bash and zsh
get `D` (with `$?` / `%?`) and `A` at the start of `PS1` and `B` at its
end, put back at every prompt by a hook that runs after the other prompt
hooks (themes that rebuild `PS1`), and `C` in `PS0` (bash 4.4 and later;
older bash marks no command, so it raises no command notification) or a
`preexec` hook (zsh); fish 3 gets `A`, `C` and `D` from its
`fish_prompt`, `fish_preexec` and `fish_postexec` events and `B` after
the prompt its `fish_prompt` function writes, which the wrapper wraps as
it is at the first prompt. A `D` with no
`C` since the last prompt (the first prompt, an empty line) ends no
command.

`stagent ls [--json]` lists the daemon's sessions (`sessions.list`), most
recent `last_activity_at` first: a table of ID, MODE, STATE, LAST ACTIVITY
(relative), PC INPUT (`last_local_input_at`, relative; `-` when unset),
COMMAND and TITLE/CWD (the title the program set, else the working
directory), or with `--json` the `{sessions[]}` result on one line.
Without a running daemon the list is empty and the exit status 0.

`stagent attach [ID | --last] [--detach-key ctrl-X]` attaches the terminal
it runs in (stdin must be a terminal) to a session, talking to the holder
directly: the terminal goes into raw mode, the session is resized to the
terminal's size (`force`, again on every SIGWINCH), and a raw attach
(without `since`) streams the snapshot and then the output to stdout while
keystrokes go to `session.input` as `text` (bytes that are not UTF-8 arrive
as U+FFFD). The resize has no pixels (see "Sizes in pixels and images").
Replies of the local terminal to the program's queries are filtered out
of the keystrokes — CPR `ESC [ r ; c R` (and `ESC [ ? r ; c R`), DA `ESC
[ ? … c` / `ESC [ > … c`, DECRPM `ESC [ ? … $ y`, OSC 10/11/12/4 colour
replies, XTVERSION `ESC P > | … ESC \` and, while the session's size has
pixels (the attach result's and the last `resize`'s `width_px`), the pixel
size reports `ESC [ 4 ; h ; w t` / `ESC [ 6 ; h ; w t` and Kitty graphics
answers `ESC _ G … ESC \`; keys, mouse reports and focus reports (`ESC [
I` / `ESC [ O`) pass — because the holder answers those queries itself.
Without pixels the local terminal's answers to image queries reach the
program. xterm's modified F3 (`ESC [ 1 ; m R`) cannot be told from a CPR
and is dropped too. With an ID the holder is asked directly, so
no daemon is needed. Without one it attaches the only live session and
fails, listing them, when there are none or several; `--last` takes the
live session with the newest `last_activity_at`. Neither ever picks the
session the command itself runs in (`STAGENT_SESSION_ID`), and naming it is
an error. The detach key (default Ctrl-], `--detach-key ctrl-X` for X in
`@`, `a`–`z`, `\`, `]`, `^`, `_`; not Ctrl-[, which is ESC) detaches and
prints `[detached]` once no second press follows within 300 ms; pressing it
twice in a row sends it to the program once. Every exit resets the input
and screen modes the program may have left on and restores the terminal.
Exit status: 0 detached; N when the session ends (`[session ended (exit
N)]`); 1 when the holder is unreachable or the connection is lost
(`[connection to session lost]`); 128+signal on SIGTERM / SIGHUP / SIGINT;
2 for usage errors, no terminal or no session to choose. Not available on
Windows.

`stagent status [--id ID] [--kind permission|question|auth] [--progress
N] [--app NAME] [--title TEXT] <state> [message]` (since 0.32.0, #2162)
writes one program status report (OSC 7501, see "Program status") to
standard output and exits 0: `state` `idle|working|done|blocked|error|clear`,
`message` its `msg`, `--title` its `title` (both base64-encoded for the
report). It refuses with exit 2 and writes nothing what a terminal would
discard or drop: an unknown state, `--kind` without `blocked`,
`--progress` without `working` or `blocked` or outside 0–100, an `--id`
or `--app` outside the grammar, text over its limit, not UTF-8 or with a
control character (a newline: one line only). Run in a stagent session,
the holder takes the report; in any other terminal it is an unknown OSC,
ignored.

```sh
stagent status working "写真を同期しています"
rsync -a ~/Photos backup:/photos && stagent status done "同期しました" || stagent status error "rsync が失敗しました"
```

`stagent statusline claude` (since 0.19.0, #1559) is the statusLine
command `integrate --statusline` gives Claude Code; Claude Code runs it
with the statusLine JSON on stdin. It reads stdin to its end and runs the
user's own statusLine — the command recorded in the manifest for the
`settings.json` of its configuration directory (`CLAUDE_CONFIG_DIR`,
else `~/.claude`) — with the same input and environment, through `sh -c`
(Windows: Git Bash — `CLAUDE_CODE_GIT_BASH_PATH`, else the one next to
`git` — else PowerShell). Its stdout and stderr are the relay's, and the
relay exits with its exit code. Without a recorded command it prints
nothing and exits 0, so Claude Code shows what it showed before. A
SIGINT/SIGTERM ending the relay ends the command too.

Alongside, when the input is JSON with a `rate_limits` object, it sends
`usage.report` (see "Limit windows"; `session_id`, `transcript_path`,
`rate_limits`, the configuration directory) to the daemon as a
notification: at most 100 ms to connect, never starting a daemon, and at
most once per 15 s per session — `state/statusline/<session_id>`'s
modification time is when the session last sent (marks older than a day
are deleted). The user's statusLine is not held back by it: once that
ends, the relay waits for the report only until 150 ms after its own
start. An input that is not JSON, one without `rate_limits`, or a daemon
that does not run changes nothing but the report.

`stagent delegate [--title T] [--role R] [--harness H] [--model M]
[--isolation worktree|shared] [--permission read|write] [--id
CLIENT_REQUEST_ID] [--] <task…>` (since 0.31.0, Linux and macOS) is
`delegation.open` for an agent with a shell (see "Delegation requests"):
the words after the flags are `task`, read from stdin when they are `-`
or missing. `stagent delegate show <id>` is `delegation.get`, `stagent
delegate list` `delegation.list {mine: true}`. Each prints the result as
JSON on stdout and exits 0; an error is `stagent delegate: <code>:
<message>` on stderr, exit 1 (2 for usage errors). It starts the daemon
when none runs.

`stagent mcp` (since 0.31.0) is an MCP server over stdio
(newline-delimited JSON-RPC 2.0; `initialize`, `ping`, `tools/list`,
`tools/call`) that `integrate` registers with Claude Code and Codex. The
harness starts it outside its sandbox, so a sandboxed agent can ask
without the daemon's socket being opened to it. Its tools, each with
`_meta: {"anthropic/alwaysLoad": true}`: `delegate_task` (the arguments
of `delegation.open`) and `delegation_status` (`{id}`, `delegation.get`).
A call's `arguments` may also come as a string holding the JSON object.
The result is the method's result as JSON text (and
`structuredContent`); a refusal is a tool error (`isError: true`) with
`<code>: <message>`. Each call connects to the daemon on its own, from
the server's process, whose parent is the agent.

`stagent ask <question> --choice <value> --choice <value> [...]
[--timeout <seconds>]` (Linux and macOS, since 0.42.0) asks the phone a
host question (see "Host questions") and waits for it. Flags may come
before or after the question; `--` ends them. `--timeout` is 1 to 86400
seconds (default 600). `from` is the command line of the process that ran
`stagent ask` (its parent: the script) and the working directory. Before
anything is sent it creates or checks the stagent directories as every
command does (`EnsureDirs`): a run directory in the shared temporary
directory that another user owns, that is a symlink or that the group or
others can enter is refused, never repaired; so is a daemon socket
another user serves (`foreign_owner`). It starts the daemon when none
runs. Exit status: 0 a choice was picked (printed on stdout with a
newline), 1 the question was closed without one, 2 nobody answered in
time, 3 no phone can answer (`no_answerer`), 4 refused — a coding agent's
process (`agent_refused`), past the limits or a bad argument
(`bad_request`), questions from this host turned off or too many waiting
(`refused`), an unsafe stagent location, or Windows — and 5 failed (the
daemon did not come up, the connection broke). The reason is on stderr.

```sh
if [ "$(stagent ask '本番に deploy する？' --choice yes --choice no)" = yes ]; then
  ./deploy.sh
fi
```

## Screen rules

The holder reads its session's screen to tell the coding agents' menus
and question UIs apart: the permission menu of a prompt watch
(`holder.prompt_watch`), the question UI of a question watch
(`holder.question_watch`) and any menu, on which a chat message is refused
(`menu_open`). What it looks for is in rules files, one per harness
(`claude`, `codex`, `omp`, `pi`, `copilot`, `qwen`, `opencode`, `grok`,
`antigravity`) and one every harness shares (`common`). The ones stagent ships are built in
(`internal/screenrules/builtin/<name>.json`); a host overrides them with
a file of the same name in `~/.ssh-term/agent/screen-rules/`
(`<name>.json`). A holder reads them when it starts, so an override
applies to the sessions started after it, with the stagent already
installed; a running session keeps the rules it started with. There is
no remote update of the rules.

An override is laid over the built-in file: the members it names replace
the built-in ones, an object member by member, and `null` turns a rule
off. `{"question": {"header": "^\\s+Frage \\d+/\\d+"}}` in `codex.json`
changes the header of Codex's question UI and nothing else. A file is
not used — its rules stay built-in, the holder logs it, `doctor` lists
it with the reason (`screen_rules`) and adds a `problems` line — when it
cannot be read, is not one JSON object, has a member stagent does not
know, a pattern that is no regular expression, a missing or invalid
value, or a name that is no rules file (`gemini.json`). Other files than
`*.json` are ignored. Patterns are Go regular expressions (RE2).

| rule | members |
|---|---|
| `common.menu` | `hint`: the pattern of the key hint under a menu's options; `hint_rows`: the rows under the options it may be on (a list with only blanks below is a menu too); `transcript_mark`: the pattern of a transcript entry or a sent prompt, which below a list makes it part of the conversation |
| `<harness>.menu` | `cursor`: the mark of the highlighted option of the harness's numbered menus; `dialog_edge`: how to find its dialog's top edge, the nearest line above the options that is `solid_rule` (a rule of `─━═▔` from the first column), `first_column` (text in the first column) or `box_top` (text starting with `╭`) or `shallow_indent` (text indented two columns at most) — the text from there to the options is a permission menu's signature; `frame`: `box` when its menus are drawn in `│ … │` and read there only (omitted: none); `wrap`: `first_column` when a long option's label wraps to the first column of the lines under it, which continue that option (omitted: a wrapped label is indented under it; not with `frame` or `ends`); `permission_label`: the pattern of the first option's label (number 1) of a permission menu (may be omitted with `ends.permission`); `ends`: a menu with no key hint below it, told by its own end — the last option's label matches `last_label` and within `rows` rows under it there are only blanks before a line matching `below` (a spinner) or the bottom of the screen, `scroll_bar` (a mark drawn in the last column) left out; with `permission` `true` such a menu is a permission menu whatever its first label |
| `<harness>.unnumbered` | `kind` `titled_dialog`: a menu without numbers, options in one column with one under `menu.cursor` and a key hint below, recognized in a dialog (under its `menu.dialog_edge`) whose first line is `title` only |
| `<harness>.question` | the question UI of a harness that draws it as no menu: `kind` `hint_and_header` — `hint` among the last `hint_rows` rows and above it `header`, nothing between starting in the first column (or, the header scrolled away, indented rows up to the top); or `bottom_box` — a box at the bottom of the screen whose top edge matches `title` (or, scrolled away, rows up to the top with an option under `cursor`). A harness without one has its menus read for its questions |
| `<harness>.dialogs` | dialogs drawn right of a bar (`bar`, e.g. `┃`; `scroll_bar`: a mark in the last column, left out), told by their rows and key hints, not by a cursor: `permission`, `question` (the harness's question UI; not with `<harness>.question`) and `trust` (a folder trust prompt, a menu only), the first the screen shows being the harness's menu. `dialog_edge`: `outside_bar` (a line out of the bar) or `title_mark` (a line holding `title_mark`). Each dialog's `kind`: `choice_row` — all options on one row matching `row`, two or more spaces apart, `hint` on one of the `hint_rows` non-blank lines under it; `numbered_rows` — options `1. label` (a description indented under each) without a cursor, right above the lowest line matching `hint`; `radio_rows` — consecutive rows in the bar `N (○) label` numbered from 1 (`z`, a typed answer, last; `●` on the highlighted one), `hint` on one of the `hint_rows` non-blank lines under them; `titled_rows` — under a line reading `title`, consecutive lines matching `rows` one by one. `hint_place`: `bar` or `outside_bar` when the hint must be in or out of the bar (omitted: either) |

Built in, `claude` has `menu` and `unnumbered` (its workspace trust
prompt), `codex` `menu` and `question` (`hint_and_header`), `copilot`
`menu` with `frame` `box`, `omp` `question` (`bottom_box`), `pi` none,
`qwen` `menu` with `ends` (its permission menu, translated, with no key
hint), `opencode` `dialogs` (`choice_row` permission, `numbered_rows`
question), `grok` `dialogs` (`radio_rows` permission and question,
`titled_rows` trust) and `antigravity` `menu` with `wrap` `first_column`
and `unnumbered` (its folder trust prompt, at the top of an otherwise
empty screen: a `titled_dialog` with no edge above it is titled by the
first line of the screen).
Walking the rows, the box and rule characters and the ways the names
above stand for stay code (the comment at the top of
`internal/holder/prompt.go` draws the line).

`stagent explain (--session ID | --file SCREEN) [--harness H] [--json]`
shows which rule matched a screen. `--session` asks the session's holder
(local IPC `session.explain {id, harness?}` → `ScreenExplain`, not
forwarded from the app; a holder of a stagent before it answers
`unknown_method`) to read its screen with the rules it started with;
`--file` reads a screen saved as plain text, a row per line (`tmux
capture-pane -p`; `-` for stdin), with the rules in force now. The screen
is read as harness `H` draws it, else as the session's harness; a file,
and a session that runs no harness, as no harness in particular, and
then the question UI of every harness that draws one of its own is
checked. Without `--json` it prints the same for a person. It exits 0
whatever matched, 1 when the screen cannot be read, 2 on a usage error.

```json
{
  "harness": "codex",
  "rules_dir": "/home/u/.ssh-term/agent/screen-rules",
  "files": [{"path": "/home/u/.ssh-term/agent/screen-rules/codex.json", "name": "codex", "used": true}],
  "checks": [
    {"check": "menu", "harness": "", "matched": true,
     "rules": [{"id": "codex.menu", "origin": "builtin", "rule": {"cursor": "›", "dialog_edge": "first_column", "permission_label": "^Yes"}},
               {"id": "common.menu", "origin": "builtin", "rule": {"hint": "…", "hint_rows": 4, "transcript_mark": "…"}}],
     "lines": [{"line": 23, "text": "  › 1. Red"}, {"line": 24, "text": "    2. Blue"}]},
    {"check": "permission", "harness": "codex", "matched": false,
     "rules": [{"id": "codex.menu", "origin": "builtin", "rule": {"cursor": "›", "dialog_edge": "first_column", "permission_label": "^Yes"}},
               {"id": "common.menu", "origin": "builtin", "rule": {"hint": "…", "hint_rows": 4, "transcript_mark": "…"}}],
     "lines": []},
    {"check": "question", "harness": "codex", "matched": true,
     "rules": [{"id": "codex.question", "origin": "override", "file": "/home/u/.ssh-term/agent/screen-rules/codex.json",
                "rule": {"kind": "hint_and_header", "header": "^\\s+Frage \\d+/\\d+", "hint": "\\benter to submit (?:answer|all)\\b", "hint_rows": 3}}],
     "lines": [{"line": 20, "text": "  Frage 1/2 (2 unanswered)"}, {"line": 28, "text": "  tab to add notes | enter to submit answer"}]}
  ]
}
```

`checks[]` are `menu` (a menu of any harness), `permission` (a prompt
watch's menu, with its `signature`) and `question` (a question watch's
UI), each with the `harness` it reads as (`""`: any). `rules` are the
rules that matched, `<name>.<rule>` with the rule as it is in force and
its `origin`, `builtin` or `override` (with the `file`); for no match,
the rules of that harness that were tried (none for any harness).
`lines` are what matched, 1 being the top row: a menu's options with
their wrapped lines, a question UI's header and hint, or its box's top
and bottom edges. `files` are the override files as `doctor` lists them.

## Harness hooks

Installed hook commands call `stagent hook <harness>` with the harness's
hook payload on stdin. An event name given as an argument (`stagent hook
<harness> <event>`) names the event, else `hook_event_name` inside the
payload does. Codex's `notify` program is `stagent hook codex notify` and
gets the JSON as its last argument. Copilot CLI's hooks file
(`$COPILOT_HOME/hooks/ssh-term-stagent.json`, default
`~/.copilot/hooks/`) registers the PascalCase events `SessionStart`,
`SessionEnd`, `UserPromptSubmit`, `Stop`, `Notification` and
`PermissionRequest`, whose payloads are Claude Code's snake_case form
(the camelCase fields `sessionId`, `transcriptPath`, `toolName`,
`toolArgs` are read too); each hook passes its event as the argument,
`stagent hook copilot <event>`, from a bash command (`[ -x '<bin>' ] &&
'<bin>' hook copilot <event> || true`) and a powershell one (below). Its
`PermissionRequest` hook answers nothing and returns at once: Copilot CLI
shows its menu only after the hook. The omp extension runs `stagent hook
omp` with `{hook_event_name, session_id, transcript_path, cwd, message?,
tool_name?, tool_input?, permission_mode?}` on stdin, and Pi's extension (`$PI_CODING_AGENT_DIR` or `~/.pi/agent`,
`extensions/ssh-term-stagent.ts`) runs `stagent hook pi` with the same and
`argv` (Pi's arguments, `process.argv` after the script), both using
Claude's event names (`SessionStart`, `UserPromptSubmit`, `Stop`,
`SessionEnd`; Pi's: `session_start`, `before_agent_start`,
`agent_settled` — the end of a run no retry, compaction or queued message
follows — and `session_shutdown`). omp's also sends its `ask` tool's
`tool_call` as `PreToolUse` and its `tool_result` as `PostToolUse`, with
`tool_name` `ask` and the call's input as `tool_input` (since 0.20.0, see
"Questions"); no other tool is sent. Both stay silent in a run without a
terminal UI (the extension context's `hasUI` false, e.g. `-p`, `--mode
json`); Pi's also when its arguments hold `-p` /
`--print` or `--mode json` / `--mode rpc` (also `--mode=…`), as Pi
reports a UI in rpc mode, and in a pi that Pi's bash tool started
(`PI_SESSION_ID` set, which Pi gives only to those commands; such a pi
has no terminal and is one of the former anyway), so a nested agent is
not counted twice. Neither waits for the hooks it runs, but for that of
`UserPromptSubmit`: until it ended, or for 10 s (since 0.41.0, see
"Timeline"). A hook never fails the harness: when the daemon is
unreachable it exits 0 without output (Antigravity CLI's prints its
answer, as always; see below).
A hook run with `CLAUDE_CODE_BRIDGE_SESSION_ID` set (claude connected to
Remote Control) tells the daemon so (`notify.skip_when_claude_app_notifies`).
On Windows the commands run `stagent.exe` by its absolute path. Claude Code
runs them through Git Bash or cmd, so its command quotes the path with
forward slashes (`"C:/…/stagent.exe" hook claude`). Codex runs them with
the session's shell, PowerShell on Windows, where a quoted path followed by
arguments does not parse: its command leaves the forward-slash path bare
(`C:/…/stagent.exe hook codex`, valid in every shell), or uses the call
operator (`& 'C:/…/stagent.exe' hook codex`) when the path holds a space
or another character PowerShell reads specially. Copilot CLI's powershell
command keeps the path's backslashes, single-quoted for PowerShell (`'`
doubled), and skips a missing binary as the bash command does: `if
(Test-Path -LiteralPath 'C:\…\stagent.exe') { & 'C:\…\stagent.exe' hook
copilot <event> }`.

Qwen Code (since #1587) reads the hooks of an extension of stagent's,
`$QWEN_HOME/extensions/stagent/qwen-extension.json` (default
`~/.qwen/extensions/`), along with those of its settings and in a folder it
does not trust too; stagent never edits Qwen Code's `settings.json` (JSON
with comments). The manifest (`name` `stagent`, `version` `1.1.0`) holds
Claude Code's hooks form for `SessionStart`, `SessionEnd`,
`UserPromptSubmit`, `Stop`, `StopFailure` (a turn that ended on an API
error, read as `Stop`), `Notification`, `PermissionRequest`, `PreToolUse`,
`PostToolUse` (every tool: no `matcher`) and `MessageDisplay` (since
0.36.0, see "The reply being written"), each one command hook
`stagent hook qwen <event>` with `timeout` 10 (seconds) and no `async`,
so Qwen Code waits for it and the events keep their order. The command is
bash's (`[ -x '<bin>' ] && '<bin>' hook qwen <event> || true`), on Windows
Copilot CLI's PowerShell one with `"shell": "powershell"`. The payloads are
Claude Code's (snake_case `session_id`, `transcript_path`, `cwd`,
`notification_type`, `tool_name`, `tool_input`, `last_assistant_message`)
and are read as they are. Its `PermissionRequest` hook returns at once:
Qwen Code shows its menu only once the hook returned, and runs it only for
a call it asks about. Qwen Code sends `Notification` `idle_prompt`
whenever a reply of its model ends: amid a turn, in the same millisecond
as the `PreToolUse` of each tool call it asks for (either first), and some
50 ms after `Stop`. One counts (the session waits for input, as for
claude) only when no other hook of the session came within 500 ms before
it and none comes within 500 ms after it: after the user turned its menu
down (Esc), for which it sends no other hook. Outside a stagent session it
is not told. `qwen -p` sends `SessionStart`, `UserPromptSubmit` and `Stop`
(`parent_batch` tells it). `stagent integrate --apply --remove qwen`
deletes the extension's directory. Qwen Code runs no hooks with
`disableAllHooks: true` in its settings (`doctor` notes it), with `--bare`
or in its safe mode.

OpenCode (V2, since #1589) loads a plugin of stagent's, `ssh-term-stagent.js`
in its global plugin directory
(`$OPENCODE_CONFIG_DIR/plugins`, else `$XDG_CONFIG_HOME/opencode/plugins`,
else `~/.config/opencode/plugins`, on every OS; OpenCode loads every file
there and reloads them, in running servers too, when one comes or goes, so
no restart is needed and no setting of the user's, `opencode.json`, is
touched). `stagent integrate --apply --remove opencode` deletes the file.
OpenCode 1 plugins have another form; OpenCode 1 is not integrated. The
plugin reads OpenCode's event stream and runs `stagent hook opencode <event>`
for each event below, one after the other in the order of the events, not
waited on by OpenCode — but that a tool runs only after the `UserPromptSubmit`
of the latest prompt ended, or 10 s (the plugin's `execute.before` hook, since
0.41.0; see "Timeline") —, with Claude Code's payload (`hook_event_name`,
`session_id`, `cwd`, …) plus `exec_path`, the OpenCode binary:

| OpenCode event | hook |
|---|---|
| `session.created` (a session's first prompt) | `SessionStart` |
| `session.execution.started` | `UserPromptSubmit` (`prompt`: the text of the user message `session.inbox.enqueued` queued) |
| `permission.asked` | `PermissionRequest` (`tool_name`, `tool_input`: the tool call it asks about, else `{action, resources}`); returns at once, registers the approval |
| `permission.replied` | `PermissionReplied` (`reply`: `once`, `always`, `reject`): closes the session's approvals, wherever the menu was answered; the session works on (a rejection ends the turn with the `StopCancelled` that follows) |
| `form.created` of the question tool (`metadata.kind` `question`) | `PreToolUse` of `tool_name` `question`, its fields as `questions` (`question`, `header`, `multiSelect`, `options[].label`) |
| that form's `form.replied` (or any other end) | `PostToolUse` of `question` |
| `session.execution.succeeded` / `failed` | `Stop` (`last_assistant_message`: the last `session.text.ended`) |
| `session.execution.interrupted` (a permission turned down, on the PC or here, or the turn stopped) | `StopCancelled`, as Grok Build's: idle, the approvals closed, no `turn_complete` |
| `location.shutdown` (the server stops) | `SessionEnd` |

OpenCode runs plugins in its server. The terminal UI started with
`--standalone` runs its own (`opencode serve --stdio`) as its child, with
its environment; the plugin stays silent in a server of any other kind
(the background service, `serve --service`, and `opencode serve`, which
serve several terminals with the environment of whoever started them).
`opencode run` runs a server of the same kind: the hook reads how OpenCode
was started from the server's parent, and drops every event of a run that
is not the terminal UI by the shell wrapper's rule; outside a stagent
session `parent_tty` and `parent_batch` are the terminal UI's. The hook adds
the session's `transcript_path`: stagent's record of the session,
`<root>/<session id>.jsonl`, where root is `.ssh-term/agent/state/opencode`
in stagent's home (`$STAGENT_HOME`, else the user's). OpenCode keeps its
sessions in a database; the plugin also runs the pseudo-event
`Transcript` (`stagent hook opencode Transcript`, never sent to the
daemon) when a step of the conversation was written (`session.step.ended`
/ `failed`, `session.renamed`, the start and end of a turn), at most one
waiting per session. It runs `opencode session export --standalone <id>`
(the payload's `exec_path` when that is an OpenCode binary; a server of its
own, so the background service is never started) and appends to the record
what it lacks: a session record `{"type":"session","id","title","directory",
"created"}` first and again when the title or directory changes, then the
export's messages as they are (`user`, `assistant`, `idle`, `synthetic`),
by `id`, in order, up to the first reply not finished yet (an `assistant`
without `time.completed`). Nothing written is rewritten, so the record is
read like any transcript (`transcript.get`, `transcript.subscribe`,
`conversations.list`): user texts, the assistant's texts (not its
reasoning) and tool calls (`tool` rows named after the tool, summarized by
`state.input`), its questions with their answers (`state.metadata.answers`;
a question that failed closes unanswered), and the error that cut a reply
short (`system`); session records, `idle` and `synthetic` messages are
skipped. Beside the record, `<id>.proc` (`{"pid", "started"}`) names the
terminal UI that last reported the session (`stagent follow`).

Grok Build (since #1590) reads every `*.json` in its hooks directory
(`$GROK_HOME/hooks`, default `~/.grok/hooks`) when it starts (or on
`/hooks` → `r`): stagent writes `ssh-term-stagent.json` there, and
`stagent integrate --apply --remove grok` deletes it; Grok Build's
`config.toml` is not touched. The file has Claude Code's hooks form for
`SessionStart`, `SessionEnd`, `UserPromptSubmit`, `PreToolUse` (every tool),
`PostToolUse` (`matcher` `ask_user_question`), `Notification`, `Stop` and
`StopCancelled`, each one command hook `stagent hook grok <event>` with
`timeout` 10 (seconds; Grok Build waits on its hooks one after another, 5 s
by default, 600 s for `Stop` and `PostToolUse`). The command is bash's
(`[ -x '<bin>' ] && '<bin>' hook grok <event> || true`); on Windows, where
Grok Build runs a command under the shell it finds (pwsh, Windows
PowerShell or Git Bash), it is the binary with `"args": ["hook", "grok",
"<event>"]`, which runs with no shell. The payloads carry Claude Code's
snake_case fields (`hook_event_name`, `session_id`, `transcript_path`,
`cwd`, `prompt`, `notification_type`, `tool_name`, `tool_input`,
`last_assistant_message`) beside Grok Build's camelCase ones and are read
as they are; `transcript_path` is missing only from the `SessionStart` of a
new session (its file is written with the first prompt). The hooks run as
children of the grok process, which tells `parent_batch` (`grok -p` runs
them too). Grok Build:

| Grok Build hook | effect |
|---|---|
| `UserPromptSubmit` | working |
| `PreToolUse` | the tool its permission is checked for next (Grok Build has no `PermissionRequest`); its `ask_user_question` a question |
| `Notification` `permission_prompt` | approval (its menu is up; the hook returns at once), named by the `PreToolUse` before it |
| `Stop` with `reason` `end_turn` | turn complete |
| `Stop` with another `reason` (`shutdown`, sent with `SessionEnd` when it exits) | dropped by `stagent hook grok` |
| `StopCancelled` (a menu turned down or dismissed, a turn interrupted) | idle, the approvals closed, no `turn_complete` |
| `Notification` `idle_prompt` (60 s after a turn settled) / `elicitation_dialog` | waiting for input |
| `SessionEnd` | ended |

Grok Build also runs the hooks of Claude Code's settings
(`~/.claude/settings.json`, `[compat.claude] hooks`, on by default), with
`GROK_HOOK_EVENT` set: `stagent hook claude` drops a call with that
variable, which Grok Build's own hooks report. With a hook set up Grok
Build asks whether to trust a folder (outside `$HOME`) the first time a
session starts there, and runs no hook until it is answered (`y` trusts it,
`n` quits).

Antigravity CLI reads its hooks from the file it shares with the
Antigravity app, `~/.gemini/config/hooks.json` (no environment variable
moves it; also from a workspace's `.agents/hooks.json`, which stagent does
not touch), an object of named groups: stagent adds its group
`ssh-term-stagent` after the others there (Orca's `orca-status`, the
user's own), which stay as they are, creating the file (and its
directories) when there is none; `stagent integrate --apply --remove
antigravity` deletes the group (the file, when stagent created it and
nothing else is left; the pre-stagent content when nothing changed since).
A running Antigravity CLI reads the file again when it changes: no restart
is needed (no note). The group has a handler for `SessionStart`,
`PreInvocation` and `Stop`, and a matcher group for `PreToolUse` (`matcher`
`*`, every tool) and `PostToolUse` (`matcher` `ask_question`), each one
command `stagent hook antigravity <event>` with `timeout` 10 (seconds;
Antigravity CLI waits on its hooks, 30 s by default); it runs no
`PostInvocation`. The command is bash's (`[ -x '<bin>' ] && '<bin>' hook
antigravity <event> || true`); on Windows, where Antigravity CLI runs a
command with `cmd /c`, it is the binary's path with backslashes (cmd takes
`/` for a switch), double-quoted when it holds a space or a character cmd
reads specially (`C:\…\stagent.exe hook antigravity <event>`). Antigravity
CLI reads a JSON object on the hook's stdout: `stagent hook antigravity`
prints `{"decision":"ask"}` for `PreToolUse`, which leaves the call to
Antigravity CLI's own permission rules (an object without a decision, `{}`,
denies the call), and `{}` for every other event, which asks nothing of
it. Its payloads are camelCase (`conversationId`, `transcriptPath`,
`cwd`, `lastUserInput`, `toolCall: {id, name, args}`, `invocationNum`,
`terminationReason`, …); the hook adds Claude Code's fields to them
(`hook_event_name`, `session_id` from `conversationId`, `transcript_path`,
`tool_name` and `tool_input` from `toolCall`, `prompt` from `lastUserInput`
on a turn's first model call) and names the events as the daemon reads
them. The hooks run as children of the agy process, which tells
`parent_batch` (`agy -p` runs them too). Antigravity CLI:

| Antigravity CLI hook | effect |
|---|---|
| `SessionStart` (a new conversation, at its first prompt; not on resume) | the conversation and its transcript |
| `PreInvocation` with `invocationNum` 0 (the first model call of a turn) | `UserPromptSubmit`: working |
| `PreInvocation` with another `invocationNum` | dropped by `stagent hook antigravity` |
| `PreToolUse` | the tool its permission is checked for next; its menu, if it comes, registers the approval when the holder sees it (see `Approval`); its `ask_question` a question |
| `PostToolUse` of `ask_question` | answered (also when skipped with Esc) |
| `Stop` | turn complete |
| `Stop` with `terminationReason` `USER_CANCELED` | `StopCancelled`: idle, the approvals closed, no `turn_complete` |

A menu turned down or dismissed (Esc) and an Esc while it works end the
turn with no hook at all. Antigravity CLI draws a spinner for as long as
it works, so its output never goes quiet amid a turn: a hook-derived
`working` of an Antigravity CLI session ends when its holder reports the
output quiet (`idle` from output activity), and the session is idle. (It
re-enables bracketed paste and modifyOtherKeys, `ESC[?2004h ESC[>4;2m`,
every 2.1 s while it waits, which is no output activity.)

### Children

(since 0.31.0, #2097) An agent may end its turn while children it started
still work: Claude Code's background agents (`Agent` / `Task` with
`run_in_background`), Codex's subagents (`spawn_agent`). Its turn is not
over then. When the turn ends (`Stop`) with children at work, the session
stays `working` (`state_source` `hook`), `Session.children_working`
counts them, and the `turn_complete` notification is held back. When the
last of them is done, the turn ends there: `idle` and `turn_complete`,
once. A turn the agent starts meanwhile (`UserPromptSubmit`: the user's
prompt, or Claude Code's own turn for a child) ends the wait, and its
`Stop` counts the children still at work again. The children go with
the agent's process: when it exits, its
harness leaves (`SessionEnd`) or the agent of a shell session is gone,
none is counted any more, whatever its hooks said.

| Harness | children | done |
|---|---|---|
| Claude Code | the `background_tasks` its `Stop` lists as `running`, of every `type` but `shell` and `monitor` (a background shell may never end, as a dev server; Claude Code itself waits on its agents only); each `Stop` replaces those known | its `SubagentStop` (`agent_id`; one of an id not known, as of Claude Code's internal agents, tells nothing). Claude Code takes a turn of its own for it (`UserPromptSubmit` with `<task-notification>`), which ends as any turn; when none comes within 3 s, the turn ended with that child |
| Codex | its `SubagentStart` (`agent_id`, the subagent's thread; `session_id` the parent's), and the `SubAgentActivity` `started` records of the parent's rollout (`transcript_path`, read only under Codex's transcripts) up to its `Stop`: Codex may send `SubagentStart` after that `Stop` | its `SubagentStop`, a `SubAgentActivity` `completed` record, or at the parent's `Stop` a subagent rollout (`<sessions>/YYYY/MM/DD/rollout-*-<thread>.jsonl`) whose last turn event is `task_complete` or `turn_aborted` (a subagent stopped with `interrupt_agent` sends no `SubagentStop`). Codex takes no turn of its own for it: the turn ends with the last one |

Codex's background terminals send no hook and are not counted; nor are
Claude Code's background shells. omp's extension sends no `Stop` while
its background jobs or subagents keep its run going (`willContinue`), so
its agent works until they are done; Pi's has no background work; the
other harnesses' children are not read. `stagent integrate` installs
Claude Code's `SubagentStop` and Codex's `SubagentStart` and
`SubagentStop` hooks (since 0.31.0); a harness integrated before keeps
ending its turns early until `stagent integrate --apply` runs again and
the agent restarts (`doctor` reports such a harness `outdated`). Outside
stagent sessions nothing is held back.

### The facts of an approval

(since 0.41.0, #2501) `Approval.facts` tells what the tool call an approval
is about runs or changes, and where, in the same form for every harness, for
an app to show beside the options it reads off the agent's screen. They
come from the tool call in the harness's hook (`tool_name`, `tool_input`)
and from the host; the agent's words about the call (its `description`, the
reason it gives) are not in them. A member that could not be told is
omitted, and an app says so; no `facts` at all is an older daemon.

| member | what |
|---|---|
| `cwd` | the directory the call runs in |
| `branch` | the branch checked out there |
| `no_branch` | why there is none: `detached`, or `no_git` (`cwd` is in no git checkout) |
| `command` | the command line, as it is: line breaks, control and bidirectional characters and all. An app makes those visible |
| `command_cut` | how many bytes at the end of `command` were left out (it holds 16 KiB) |
| `files` | the files the call changes, `[{path, real?}]`, at most 50: `path` absolute, as the call names it; `real` where that leads past symlinks, when that is elsewhere |
| `files_cut` | how many more there are |
| `outside` | whether one of the files is outside `cwd`, past symlinks. Omitted when that cannot be told: a dangling link, a directory that may not be read, and always for a command |

A call that neither runs a command nor changes files (an MCP tool, a plan,
a fetch) has `cwd` and the branch only, and so has one whose input Grok
Build cut (`toolInputTruncated`).

**They may hold secrets.** The daemon gives them to connected clients only:
in `approvals.list`, in `watch`'s `approvals[]` and in the live
`approval_requested` event. The event log (`missed[]`, `state/events.log`)
keeps that event without `facts`, and no push or log line has them.

**Which approval is on the screen.** claude shows the prompts of parallel
calls one after the other, and the next one's hook comes before or after
the switch, so neither the order of `approvals[]` nor a prompt watch tells
which approval the options on the screen answer (ADR 0002). The app that
sends the keys does, on the screen it reads right before: the facts belong
to the options only when the whole dialog is on the screen and what it asks
about — the command line, all of it, or the file — is that of one pending
approval of the session (blanks, wrapping and box characters aside). When
none is, when two with different facts are, or when the harness shortened
it on the screen, the app shows the facts as not known; and it sends
nothing when the approval it showed is no longer the one it finds. What
changed on the host since is caught there: the answer names its menu
(`session.input`'s `menu`, see "Session").

What each harness gives (its hook's `tool_input` keys), and where its dialog
shows it:

| Harness | command | files | on the screen |
|---|---|---|---|
| Claude Code | `command` | `file_path`, `notebook_path` | between the dashed rules; the rows under the title. Its plan, MCP and fetch dialogs are not told apart |
| Codex | `command` | the headers of the patch in `command` | from `$ ` to the options. Its patch dialog is not told apart |
| Copilot CLI | `command` of the `PermissionRequest` before the `permission_prompt` | `path` | the inner box; its first row |
| Qwen Code | `command` | `file_path` | the paragraph above the question; `WriteFile Writing to …` |
| OpenCode | `command` | `path` | from `$ ` to the options; `→ Edit …` |
| Grok Build | `command` of the `PreToolUse` before the `permission_prompt` | `file_path` | the `│` and `┆` rows; `Allow Edit to …?` |
| Antigravity CLI | `CommandLine` of the `PreToolUse` before the menu | `Path`, `TargetFile`, … | under `Requesting permission for:`; the row under the title |
| omp, Pi | — (no approvals) | — | — |

### What an agent may do without asking

(since 0.41.0, #2500) `Session.permission` tells how far the session's
agent goes on its own, for an app to mark one that asks nothing.
Nothing in stagent changes it.

- `scope`: `read` (reads; asks before the rest), `write` (also edits files
  in its directory), `all` (anything). Rules of the user's that allow or
  deny single tools, and the few calls a harness asks about in every mode,
  are not told. **Omitted: stagent cannot tell.** An app says so, and
  never takes it for `read` or for safe.
- `source`: what told it. `argv` — the command line the agent was started
  with, read by stagent from the session's command or from the process its
  hooks come from; a mode switched to after the start is not seen.
  `hook` — `permission_mode` of its latest hook that had one.
  `transcript` — the latest `turn_context` of a Codex conversation.
  `harness` — the harness has no permission system. Omitted: nothing told.
- `mode`: what `scope` was read from, in the harness's words
  (`--dangerously-skip-permissions`, `--permission-mode plan`,
  `bypassPermissions`, `sandbox_mode=workspace-write
  approval_policy=never`). With `source` but no `scope` it is a mode whose
  scope cannot be told (`auto`: a model decides). Plain text.
- `started_with`: the flag that started the agent with `all`, when what it
  reported since is less.

What the agent reports counts over how it was started, as it follows the
switches in the terminal. It is the harness's word, not a fact stagent
checked: any command the agent runs can send a hook too (hooks are served
to agents' process trees, ADR 0004), or write the conversation's file, and
its ancestry does not tell it from the harness's own. An app words `hook`
and `transcript` as reported. The harness's next hook puts a false one
right. Hooks of a subagent (`agent_id`) and of an agent the session's agent
runs in its shell are not about the session's agent and change nothing. A
new agent process in a kept shell starts anew.

| Harness | command line | reported |
|---|---|---|
| Claude Code | `--dangerously-skip-permissions`, `--permission-mode` | `permission_mode`: `default`, `dontAsk` → `read`; `acceptEdits` → `write`; `bypassPermissions` → `all`; `auto` not told; `plan` → `all` once `bypassPermissions` was on or is on offer (its plan mode then runs commands without asking), else not told. `SessionStart` and `Notification` have none |
| Codex | `--dangerously-bypass-approvals-and-sandbox` / `--yolo`, `--sandbox` / `-s`, `--full-auto`; not told with `--approve-for-me`, unless it runs without a sandbox | the rollout's `turn_context`: `sandbox_policy` `read-only` → `read`, `workspace-write` → `write`, `danger-full-access` → `all`; `read` with `approval_policy` `untrusted`; not told when a model answers its requests (`approvals_reviewer`). Its hooks' `permission_mode` is `bypassPermissions` for `approval_policy` `never` in any sandbox and is not read |
| omp | `--approval-mode`, `--yolo`, `--auto-approve` | stagent's extension sends `ctx.getApprovalMode()`, settings included, as `permission_mode` (none from an omp without it, or before `stagent integrate --apply` ran again): `always-ask`, `always-ask-cached` → `read`; `write`; `yolo` → `all`. omp's default is `yolo`, so no flag is not `read` |
| Pi | always `all` (`source` `harness`), not told when started with fewer tools (`--tools`, `--no-tools`, …) | — |
| Copilot CLI | `--allow-all` / `--yolo`, `--allow-all-tools` | — |
| Qwen Code | `--yolo` / `-y`, `--approval-mode` | `permission_mode`: `default`, `plan` → `read`; `auto_edit` → `write`; `yolo` → `all`; `auto` not told |
| OpenCode | `--auto` | — |
| Grok Build | `--always-approve` / `--yolo`, `--permission-mode` | `permission_mode`: `default`, `plan` → `read`; `bypassPermissions` → `all`; `auto` not told |
| Antigravity CLI | `--dangerously-skip-permissions` (its settings can be stronger than `--mode`, so that tells nothing) | — |

A delegation's parent is judged apart from this, by its flags alone and as
`read` without one (see "Delegation requests").

### Questions

(since 0.20.0, #1548, #1549) A question tool is a tool through which an
agent asks the user a choice question: claude's `AskUserQuestion`, Codex's
`request_user_input`, omp's `ask`, OpenCode's `question` (since #1589),
Grok Build's `ask_user_question` (since #1590; the tool of the session's
harness when two harnesses name theirs alike), Antigravity CLI's
`ask_question`, Qwen Code's
`ask_user_question` (since
#1587; like claude's, it goes through Qwen Code's permission flow: its
`PermissionRequest` comes when it shows, and the `permission_prompt`
notification after it is about the question). A hook of any harness whose payload
names one as `tool_name` is read the same way:

| hook | effect |
|---|---|
| `PreToolUse` or `PermissionRequest` | the session waits for input (`state` `waiting_input`, `state_source` `hook`) with `question` read from `tool_input` (see `Session`); never an approval: nothing is registered, the hook returns at once |
| `PostToolUse` | answered: the session works again (`working`), `question` goes, its pushes settle |

`tool_input` is read as `{questions: [{id?, question, header?,
multiSelect? (claude), multi? (omp) or is_multi_select? (Antigravity
CLI), options?: [{label} or "label"]}]}`;
questions without text are skipped, and an input with none sets `waiting_input`
without `question`. While the session waits on a question, a
`Notification` hook changes nothing: claude sends one with
`notification_type` `permission_prompt` ("Claude needs your permission")
for AskUserQuestion's dialog. The question also goes when the hook-derived
state does: another state from a hook (`UserPromptSubmit`, `Stop`),
`SessionEnd`, the process exiting — and when its UI leaves the screen.

Output activity does not end a question (it ends other hook-derived states
1 s or more after their hook, those waiting for the user once input came;
see `Session`): while the question is up, output is the
user moving through it — the highlight, claude's tabs and review page, a
multi-select's checks, omp's note box — in the terminal or by keys from
the app. The session's holder watches the screen instead (local IPC only,
since 0.20.0): while a question is in force the daemon sends it
`holder.question_watch {id, gen, on: true, harness}` (one `gen` for as
long as that question is in force: claude's `PermissionRequest` after its
`PreToolUse` starts none; `harness` the harness whose question tool asked
it), and `on: false` once the question went (again to a holder that
re-registers). The holder takes the question UI on the screen during the
watch — claude's numbered options with one under the cursor and a key hint
below (as for "Approval"; with previews, what is typed into the notes
field beside them, however many lines, does not hide the hint); Codex's
`request_user_input` UI, its `Question <n>/<m>` header with its key hint
(`… enter to submit answer` or `… enter to submit all`) at the bottom of
the screen, the notes field Tab opens included; omp's dialog box at the
bottom of the screen (`╭─ Ask`, the `Note for …` and `Custom answer: …`
boxes its options open) — and once none has been on the screen for 400 ms
(answered, or cancelled with Esc, for which claude and Codex send no hook)
sends `holder.question_gone {id, gen}`, once per `gen`. The question of
that watch then goes with its `waiting_input`, its pushes settle, and the
holder's terminal/activity state shows again; a report of an older watch
changes nothing. A holder that never saw the UI (a resize forgets it until
it is seen again at the new size) and one started before 0.20.0 (it
ignores the notification) report nothing: the question then goes with the
next hook only.

Entering `waiting_input` with a question, from any other state (the agent
may ask within `debounce_ms` of the prompt, so the `working` in between is
never recorded), raises the
`waiting_input` notification with `question: true` and as `body` the first
question on one line (at most 200 bytes), followed by the number of
questions when there are several (`notify.lang`: en `<q> (2 questions)`,
ja `<q>（全 2 問）`, ko `<q> (질문 2개)`, zh `<q>（共 2 个问题）`). Entering it
without one raises the plain `waiting_input` notification from `working`
only. Outside a
stagent session it is raised (in-app) once, by the hook that comes when
the question shows: claude's and Qwen Code's `PermissionRequest`, Codex's,
omp's, OpenCode's, Grok Build's and Antigravity CLI's `PreToolUse`.

claude's hooks register `PreToolUse` and `PostToolUse` with `matcher`
`AskUserQuestion` (a group of their own), so no other tool runs them.
Claude Code runs AskUserQuestion through its permission flow
(`checkPermissions` asks; its dialog is a permission dialog), so the
`PermissionRequest` hook fires for it too, followed by the
`permission_prompt` notification. Measured on 2.1.325: `PreToolUse`
(`tool_input.questions`, `tool_use_id`), `PermissionRequest` some 30 ms
later (the same `tool_input`, no `tool_use_id`), the `Notification`
(`permission_prompt`, "Claude needs your permission") some 6 s after it,
`PostToolUse` (`tool_response` = AskUserQuestion's output) when the
answers are submitted, then `Stop`; Esc sends no hook at all (no
`PostToolUse`, `PostToolUseFailure`, `PermissionDenied` or `Stop`). A
Claude Code that sends no question hook keeps the plain `Notification`
handling.

Codex's hooks (`~/.codex/hooks.json`) register `PreToolUse` and
`PostToolUse` with `matcher` `request_user_input` the same way. Codex
(0.160.1, measured in Plan mode) runs `PreToolUse` for a
`request_user_input` call with the call's arguments as `tool_input`
(`{questions: [{id, header, question, options: [{label, description}]}]}`)
and its `tool_use_id` before it shows the question, and `PostToolUse` once
it is answered, with the answers as `tool_response` (`{"answers": {<id>:
{"answers": [<label>, "user_note: <notes>"]}}}`, a string). Esc at the
question interrupts the turn and sends neither `PostToolUse` nor `Stop`:
the question goes when its UI leaves the screen (the holder's question
watch). A call Codex refuses after `PreToolUse` (the tool is unavailable
in the current collaboration mode) sends no `PostToolUse` and shows no
question: the question stays until the next hook-derived state (the turn's
`Stop`). Codex shows the new hooks for review on its next start, as with
any change to `hooks.json`. Codex's `request_user_input_async` asks
without waiting (the turn goes on) and is not a question tool.

omp's extension sends `PreToolUse` / `PostToolUse` for its `ask` tool
(see "Harness hooks"); `ask`'s input is `{questions: [{id, question,
header?, options: [{label, description?}], multi?, recommended?}]}`, and
its `tool_result` comes when the question is answered, cancelled or timed
out.

Each harness's question tool is named once, in the harness registry
(`QuestionTool` of `internal/harness`); the daemon's reading of these
hooks, the hook matchers `stagent integrate` writes, the tool name in the
generated omp extension and the transcript readers' question rows all
take it from there. Another harness gets its questions read by naming its
tool there and sending these hooks with the same fields — plus, where it
differs, the hook that comes when its question shows (the daemon's
per-harness handling, `PreToolUse` by default), its transcript's question
and answer rows (its reader) and its question UI when it is no menu of
its own (the holder's menu style for the harness).

### Agents without a stagent session

Outside a stagent session (`STAGENT_SESSION_ID` unset) `stagent hook` also
tells the daemon how the agent was started (`hook.event` params, local IPC
only):

| param | value |
|---|---|
| `shell_wrapper` | `STAGENT_SHELL_WRAPPER` is set: the shell has the wrapper's rc block |
| `entrypoint` | `CLAUDE_CODE_ENTRYPOINT` (Claude Code: `cli`, `sdk-cli`, `sdk-ts`, `claude-vscode`, …) |
| `parent_tty` | the harness — the hook's nearest ancestor that is not a shell (the installed Codex command keeps `sh -c` in between) — reads a terminal: its stdin (`/proc/<pid>/fd/0`) on Linux, its controlling terminal (as `ps -o tty=`) on macOS; absent when unknown (Windows) |
| `parent_batch` | the harness's command line asks for a non-interactive run by the shell wrapper's rule (`claude -p` / `--print`; `codex exec` / `e` as the first argument; `omp -p` / `--print` or `--mode` other than `text`; the same for pi, plus `--no-session` and its subcommands, whose command line is the payload's `argv`: its process title hides it; `copilot -p` / `--prompt` / `--prompt=…` / `--acp` or one of its subcommands; `qwen` by the shell wrapper's rule, read from the arguments after node and its script; `opencode` by that rule from the command line of its server's parent, the terminal UI; `grok` by the shell wrapper's rule from its own command line; `agy` the same) |
| `ssh` | `SSH_CONNECTION` is set |
| `terminal_ancestor` | (Windows; absent elsewhere or when unknown) a shell — `powershell`, `pwsh`, `cmd`, `bash` or `sh` — runs above the harness, the hook's nearest ancestor that is not one of them (Claude Code runs hooks through Git Bash) |
| `originator`, `subagent` | (codex) `originator` and whether `source` is a `subagent` thread, from the `session_meta` line that starts the conversation's rollout file: the payload's `transcript_path`, else `$CODEX_HOME/sessions/*/*/*/rollout-*-<thread-id>.jsonl` for the notify program. Seen (Codex 0.160): `codex-tui` (the terminal UI), `codex_exec` (`codex exec`), `Codex Desktop` (the desktop app) |

`parent_batch` covers what the terminal cannot tell: `codex exec` or `omp
-p` typed in a terminal read it like an interactive start.

A hook the daemon finds no session for is recorded per conversation (the
payload's `session_id`; none without it) as an `UnwrappedLaunch`, in memory
only, and the watchers get `unwrapped.updated`:

| hook | `reason` |
|---|---|
| codex `subagent`, or an `originator` other than `codex-tui` / `codex_cli_rs` (terminal UI) and `Codex Desktop` / `codex_vscode` | not recorded (non-interactive: `codex exec`, the SDK, another conversation's thread) |
| codex `originator` `Codex Desktop` / `codex_vscode` | `ide` |
| Claude Code `entrypoint` `sdk-*` | not recorded (non-interactive) |
| Claude Code `entrypoint` other than `cli` | `ide` |
| codex / omp / pi / copilot / qwen / opencode / grok / antigravity (and Claude Code without `entrypoint`) with `parent_tty` false or `parent_batch` | not recorded (non-interactive) |
| otherwise, on Windows with `ssh` | `ssh` |
| otherwise, `shell_wrapper` set | `bypassed` |
| otherwise, on Windows with `terminal_ancestor` false | `no_terminal` |
| otherwise | `old_terminal` |

Windows never knows the terminal (`parent_tty` is absent), so every other
launch counts; `ssh` and `terminal_ancestor` take its place there. A codex
without `originator` (an older Codex, an unreadable rollout file) is
judged like before.

Every hook of a recorded conversation updates `last_activity_at` (watchers
get it at most once a minute unless something else changed). The record
goes away at the conversation's `SessionEnd` (Claude Code, Copilot CLI,
Qwen Code, OpenCode, Grok Build — not when its terminal is closed;
omp's and Pi's `session_shutdown`), 12 hours after its last hook (Codex
and Antigravity CLI send no end), when
a stagent session carries the conversation, and with the daemon; nothing is
written to disk. Recording changes nothing else about the hook.
