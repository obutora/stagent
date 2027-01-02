# stagent

stagent keeps terminal programs running on your machine after the terminal
is gone. Start a shell, a build or a coding agent (Claude Code, Codex and
others) under it, close the window or lose the SSH connection, and pick the
same screen up again from another terminal.

It is one Go binary for Linux, macOS and Windows, runs as your own user
without root, and is open source under the [MIT license](LICENSE). It works
on its own: `stagent run`, `stagent ls` and `stagent attach` need no app and
no account (`attach` is not available on Windows).

It is also the server side of [SSH Term](https://sshterm.iru-yo.com/app), an
SSH client for phones and desktops, which installs it on your hosts for its
kept sessions, chat view and agent features. **The SSH Term apps themselves
are not open source, and their code is not here.** This repository holds all
of stagent: its source, its release binaries and the
[protocol](PROTOCOL.md) it speaks with the apps. So you can read what an app
puts on your host, and [check that a release was built from this
source](#building-and-verifying-a-release).

## Try it in a terminal

On Linux or macOS. Download the latest release, check it against its
`SHA256SUMS` and put it where the SSH Term apps would (skip this when an app
already installed it):

```sh
cd "$(mktemp -d)"
asset=stagent-$(uname -s | tr A-Z a-z)-$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
curl -fsSLO "https://github.com/obutora/stagent/releases/latest/download/$asset"
curl -fsSLO "https://github.com/obutora/stagent/releases/latest/download/SHA256SUMS"
grep " $asset\$" SHA256SUMS | { shasum -a 256 -c 2>/dev/null || sha256sum -c; } &&
  mkdir -p ~/.ssh-term/agent/bin && install -m 755 "$asset" ~/.ssh-term/agent/bin/stagent
cd
```

Run something that takes a while. This prints the time every second; `claude`,
`codex`, `vim` or your shell work the same way:

```sh
export PATH="$HOME/.ssh-term/agent/bin:$PATH"
stagent run --handoff -- sh -c 'while sleep 1; do date; done'
```

Now close that terminal window, or drop the SSH connection. In a new
terminal, list what is still running and go back to it:

```sh
export PATH="$HOME/.ssh-term/agent/bin:$PATH"
stagent ls
stagent attach --last
```

The clock never stopped. Ctrl-] detaches and leaves it running. To end it,
attach again and press Ctrl-C:

```sh
stagent attach --last
```

To remove stagent and everything it stored:

```sh
stagent uninstall --level purge
```

## What it does on your host

This is about all of stagent. The chat view's `stagent follow` does much
less; [its section](#chat-view-stagent-follow) has its own, stricter list.

**Files.** Apart from the records in your git repositories (below),
everything stagent keeps is under `~/.ssh-term/agent/`: the
binary, `config.json`, logs, and `state/` with the sessions' recent output
(8 MiB per session by default), notes of sessions and events, and what the
features below store. Sockets are in `~/.ssh-term/agent/run/`, on Linux in
`/tmp/stagent-<uid>/` (or below `$TMPDIR`). With a home directory on a
network file system the sessions' output goes to `/var/tmp/stagent-<uid>/`.
Files you send from an app land in `~/.ssh-term/uploads/`. Tasks and relays
make git worktrees, branches and clones where you tell them to.

**Records in your git repositories** (0.41.0 and later). When a turn of an
agent starts in a git work tree, stagent records the files as a commit under
`refs/stagent/` in that repository, so that an app can put them back; before
it puts them back it records what is there, and it moves the files it
replaces through `<git dir>/stagent/`. Untracked files are in the records,
including a file with secrets you have not ignored; ignored files are not,
except those a restore is about to write over. An ordinary `git push` does
not send these refs, but `git push --mirror` does. The daemon deletes them
with the session's output, or after `retention.scrollback_days`.

**Processes.** `stagent run` stays for as long as its program does, one
process per session. The first one also starts `stagent daemon`, the session
list, which keeps running in the background after the sessions ended, until
`stagent uninstall --level stop` or a reboot. Neither starts at login unless
you ask for the login service (`stagent integrate --apply --service`). An
app adds `stagent bridge` over SSH while it is connected, and the hooks
described below run `stagent hook` for a moment at each event of an agent.

**What it reads.** While it runs, the daemon reads the conversation files of
the coding agents on the host, to count tokens (see [Usage and limit
windows](#usage-and-limit-windows)) and to show the conversations in an app.
It reads your sessions' process trees while an app is connected or an agent
runs in a kept shell.

**Settings of other programs.** `run`, `ls`, `attach` and the daemon change
none. `stagent integrate` does, and only with `--apply`; without it, it
prints the exact diff. An app runs it when you set a host up for agents.
Depending on what you choose it edits:

- the agents' hooks and extensions: `~/.claude/settings.json`,
  `~/.claude.json`, `~/.codex/hooks.json`, `~/.codex/config.toml`,
  `~/.gemini/config/hooks.json`, and a file of its own for omp, Pi, Copilot
  CLI, Qwen Code, OpenCode and Grok Build
- the shell's startup files, for the wrapper: `~/.bashrc`,
  `~/.bash_profile`, `.zshrc`, `~/.config/fish/conf.d/`, the PowerShell
  profiles
- system settings: the login service (a systemd user unit, a LaunchAgent or
  a scheduled task), lingering on Linux, Terminal.app's close confirmation
  on macOS, the PowerShell execution policy on Windows, `.wslconfig` in WSL

It backs a file up before its first edit and records each change, so that it
can be undone. Of these files, `stagent install`, which the apps run after an
update, touches only the shell's, and only where the wrapper already is.

**Network.** stagent has no telemetry, no update check and no account, and
it opens no network port: apps reach it through SSH, everything else through
sockets only your user can open. It connects to

- `ntfy.sh` or your own ntfy server, a webhook, Discord, Slack or Telegram:
  only the push destinations you set up. They receive the notification: its
  title and text, and a link with the random ids of the host and the session
- `api.anthropic.com` and `chatgpt.com`, for your limit windows: only when
  you turn the private API on (see [Usage and limit
  windows](#usage-and-limit-windows))
- the host itself (loopback), while an app is connected: the ports programs
  in your sessions listen on, to tell which serve a page, and the browser or
  emulator you open as a host screen

It also runs programs that use the network with their own logins: `git` and
`gh` for tasks, worktrees, relays and the GitHub screen; the coding agents
you start, resume or schedule; and, when they are installed and an app is in
front, `omp usage` and `agy -p /usage`.

### Removing it

End your sessions first: `uninstall` does not stop them, and after `purge`
a program still running can no longer be reached. With `--unless-running`
(0.41.0 and later) `purge` changes nothing while an agent or a kept shell
runs, and lists them instead. The levels are cumulative:

| `stagent uninstall --level …` | what it does |
|---|---|
| `stop` | stops the daemon and the login service; the next `stagent run` or app starts the daemon again |
| `unhook` | also removes the login service and takes stagent's entries out of the agents', the shell's and Terminal.app's settings; a file nobody changed since is restored from its backup |
| `purge` | also undoes the `.wslconfig` edit and deletes `~/.ssh-term/agent/`, the sockets, the backups and the records of turns in your repositories |

`purge` prints what it did as JSON; `"remaining": []` means that, apart from
what this paragraph and the next name, nothing of stagent is left. It keeps
`~/.ssh-term/uploads/` unless you add `--uploads`,
and lingering unless you add `--linger`. Worktrees, branches and clones made
for tasks and relays stay, and so does a PowerShell execution policy it set.

From your git repositories `purge` deletes the records of the turns
(`refs/stagent/`); the data itself goes when git next collects garbage. What it cannot delete is in
`remaining` with the command that does. So are files that an unfinished
restore moved aside, which may be the only copies: they are never deleted.

In the app the same as `uninstall` is **Settings → Leave SSH Term**, which shows what stays
and what goes on each host and never purges one with something running.

## Chat view (`stagent follow`)

SSH Term's **chat view** shows the conversation of the coding agent (Claude
Code, Codex, Oh My Pi, Pi, Copilot CLI, Qwen Code, OpenCode, Grok Build, Antigravity CLI) running in a terminal tab, also when it runs inside
tmux, zellij, screen or herdr. For that the app runs `stagent follow` over an
SSH exec channel on the terminal's own connection. It:

- finds the tab's shell through the per-connection SSH server process, or
  among the user's terminal sessions below tailscaled (Tailscale SSH), or
  by the shell's `SSH_CONNECTION`, and the pane a multiplexer client in it
  shows,
- finds the agent process in that shell or pane and the conversation file it
  writes (`~/.claude`, `~/.codex`, `~/.omp`, `~/.pi`, `~/.copilot`,
  `~/.qwen`; for OpenCode, which keeps its sessions in a database, the
  record stagent keeps of each session under `~/.ssh-term/agent/state/opencode`,
  read from `opencode session export`; `~/.grok/sessions` for Grok Build;
  `~/.gemini/antigravity-cli/brain` for Antigravity CLI),
- streams new messages of that file as JSON lines until the app closes the
  channel.

`stagent follow` only reads the process list, on macOS the login records
(`/var/run/utmpx`), and those conversation files, and asks the
multiplexer which pane its client shows (`tmux list-clients`, …, run as the
client's own binary). It only considers processes of the user it runs as:
another user's processes are never taken for the tab, an agent or a
multiplexer, so it never runs their binaries or passes on their
environment. On Linux the owner is the uid the kernel reports in `/proc`,
for stagent itself too, so under proot's fake root (`proot -0`) every
process of the guest counts as the user's. `stagent follow` opens no network
port, starts no background process and changes no configuration; it needs
neither the daemon nor `stagent integrate`. Input typed in the chat
view goes to the terminal itself, not through stagent. The wire format and
these rules are documented in [PROTOCOL.md](PROTOCOL.md) ("stagent follow").

## Persistent terminal sessions

When the app's persistent sessions are enabled, a terminal tab can run its
shell inside stagent instead of directly on the SSH connection, so the shell
(and whatever runs in it) survives a dropped connection, a sleeping phone or
closing the app — without tmux. On the server this runs:

- `stagent bridge`, started by the app over an SSH exec channel; it ends
  with the connection.
- one `stagent run --detached` process per session (the *holder*): it owns
  the session's pseudo terminal, keeps an emulated copy of the screen and
  the session's recent output on disk
  (`~/.ssh-term/agent/state/sessions/<id>/`, 8 MiB per session by default),
  and serves the app over a socket only your user can open. It runs your
  login shell (`$SHELL -l`) and exits when the shell exits.
- `stagent daemon`, the session list, started on demand. While a coding
  agent started inside a shell session runs, it reads that session's
  process tree every 2 s to notice when the agent quits, so the list shows
  the session as a plain shell again.
  While an app is connected it also reads the sessions' process trees
  every 3 s for the TCP ports they listen on (on macOS with `lsof`), so
  the app can offer to open a dev server started in a session; the app
  forwards the port over its own SSH connection, and stagent opens no
  port itself.

When the app reconnects it re-attaches the tab and receives only the output
it missed (or a redraw of the screen when that is not possible). Sessions
can be listed, re-opened and ended from the app, and from any terminal on
the server:

- `stagent ls [--json]` lists the sessions with their state, last
  activity and when someone last typed in a passthrough session's own
  terminal.
- `stagent attach [ID | --last] [--detach-key ctrl-]]` attaches your
  terminal to a session; Ctrl-] detaches (press it twice to send it).
- `stagent open URL` opens a page in the browser of the machine the app
  runs on (a `localhost` URL through a port the app forwards). Shells the
  app keeps on the host have it as their `BROWSER` unless you set one, or
  turn on `disable_shell_browser` in `config.json`.
- `stagent run --handoff -- <command>` runs a command in your terminal as a
  session that survives that terminal: when the terminal closes, the
  session continues detached and the app can pick it up. Before the
  command starts, `stagent run` tells you in one line how many agent
  sessions are held on the host (see `stagent ls`), if any.
- A program running in a session can say what it is doing with the
  Program Status Protocol (OSC 7501): working, waiting for an approval or
  an answer, done or failed, with a one-line message and progress. Such a
  session is listed among the host's agents in the app, waiting for
  approval when the program says so, and a done or failed program sends
  a notification. From a shell script, `stagent status <state> [message]`
  writes the report (flags go before the state; see PROTOCOL.md "Program
  status"):

  ```sh
  stagent status --kind permission blocked "本番へデプロイしますか？"
  read -r answer
  stagent status working "デプロイしています"
  ./deploy.sh && stagent status done "デプロイしました" || stagent status error "デプロイが失敗しました"
  ```
- Shell wrappers installed with `stagent integrate --shell-wrapper` make
  `claude`, `codex`, `omp`, `pi`, `copilot`, `qwen`, `opencode`, `grok` and `agy` typed in an
  interactive terminal run as `stagent run --handoff=auto -- …`, so they
  survive the terminal by default. Non-interactive runs (`claude -p`,
  `codex exec`, `omp -p`, `omp --mode json`, `qwen -p`, `qwen "a prompt"`
  without `-i`, `opencode run` and OpenCode's other commands, `grok -p`
  and Grok Build's commands but `dashboard`, `agy -p` and Antigravity
  CLI's commands) are left alone. OpenCode 2 is started with `--standalone`, a server of its own,
  so its plugin reports to this session. To have the agent end with the
  terminal instead, set `STAGENT_HANDOFF=0` in that shell, or turn on
  `disable_handoff` in `config.json` (what the app's switch sets);
  `STAGENT_HANDOFF=1` overrides the config.
  The wrappers also mark the prompts of bash, zsh and fish 3 with OSC 133
  (fish 4 does it itself; a shell whose prompt or terminal integration
  marks them already is left alone): the app jumps between prompts and
  copies one command's output, and a command that ran a minute or longer
  (`notify.command_after_s`) notifies its end — `sleep 70; false` arrives
  as "Stopped with an error".
- An app that starts the agent in a shell reading its profile goes
  through the wrapper too (Orca runs it in such a PowerShell on Windows).
  `stagent integrate` puts Codex's hooks into `~/.codex`: a codex started
  with its own `CODEX_HOME`, as Orca's is, runs none of them. Started
  through the wrapper it is listed without what the hooks report
  (waiting for approval); otherwise it is neither listed nor counted
  among the agents the list cannot show.

Coding agents cannot drive the sessions. On Linux and macOS a holder
refuses every connection from a process that a coding agent (any harness
of the registry, `internal/harness`) started (stagent walks the connecting
process's parents), and the daemon refuses
them `config.set`, `presence.set`, `notify.test` and `daemon.shutdown`;
hooks and the statusLine relay still report, and the session list can
still be read (the relay's `usage.report` is taken only for a Claude
configuration directory `integrate --statusline` put it in, within
bounds, so an agent can at most send false limit windows for that one
account). An agent whose
sandboxed commands run without asking could otherwise type into its own
session — answering its own approval menus — or into another session,
outside its sandbox.
So `stagent attach` run by an agent fails with that reason, and
`stagent install` / `stagent integrate` run by an agent cannot replace the
daemon: run them in your own terminal. A connection whose process has
already exited, or whose parents cannot be followed, is refused as well.
The check follows parents: a process that leaves them (a double fork,
such as `setsid -f`, reparents it to init or launchd) escapes that walk.
That holds an agent sandboxed in its own PID namespace (bubblewrap, as
Claude Code's Linux sandbox uses), not an agent without a sandbox, which
can do whatever you can anyway. On macOS, where the sandbox (Seatbelt)
has no PID namespace, stagent also refuses any process inside a sandbox,
wherever its parents lead; so `stagent` run from a terminal app that is
itself sandboxed is refused too. Locations set with `STAGENT_HOME`
(tests, development) are not checked, nor is Windows, where a process
keeps the pid of a parent that exited, so its parents cannot be told.

Another user cannot stand in for your daemon or sessions. Every stagent command checks
that the socket or named pipe it connects to belongs to you (on Windows,
one owned by `BUILTIN\Administrators` — your daemon started elevated —
counts as yours) and never talks to another user's. If another user
created `/tmp/stagent-<uid>`, a socket or `\\.\pipe\stagent-<SID>`
first, kept shells and agent sessions cannot work on that host until they
or an administrator remove it: the app shows the location and its owner,
`stagent doctor` reports them under `blocked`, and commands fail with an
error naming them. Plain SSH terminals keep working.

Sessions also survive logging out. On Linux their sockets live in
`/tmp/stagent-<uid>` (mode 0700), not in `$XDG_RUNTIME_DIR`, which is
removed at logout. On systems where logind kills a user's processes at
logout (`KillUserProcesses=yes`), or where lingering is on, `stagent run`
and `stagent daemon` first move themselves into a new scope of your
systemd user manager (the D-Bus call `systemd-run --user --scope` makes),
so they and the agent leave the login session. That scope still ends with
your last logout unless lingering is enabled (`loginctl enable-linger`,
or `stagent integrate --linger`), and so do agents started from a
terminal of a graphical (GNOME etc.) session. `stagent doctor` reports
whether lingering is needed under `persistence.linger_needed`.

On macOS, sessions started from a terminal survive logging out of the GUI
as they are, but the GUI session's Mach bootstrap port they inherit stops
working then, and the tools an agent starts afterwards (`curl`, `git`,
MCP servers) could no longer resolve host names. So `stagent run` and
`stagent daemon` first switch to your per-user bootstrap port, as tmux
does; the keychain stays usable while you are logged in. If that fails
they start anyway and `stagent doctor` says why
(`shell_wrapper.last_run_bootstrap_error`, `daemon.bootstrap_error`).
The login keychain is unlocked only inside the GUI login session, not in
SSH sessions, so while you are logged in to the GUI the app's sessions
start through a one-off launchd job in that session (`gui/<uid>`), and
claude uses the login it has there. Without a GUI login they start from
the SSH session and claude asks you to `/login`; that login is kept in
`~/.claude/.credentials.json`.
`stagent integrate --terminal` keeps Terminal.app from asking before it
closes a window running an agent, or at logout (`stagent` in each
profile's `noWarnProcesses`; removing it takes out only that entry).

Schedules (定期実行) start their runs the same way, so while nobody is
logged in to a Mac's desktop, a claude schedule there fails asking for
`/login` unless `~/.claude/.credentials.json` is there: start claude once
over SSH (outside the GUI) and `/login` in it. The run's record says it
started outside the GUI login session and could not log in (`outside_gui`,
`auth_failed`), and creating a claude schedule on a Mac without that file
warns of it (`claude_gui_login`). claude also logs in without the
keychain from two environment variables, which the app does not suggest:
`CLAUDE_CODE_OAUTH_TOKEN` (the one-year token of `claude setup-token`)
makes model requests only — no Remote Control, no claude.ai connectors —
and once it is in your login shell's environment, which every session
stagent starts inherits, your interactive sessions lose Remote Control
too; `ANTHROPIC_API_KEY` is billed per token to the API key's account,
not to your subscription. The warning looks at the file only, so it
stays when you use one of them.

On Windows the wrapper goes into the profiles of Windows PowerShell 5.1
and PowerShell 7 (cmd has none), and wraps only in a console of the
desktop: an SSH session is not interactive for PowerShell, and an agent
started there ends with the connection (start it in a kept shell
instead). PowerShell runs the profile only under an execution policy
other than `Restricted` / `AllSigned`; `stagent doctor` reports each
one's policy (`powershell[]`) and `stagent integrate --execution-policy`
sets `RemoteSigned` for your user where needed. Processes started over
SSH, kept shells included, run with Windows' RedirectionGuard
(`redirection_guard` in `doctor`): tools reached through a junction you
created, such as scoop's shims, do not start there.

In WSL, logging out is not what ends sessions: WSL shuts a distribution
down some 15–40 s after the last Windows terminal tab or SSH connection
using it closes (processes inside WSL do not keep it running), and the
sessions end with it. `stagent integrate --wsl-keep-running` sets
`[general] instanceIdleTimeout=-1` in your Windows `.wslconfig`, which
applies to all your distributions once WSL restarts (`stagent
wsl-shutdown`, or restarting the PC); WSL, Windows restarts and signing
out of Windows still end them. `stagent doctor` reports it under
`persistence.wsl`; lingering is never needed in WSL.

A restart of the host ends every session. On Linux and macOS the daemon
keeps a note of the coding agent running in each session (harness,
conversation, directory, title, nickname, task; `~/.ssh-term/agent/state/agents.json`,
mode 0600) together with the boot it was written in. When it starts after
a reboot, those agents are listed in the app as stopped agents (止まった
agent), and so is an agent whose session vanished otherwise — its holder
killed, listed at once or when the daemon next starts — but not one that
ended on its own. Nothing restarts by itself — an agent costs API usage — but from
the app each one can be resumed: a new kept shell opens in the same
directory, tied to the same task, running the harness's resume command
(`claude --resume <id>`, `codex resume <id>`, `copilot --resume=<id>`,
`omp --resume <id>`, `pi --session <id>`, `qwen --resume <id>`,
`opencode --standalone --session <id>`, `grok --resume <id>`,
`agy --conversation <id>`), and your
login shell when the
agent exits; it keeps the stopped agent's nickname. A stopped agent stays
listed until it is resumed, removed, continued some other way, or for 7
days. Coding agents cannot resume or remove them.

Kept shells come back too (Linux and macOS). The daemon keeps a note of
each one with the agents: its login shell, the directory you were last in,
its nickname and task, and the program that ran in it. After a reboot each
is listed in the app as a stopped shell (止まったシェル) and can be
restored: a new kept shell opens in that directory with the same nickname.
A shell you closed in the app is not kept. A program comes back with the
shell only when you trust it, and never twice for the same note:

- A program can report how to bring itself back with the Program Resume
  Protocol ([OSC 7577](https://www.superlogical.com/rex/docs/build/program-resume)):
  stagent gives each kept shell a fresh `OSC7577_TOKEN`. A report counts
  only from a process of that shell, as you, on its terminal.
- A resume rule in `~/.ssh-term/agent/config.json` (`resume.trust`) says
  which commands to trust, in which directories, and what to do with each
  flag (keep, drop, refuse). Built in: `claude --resume <uuid>` (it drops
  `--dangerously-skip-permissions`, so the session comes back with its
  permission checks) and `pi --session <uuid>`.
- A program that never reports, such as `ssh` or `htop`, comes back by a
  `detect` rule that matches its command line.

```json
{
  "resume": {
    "auto": false,
    "trust": {
      "nvim": {"command": ["nvim", "-S", {"under": "~/.local/state/nvim/sessions"}]},
      "ssh": {"command": ["ssh", {"match": "any"}], "flags": {"-A": "keep", "-p": {"action": "keep", "values": 1}}, "detect": true},
      "claude": {"dir": "~/code"}
    }
  }
}
```

Neovim reports nothing by itself; a `SessionWritePost` autocommand that
sends `nvim -S <session file>` does it, as in Rex's
[example](https://www.superlogical.com/rex/docs/customize/resume-rules#example-neovim-sessions).
The list in the app tells why a program is not trusted (`no_rule`,
`dir_not_allowed`, `flag_not_listed`, …). `resume.auto: true` restores the
stopped shells by itself when the daemon starts after a reboot; by default
you restore them from the app. Stopped agents are never resumed by
themselves. See PROTOCOL.md, "Stopped shells".

A nickname (呼び名) you give an agent or a kept shell in the app is kept by
the daemon (`~/.ssh-term/agent/state/nicknames.json`, mode 0600) and shown
on every app connected to the host, and in place of the session's name in
push notifications. It outlives restarts of the daemon, stagent updates
included, and goes when the session ends. Coding agents cannot set it.

## Questions from scripts (`stagent ask`)

On Linux and macOS a script can ask the phone a choice question and get
the choice picked on its standard output:

```sh
if [ "$(stagent ask '本番に deploy する？' --choice yes --choice no)" = yes ]; then
  ./deploy.sh
fi
```

The question goes to the daemon over your user's socket and from there to
the app over `stagent bridge`, inside SSH; it never goes into the
terminal's output, the event log or a push — a push says only that a
question came, with a link the app opens it from. The answer is one of
the `--choice` values (2 to 6 of at most 40 characters; the question at
most 500, no control characters), or none. Exit status: 0 a choice
(printed), 1 closed without one, 2 timed out (`--timeout`, default 600
seconds), 3 no phone can answer (no app has the host open in the
foreground and questions are not pushed), 4 refused (a coding agent's process, past the
limits, questions from this host turned off in the app, an unsafe run
directory), 5 failed. Coding agents are refused as for the sessions
above; one that escapes the parent walk can still only offer choices of
its own, so a question gives it nothing it could not do without asking.
See PROTOCOL.md ("Host questions").

## Usage and limit windows

With the agent features on, the app shows the tokens the coding agents
spent on the host (使用量) and the limit windows of their subscriptions
(上限の枠: Claude's, Codex's and Antigravity's 5 hours and week). For that:

- `stagent daemon` reads, every 10 s and when the app asks, what is new in
  the conversation files of claude (`$CLAUDE_CONFIG_DIR` or `~/.claude`,
  `projects/`, sub-agents included), codex (`$CODEX_HOME` or `~/.codex`,
  `sessions/`), omp, pi and Qwen Code (`$QWEN_RUNTIME_DIR`, `$QWEN_HOME` or
  `~/.qwen`, `projects/*/chats/`), Grok Build (`$GROK_HOME` or `~/.grok`,
  `sessions/*/*/updates.jsonl`, by turn), Antigravity CLI
  (`~/.gemini/antigravity-cli`, `brain/*/.system_generated/logs/transcript_full.jsonl`,
  by reply of the model) and stagent's records of OpenCode's
  sessions — only the token counts, models, times and
  working directories, and the `rate_limits` Codex writes in its rollouts.
  It keeps what it counted in `~/.ssh-term/agent/state/usage-index.json`,
  the last value of each limit window in `state/usage-limits.json` and
  what it notified of them (80%, 100%, reset) in
  `state/usage-alerts.json`. Deleting them only costs a rescan.
- `usage.get` also returns how many conversations spent tokens each day,
  and with `daily: true` one row per day and harness instead of the
  detailed rows, for the app's records (レコード) over all time.
- `stagent integrate --statusline` (offered by the app's host setup) sets
  the `statusLine` of Claude Code's `settings.json` (`~/.claude`, and
  `$CLAUDE_CONFIG_DIR` when set) to `stagent statusline claude`, keeping
  the statusLine you had in the manifest. `unhook` / `uninstall` put
  yours back as it was, and a statusLine you set afterwards is never
  overwritten (`stagent doctor` reports it under `statusline`).
- `stagent statusline claude` is that command: it runs your own
  statusLine with the same input and returns its output and exit code,
  and sends the input's `rate_limits` to the daemon at most every 15 s
  per session (a mark file in `state/statusline/`), spending at most
  100 ms connecting and never starting a daemon.
- The private API (非公開 API) is off by default. Only when you turn it on
  for claude or codex on the app's usage screen (`usage.private_api` in
  `config.json`), the daemon reads that harness's login token —
  `.credentials.json` in Claude's configuration directory, or on macOS
  its Keychain item through `/usr/bin/security find-generic-password`;
  Codex's `auth.json` — and calls the undocumented usage endpoint over
  HTTPS (`api.anthropic.com`, `chatgpt.com`), only while the app is in
  front or its usage screen opens, at most every 15 minutes. The tokens
  are only read: never refreshed, never written, never logged or put in
  an error, a file or `doctor`.
- When omp (oh-my-pi) is installed, the daemon runs `omp usage --history
  --json` every 2 minutes and `omp usage --json` on the private API's
  schedule (app in front, at most every 15 minutes) for the limit windows
  of the Claude and Codex logins omp holds. omp makes the calls with its
  own login; stagent reads no omp token.
- When Antigravity CLI is installed, the daemon runs `agy -p /usage
  --output-format json` (read-only: no agent turn, no quota spent) on the
  private API's schedule for the quota of the account agy is logged in
  to — its own models' 5 hours and week, and each other quota group's
  under the group's name. agy makes the call with its own login; stagent
  reads no agy token.

Coding agents can read the usage too; of what writes, they can send only
the relay's report, and only within the bounds told above for agents.
The wire format is in
[PROTOCOL.md](PROTOCOL.md) ("Usage", "Limit windows", "Private API", "omp usage", "Antigravity usage").

## Relays

With the agent features on, the app can relay (リレー) a conversation to a
new conversation of another agent — another harness, model or host —
when the user asks for it; nothing starts one by itself, and coding
agents are refused every relay method. For that:

- on the relay source, the bridge reads the conversation file and writes
  the relay document (Markdown: the messages, tool calls and their output,
  images; no thinking, nothing masked) with, when the conversation's
  directory is a git checkout, a git bundle of the commits no remote has,
  the uncommitted changes and the untracked files, into
  `~/.ssh-term/agent/state/relay-out/<id>/` (owner-only, removed by
  `relay.discard` or after 7 days). Asked to, it types a request for a
  hand-off memo into the source agent's terminal and reads its reply.
- the app carries that package over its own SSH connections; the hosts
  never talk to each other and nothing is pushed to a remote.
- on the relay target, the bridge unpacks it into
  `~/.ssh-term/agent/state/relay/<id>/` (the document stays there), finds
  the host's checkout of the same remote — or clones it when the user says
  so — makes a task on the source's branch with the changes applied, and
  starts the chosen agent pointed at the document.

The wire format is in [PROTOCOL.md](PROTOCOL.md) ("Relay").

## Screen rules

A session's holder watches the screen for the coding agent's approval
menus and question UIs, to tell when one was answered on the host and to
keep a chat message from landing on a menu. How each agent draws them —
its cursor, the wording of its key hints and headers, how many rows to
look at — is in rules files, one per harness and `common.json` for all.
They are built into stagent
([internal/screenrules/builtin](internal/screenrules/builtin)); when an
agent's screen changes before a stagent release follows it, put a file of
the same name in `~/.ssh-term/agent/screen-rules/` with just what to
change, e.g. a new header of Codex's question UI in
`~/.ssh-term/agent/screen-rules/codex.json`:

```json
{"question": {"header": "^\\s+Frage \\d+/\\d+"}}
```

Sessions started afterwards use it; running ones keep the rules they
started with. A file stagent cannot use (unreadable, not JSON, an unknown
member, a pattern that is no regular expression) is ignored in favour of
the built-in rules, and `stagent doctor` names it with the reason
(`screen_rules`, `problems`).

To see which rule matched a screen — and whether it is built in or your
override:

```sh
stagent explain --session <id>               # a live session (stagent ls)
tmux capture-pane -p | stagent explain --file - --harness codex
stagent explain --session <id> --json
```

The file format, the rules and the output are in
[PROTOCOL.md](PROTOCOL.md) ("Screen rules").

## Installation by the app

The app installs the binary to `~/.ssh-term/agent/bin/stagent` the first time
the chat view is opened: the server downloads the asset for its OS/arch from
this repository's Releases page (or the app downloads and uploads it over
SFTP) and it is verified against the SHA-256 pinned inside the app.

An app that pins a newer release updates the binary the same way: silently
on a host prepared for it (shell wrapper in place), otherwise when you tap
the host's button in the app. `stagent install`, which the app runs after
placing the binary, then rewrites the shell wrapper blocks already in place
and replaces a running daemon of the old version; the sessions keep
running and stay listed.

## Release assets

| asset | platform |
|---|---|
| `stagent-linux-amd64` / `stagent-linux-arm64` | Linux |
| `stagent-darwin-amd64` / `stagent-darwin-arm64` | macOS |
| `stagent-windows-amd64.exe` / `stagent-windows-arm64.exe` | Windows 10 1809+ |

Each release also contains `SHA256SUMS`. The macOS assets (v0.18.1 and
later) are signed with Developer ID, identifier `com.obutora.stagent`, so
a privacy permission macOS gives stagent (Full Disk Access, files on a
removable volume) stays through updates.

## Building and verifying a release

Builds are reproducible (v0.2.0 and later; earlier releases predate the
published source): `CGO_ENABLED=0`, `-trimpath`, no VCS stamp and an
empty build id, so the same source and Go toolchain always produce the same
bytes. To check a release, build the tag's source with the Go version named
at the end of its [release notes](https://github.com/obutora/stagent/releases)
and compare. With git and any Go 1.21 or later, which fetches the named
version itself:

```sh
v=v0.40.0
git clone --depth 1 --branch "$v" https://github.com/obutora/stagent
cd stagent
GOTOOLCHAIN=go1.27.1 scripts/release.sh
curl -fsSL "https://github.com/obutora/stagent/releases/download/$v/SHA256SUMS" | diff dist/SHA256SUMS -
```

`scripts/release.sh` writes the six binaries and their `SHA256SUMS` to
`dist/`. `diff` prints nothing for a line that matches. From v0.18.1 it
shows the two macOS lines: the release's binaries
carry the Developer ID signature, yours the Go linker's ad-hoc one. On
macOS, replace both signatures with the same ad-hoc one and compare, in the
same shell:

```sh
for a in stagent-darwin-amd64 stagent-darwin-arm64; do
  curl -sLo "/tmp/$a" "https://github.com/obutora/stagent/releases/download/$v/$a"
  cp "dist/$a" "/tmp/$a.built"
  for f in "/tmp/$a" "/tmp/$a.built"; do
    codesign --remove-signature "$f" && codesign -s - -i com.obutora.stagent "$f"
  done
  cmp "/tmp/$a" "/tmp/$a.built" && echo "$a ok"
done
```

Releases that ship `stagent-windows-*.exe.sig` carry an Authenticode
signature in their Windows binaries, so those two lines differ as well.
The `.sig` file is that signature on its own: attach it to your build
with [jsign](https://ebourg.github.io/jsign/) (`brew install jsign`; no key
needed) and the result must equal the release's exe byte for byte:

```sh
v=vX.Y.Z   # the release you are checking
for a in stagent-windows-amd64.exe stagent-windows-arm64.exe; do
  base="https://github.com/obutora/stagent/releases/download/$v"
  curl -sLo "/tmp/$a" "$base/$a"
  cp "dist/$a" "/tmp/$a.built"
  curl -sLo "/tmp/$a.built.sig" "$base/$a.sig"
  jsign --detached "/tmp/$a.built"
  cmp "/tmp/$a" "/tmp/$a.built" && echo "$a ok"
done
```

On Windows, `Get-AuthenticodeSignature .\stagent-windows-amd64.exe` shows
`Valid` with the signer and a timestamp.

Releases are published with `scripts/release.sh --publish`, which commits
the exact source it built to this repository, rebuilds that commit and
checks it gives the same bytes, and tags that commit — so a release's tag
is always the source of its binaries.

Tests: `go test ./...` (the e2e tests use tmux, zellij and herdr when they are
on `PATH`).

## License

[MIT](LICENSE)
