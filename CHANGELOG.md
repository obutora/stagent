# stagent changelog

Each release's section is its GitHub release notes (`scripts/release.sh`
publishes it with the binaries).

## 0.42.0

### Added

- Host questions (#1975, capability `ask`, Linux and macOS): `stagent ask
  <question> --choice <value> --choice <value> [--timeout <seconds>]`
  asks the phone a choice question and prints the choice picked (exit 0;
  1 closed without one, 2 timed out, 3 no phone can answer, 4 refused,
  5 failed). The question goes to the daemon over local IPC (`ask.open`)
  and to the app over the bridge only (`ask.opened`, `ask.list`,
  `ask.answer`, `ask.closed`), never into the terminal's output, the
  event log or a push: with no app in the foreground a push says only
  that a question came (reason `ask`, link `ask=<id>`), and it is cleared
  once the question closes. Choices only (2 to 6 of at most 40
  characters, a prompt of at most 500, no control or bidirectional
  characters), one question open at a time, the first answer wins.
  Refused to coding agents' process trees (`agent_refused`), while
  `ask_blocked` is set (a new config key the app sets), and through a
  run directory another user could reach. An app takes questions with
  `watch {ask: true}`; the new error `no_answerer` says that no app
  watching for them is in the foreground and questions are not pushed
  (no push channel, or the new `notify.reasons.ask` off: the app turns it
  off while the phone takes no questions). A question
  asked in a stagent session carries it (`from.session_id`, kept while
  the session is live), so the app shows it over that session's terminal
  only.

## 0.41.0

### Added

- Playback (`session.timeline`): a session's output is kept with the times it
  was written, so the phone app plays it back and jumps between the agent's
  turns. A session started before the update has no times.
- Restoring the files to before a turn (`session.restore_preview`,
  `session.restore`): when a turn starts in a git work tree, stagent records
  the files, and the app puts them back after showing what would change. The
  index, HEAD and the branches are not touched, and a restore can be taken
  back. The records are refs in your repository under `refs/stagent/`: they
  go with the session's output or with `uninstall --level purge`, and `git
  push --mirror` sends them too.
- What push notifications carry (`notify.content`): only that something
  happened, up to the project's name, or up to the question. The default is
  everything, as before.
- What an agent may do without asking (`Session.permission`), read from how
  it was started and from what it reports, with what that is based on.
- The facts of an approval (`Approval.facts`): the command or the files, and
  where.
- `uninstall --unless-running` changes nothing while a session runs, and
  names the ones that do.

### Changed

- An answer to a menu can name the menu it is for (`session.input`'s
  `menu`). When another one is on the screen, or it was just answered,
  nothing is written.
- omp, Pi and OpenCode wait for the record of the files before a turn's
  first tool runs, as the other agents do. It is given up after 2.5 seconds.
- `uninstall --level purge` also deletes stagent's refs in your repositories.

## 0.40.0

### Changed

- The screen of a kept session rewraps its text when its size changes, as
  the apps' terminals do. Reopening a session after the keyboard came up or
  the phone was turned no longer shows long lines cut off or the prompt
  missing.

### Fixed

- A wide character (Japanese, emoji) that does not fit at the end of a line
  goes to the next one in a kept session's screen; it was lost before.

## 0.39.1

### Fixed

- A kept session no longer crashes when its program sets a scroll region
  larger than the screen, for example with output written just before the
  window shrank (reported with a fix by @yu-min3 in obutora/stagent#3).
  A bottom or right margin past the screen now ends at its edge.

## 0.39.0

### Added

- The groups of `session.set_groups` have a color (`color`), and the phone
  app reads and writes the same groups as SSH Term Desktop: its tab groups
  are kept on the host.

### Fixed

- An agent resumed after it stopped, and a shell restored after a reboot,
  are in their groups again.

## 0.38.0

### Added

- Suggestions (`suggestion.*`, Linux and macOS): at the times you choose,
  an agent of the host (claude, codex or omp, reading only) reads the first
  and the last exchange of your conversations of the last 7 days and says
  what to do next. Off until you set them up in the app.

## 0.37.0

### Added

- `session.set_groups` and `Session.groups`: the groups the user puts agents
  and kept shells into in SSH Term Desktop's list are kept on the host, so
  that every desktop connected to it shows the same groups.

## 0.36.0

### Added

- The reply being written: `stagent follow` sends a `draft` frame with the
  text of the agent's reply while it streams, for Claude Code, omp, Pi,
  Qwen Code and OpenCode. It needs their hooks or extension of this
  version: run `stagent integrate --apply` again (`doctor` reports them
  `outdated`) and restart the running agents. Codex, Copilot CLI, Grok
  Build and Antigravity CLI offer no such hook; their messages show once
  complete, as before.

## 0.35.0

### Added

- `usage.get` can refresh a single provider with `refresh_harness`.
  Limit measurements include an optional `account_key` so SSH Term
  can group the same login across hosts.

### Fixed

- Switching accounts no longer carries over the previous login's
  measurements when a refresh fails.

## 0.34.0

### Added

- Privacy permissions (#2316, macOS): the bridge's `privacy.status` tells
  whether stagent has Full Disk Access and Screen Recording, read from a
  launchd job in the GUI login session as the holders are started (the
  hidden `stagent privacy-probe`), without macOS asking the user; every
  other OS answers no services.

## 0.33.0

### Added

- The foreground program (#2171, Linux and macOS): `Session.foreground`
  is the program in the foreground of the session's terminal — the shell
  at its prompt, or `nvim`, `vite`, `claude` it runs (the script for an
  interpreter, the started program for a launcher such as `npm run`) —
  and `Session.foreground_cwd` that program's working directory. The
  holder follows them (at most once per second, on output or input) and
  the watchers get `session.updated` when they change, so the apps can
  name a tab `vite ~/dir`. `cwd` stays the directory the session started
  in.

## 0.32.1

### Fixed

- Listening ports (#2165): `Session.ports` lists only the ports that serve
  a page at `/` — they answer `GET /` over HTTP within 1 s with a status
  other than 400, 404, 405 and 426 (a dev server's error page or login
  still counts). The agents and their MCP and IDE helpers listen on
  localhost ports too, and the app offered to open them only to show
  "404 Not Found". A port is checked when it appears and again when it
  comes back after going away; one that served no page is checked again
  after 30 s (a server still starting).

## 0.32.0

### Added

- Activity (#2168): `Session.last_tool` is the newest tool call in an
  agent's transcript since its prompt (`Edit src/Pricing.svelte`), read
  while an app watches and the agent works or waits on the user, for the
  app to say what it is doing when its program reports nothing.
  `session.set_muted {id, muted}` mutes a session (`Session.muted`): it
  raises no notification, in-app or pushed, kept across the daemon's
  restarts while the session lives, a session taken for lost registering
  again, and into the session that resumes a stopped agent or restores a
  stopped shell. A session with no nickname gets one
  from its agent's first prompt (`Session.nickname_auto`, its first line
  cut to 40 characters; never over the user's, `naming.auto` turns it
  off; a nickname the user removed stays removed across the daemon's
  restarts). `notify.reasons.failed` selects the pushes of a program's error
  apart from `turn_complete` (default: as `turn_complete`).
- Program status (#2162, OSC 7501, see PROTOCOL.md "Program status"): a
  program in a session reports what it is doing — `idle`, `working`,
  `done`, `blocked` (`permission`, `question`, `auth`) or `error`, with
  `app`, `title`, a one-line `msg`, `progress` and child records by `id`.
  The holder keeps the records (`Session.program`) and they make the
  session's state with the new `state_source` `program`, which outranks
  hooks and the terminal: `blocked` `permission` and `auth` are
  `needs_approval`, `question` `waiting_input`. A record that becomes
  `done` or `error` raises a `turn_complete` notification (`warn` for
  `error`); the push carries a fixed phrase, the program's text stays
  in the app. `working`, `blocked` and `idle` go at the next shell
  prompt (OSC 133 `A`) and with the program, `done` and `error` when the user types
  into the session. Reports over the protocol's limits or with control
  characters are discarded whole. The holder answers the feature query
  (`OSC 7501 ; ?`), and OSC 9;4 progress fills the root record (`working`,
  its error `2` too: no state, no notification) until the first report. `stagent status <state> [message]` writes a report from
  a shell.
- Prompt marks (#2163, OSC 133): the shell wrappers make bash, zsh and
  fish 3 mark each prompt (`A`), command line (`B`), command output (`C`)
  and command end with its exit code (`D`), leaving alone a shell that
  marks them already (fish 4, kitty, Ghostty, WezTerm, iTerm2, themes).
  The holder keeps the marks of the screen's lines as they scroll and
  writes them into raw snapshots, so an app attaching later still knows
  the prompts. A shell command that ran `notify.command_after_s` seconds
  or longer (default 60, negative: never) notifies its end like a
  program's `done` / `error` record: an exit code other than 0 is a
  `warn` "Stopped with an error".
- Closing with undo (閉じたものを戻す, #2167): `session.end_later {id,
  after_ms}` → `{ends_at}` books the end of a live session after a grace
  (1 ms to an hour) instead of ending it at once, and
  `session.end_cancel {id}` → `{}` drops the booking, so an app can take
  back the close of a kept shell. Until then the session runs on with
  `Session.ends_at`; at that time the daemon hangs it up through its
  holder (as `session.signal hangup`), else ends it as `session.end`.
  Bookings live in the daemon's memory only: one that restarts meanwhile
  forgets them and the session stays. A session not live is `not_found`,
  an `after_ms` out of range `bad_request`, and a coding agent's process
  tree is refused (`agent_refused`).
- Listening ports (#2165): `Session.ports` lists the TCP ports the
  session's program and its descendants listen on, `{port, host}` with
  the address an SSH `direct-tcpip` channel reaches it at. The daemon
  looks them up only while an app watches (every 3 s; macOS through
  `lsof`) and sends `session.updated` when they change, so the app can
  forward a dev server started in a session and open it.
- `stagent open URL` (#2165) opens an http(s) URL in the browser of the
  machine the app runs on: `browser.open` on the daemon sends it to the
  watching apps (those in the foreground when any is) as `open_url`, and
  the app forwards a localhost URL's port before opening it. With no app
  watching it exits 1 and prints the URL. Refused to coding agents'
  process trees.
- Kept shells (`session.spawn` `shell`, tasks opened as a terminal) get
  `BROWSER` pointing at `stagent open` (a launcher `bin/stagent-open`),
  unless a `BROWSER` is already set or `disable_shell_browser` is on in
  `config.json` (#2165).
- Stopped shells (#2169, capability `stopped_agents`, Linux and macOS):
  the daemon keeps a note of every kept shell (its login shell, last
  directory, nickname, task and the program running in it) in
  `agents.json`, and after a reboot lists each as a stopped shell
  (`watch`'s `stopped_shells`, `stopped.updated`'s `shells`, object
  `StoppedShell`). `stopped.restore {id, cols, rows, env?, shell_only?}`
  brings one back in its directory with its nickname, muting and
  `BROWSER`; `stopped.remove` takes it off the list. `session.attach` of
  a stopped shell's id restores it (or finds the session a restore
  already started) and attaches to that session, named by the result's
  new `id`, so an app's old tab or pane follows it. A shell the app hung up is not kept.
- Program Resume Protocol (OSC 7577): a kept shell's holder gives the
  shell a fresh `OSC7577_TOKEN` (never one from its own environment, not
  as root) and reads the programs' reports — mac, a 60 s time window,
  4096 bytes and 128 `argv` elements at most, strict parsing — from
  processes of that shell only (same user, same terminal, a descendant
  of the shell), noting a process that is not the program it reports
  (`program_differs`) or that runs under another program (`wrapped`). It
  also notes the program in front of the shell for `detect` rules and
  follows the shell's directory (`holder.resume`, local IPC).
- Resume rules (`config.json` `resume.trust`): which commands to bring
  back, in which directories (`dir`), what to do with each flag (`keep`,
  `drop`, `refuse`), subcommands that mean nothing to bring back
  (`except`), and `detect` for programs that never report. Built in:
  `claude --resume <uuid>` (`--dangerously-skip-permissions` dropped by
  default) and `pi --session <uuid>`; `resume.defaults: false` leaves
  them out. `config.set` refuses a rule with a mistake. A stopped shell's
  `program` says whether it is trusted, and why not
  (`untrusted_reason`). A program is tried once: the try is saved
  before the restore starts.
- `resume.auto` (default false): the daemon restores the stopped shells
  of a reboot by itself when it starts again. Stopped agents stay for
  the user to resume.

### Changed

- `stopped.resume` passes the resume command to the kept shell as
  arguments (`/bin/sh -c 'trap : INT; /usr/bin/env -- "$@"; exec "$0"
  -l' <login shell> <argv>…`), never as shell text; the session is then
  a kept shell that comes back after the next reboot.

## 0.31.1

### Added

- `doctor`'s `harnesses[]` tell a harness set up by an earlier stagent
  (#2151): `outdated` is true when the harness is found and integrated
  and `integrate --harness <id>` would add or change something now — the
  hook events and the MCP server 0.31.0 added, for one. It is
  integrate's own plan for the host, so what integrate does not add there
  (the MCP server on Windows, hooks where Codex runs the notify program)
  never counts. `declined` lists the harness's changes the user declined.
- `integrate --decline claude-mcp,codex-mcp` leaves stagent's MCP server
  out (#2151, ADR 0030): the change is a `skip` with `declined: true`
  (note `declined`), and with `--apply` the manifest remembers it
  (`declined`), so every later `integrate` skips it and `doctor` does not
  count it as `outdated`. `--undecline <ids>` forgets it and plans the
  harness, adding the server.

## 0.31.0

### Added

- Delegation requests (#2108, ADR 0030, capability `delegation`, Linux and
  macOS): a coding agent running in a stagent session can ask for another
  agent to take a piece of work — `stagent delegate [flags] <task>` or the
  MCP server `stagent mcp` (tools `delegate_task`, `delegation_status`),
  which `integrate --harness claude|codex` now registers
  (`~/.claude.json` `mcpServers.stagent`, `[mcp_servers.stagent]` in
  `~/.codex/config.toml`). The daemon's `delegation.open` takes a request
  only from such an agent (the connection's process tree leads from an
  agent to a live session's `holder_pid`; otherwise `not_in_session`),
  checks it (`task` 16 KiB, `title` 80 and `role` 40 characters, harness
  `claude|codex|omp`, `model`, `isolation` `worktree|shared`,
  `permission` `read|write` and no more than the parent's command line
  gave it — `permission_escalation`), answers at once `{delegation_id,
  state: "pending", existed}` and starts nothing. A repeated
  `client_request_id` of the same conversation answers the first request
  (`conflict` when it asks for something else); 5 requests may wait per
  host (`too_many`), each 24 hours (`expired`). The app answers with
  `delegation.answer {id, approve, lang?}` (refused to agents'
  process trees; the first answer only, then `closed`): approving starts
  the child — a named task from the commit the parent's HEAD was on
  (`worktree`; `Task.base_commit`) or a session in the parent's directory
  (`shared`) — with the harness, `--model`, the agent schedules'
  permission flags and the task as its first prompt; the child's session
  is called by the request's `title` (its nickname, the first 40
  characters). The request follows
  the child to `completed` (its first turn ended; `reply` its last
  reply), `failed` or `interrupted`. `delegation.get`, `delegation.list`,
  `watch`'s `delegations` and `delegation.changed` read them; they are
  kept in `state/delegations.json`, closed ones for 7 days — longer while
  the child's session lives, whose `delegated_by` they give. A new
  request is pushed without its words (reason `delegation`, link
  `dl=<id>`), unless `notify.reasons.delegation` (new, default `true`)
  is off.

- Delegation notices (委譲の知らせ, #2109, ADR 0030): each delegation
  request that closes — its child completed, failed or was interrupted,
  or it was refused or expired — is told once to the agent that asked,
  as a chat message typed into the session that carries its conversation
  now (resolved again at each try: a resume or a relay moves it). It goes
  through the send gate of resume at reset, and only once that agent has
  rested 5 s with nothing typed for 30 s, never into a running turn;
  notices waiting together go as one message. The message is fixed —
  `[stagent 委譲 <id>] …` in the answering app's `lang` (else
  `notify.lang`), with the child's harness and branch, the reason of a
  failure, the child's last reply (control characters dropped, 4 KiB,
  16 KiB per message) and `stagent delegate show <id>`. The new
  `Delegation.notice` `{state, at, session_id?}` follows it:
  `pending` → `claimed` → `delivered` → `acknowledged` (the parent worked
  after it); a notice not typed (`menu_open`: tried again after 30 s; the
  session ended) is `pending` again, and one the daemon stopped amid
  typing is `delivered` after the restart when the parent's transcript
  shows it, else typed again. While the asking agent is gone
  (`parent.live` false, now followed while the notice waits too) the
  notice waits for its conversation; the new `delegation.dispose {id}`
  (refused to agents' process trees) drops it (`disposed`), as does the
  request being forgotten 7 days after it closed (told with
  `delegation.changed` first).

- Parents of delegated children (#2114): a delegation's child session and
  a worktree child's task carry `delegated_by` `{delegation_id,
  session_id, conversation_id?, harness}` — the agent that asked, found
  again by its conversation once it is resumed or relayed. A child that
  delegates in turn is its grandchild's parent, so the chain nests.

- Resume at reset (リセットで続ける, #2102): the daemon finds an agent
  whose turn a limit window of its account refused (上限で止まった agent)
  and shows it as `Session.limit_stop` `{window?, label?, resets_at?, at}`
  — Claude Code by its `StopFailure` hook (now registered) and the
  transcript's `usage_limit_reached` line, Codex by its rollout's
  `usage_limit_exceeded` turn end (read every 10 s), omp by the UsageLimit
  bit of the reply's `errorId`, Antigravity CLI by its `Stop` with
  `terminationReason` `ERROR` and the transcript's quota error; the window
  is the named one or the account's that ran out (omp and Antigravity CLI:
  filled in once measured), and the next prompt drops it. The new
  `session.resume_at {id, at?}` → `ResumeBooking` books typing a short
  "continue" (in `notify.lang`) into the agent after the reset (2 min for
  Claude Code, which goes first by itself; 30 s for the others) and
  `session.resume_cancel {id}` drops it; both refused to a coding agent's
  process tree (`agent_refused`). `Session.resume` `{state, at, booked_at,
  done_at?, reason?}` shows it. At its time the prompt goes only when the
  agent is idle (resting at its prompt — Claude Code's `idle_prompt` —
  counts), no menu is on its screen and nobody went on since
  (`busy`, `menu_open`, `newer_input`, `ended`, `send_failed`); one not
  sent is notified (reason `resume`). The bookings outlive a daemon
  restart (`state/resumes.json`): one whose time came meanwhile is sent
  once its session registers again, never twice.

- Subagents in the terminal chat view (#2091, `stagent follow`, follow
  protocol still 1): the `tool` row of a call that starts subagents —
  Claude Code's `Task` / `Agent`, Codex's `spawn_agent`, omp's `task` —
  carries `subagents`, `[{id, name?, status, started?, ended?, last?}]`:
  `status` `running`, `completed` or `failed` as the transcript reports
  it (one it reports no end of that started before the agent's process
  did died with an earlier process: `failed`), `last` the subagent's
  newest row as one line. When they change, a
  new frame `{t: "subagents", key, call_id, subagents}` replaces a row's
  list (apps ignore frames they do not know). `detail` of such a row adds
  `subagents` with each one's newest 30 rows (`messages`, `cursor`), and
  `{op: "detail", call_id, subagent, before}` pages one subagent's
  conversation back. Linked from Claude Code's `subagents/agent-<id>.jsonl`
  (and `.meta.json` while the call waits), Codex's `SubAgentActivity`
  events and the subagent's rollout, omp's task results and
  `<session>/<task id>.jsonl`. `transcript.get` is unchanged. PROTOCOL.md
  ("Subagents") lists what each harness records.
- An agent whose turn ends with children still at work keeps working
  (#2097): Claude Code's background agents (a background shell or monitor
  is not waited on) and Codex's subagents. The session stays `working`,
  `Session.children_working` counts the children, and `turn_complete`
  waits until the last one is done (it came as soon as the turn ended,
  while a background agent still worked). The count goes
  with the agent's process: its exit or `SessionEnd` clears it. Read from
  Claude Code's `Stop` `background_tasks` and `SubagentStop`, Codex's
  `SubagentStart` / `SubagentStop`, its rollout's `SubAgentActivity` and
  the subagents' rollouts (one stopped with `interrupt_agent` sends no
  hook). The new hooks need `stagent integrate --apply` again and a
  restart of Claude Code and Codex; until then turns end as before.
  PROTOCOL.md ("Children").

## 0.30.0

### Added

- Tool detail in the terminal chat view (#2034, `stagent follow`, follow
  protocol still 1): a `tool` row of `messages` / `page` (and of
  `transcript.get`) carries `call_id`, the harness's tool call id, and a
  file-changing call's `changes`, `[{path, added, removed}]` counted from
  its input (edits as a line diff of the replaced text, whole-file writes
  as added lines, `apply_patch` patches by their `+` / `-` lines). The new
  op `{op: "detail", call_id}` answers `{t: "detail", call_id, found,
  input?, output?, patch?, truncated}` read from the followed transcript
  at that moment: the call's whole input, its output (images as
  `[image]`, a question's answer row) and the change as a unified diff,
  cut at 64 KiB, 64 KiB and 128 KiB (`truncated: true`); `found: false`
  when the transcript holds no such call. A row with `call_id` is how an
  app knows `detail` works. PROTOCOL.md ("Tool detail") lists what each
  harness records.
- Images in kept shells (#1986): `session.resize` takes the text area in
  pixels (`width_px`, `height_px`: cols × the cell's width, rows × its
  height), sent by a client whose terminal shows Kitty graphics. The
  holder puts them into the PTY's window size (Linux and macOS) and
  reports them in the attach result and `resize`; and while the size has
  them it answers, in the place of the app (which does not answer queries
  in a kept shell), `CSI 14 t`, `CSI 16 t` and Kitty graphics queries
  (`a=q`) with the app's answer — so a plain `kitten icat` shows its image
  in a kept shell. Each query is answered once, when the program writes
  it, never again for the bytes replayed to a resuming client nor once
  per attached client. A size without pixels (an older app, the desktop
  app, `stagent attach`) answers none of them, as before. While the size
  has pixels, `stagent attach` filters its terminal's own answers to these
  queries (`ESC [ 4 ; … t`, `ESC [ 6 ; … t`, `ESC _ G … ESC \`) out of
  the keystrokes.

### Changed

- Screen pictures (#2047): tiles are no longer cut off by a whole frame
  every 10 s; a whole frame is sent once the tiles since the last one cost
  more bytes than it did. A screen that changes little (a clock each
  minute) stays tiles, and the whole frame that puts right what the
  picture got wrong costs at most as much as the tiles before it.

## 0.29.0

### Added

- Nicknames (呼び名, #2003): `session.set_nickname {id, nickname}` → `{}`
  names a session — an agent or a kept shell — and `Session.nickname`
  carries the name to every app connected to the host (`watch`,
  `session.updated`, `sessions.list`, and `session.info` through the new
  daemon → holder `holder.nickname`). The nickname is trimmed; empty
  removes it; a line break, a control character or more than 40
  characters is `bad_request`, an unknown session `not_found`, and a
  coding agent's process tree is refused (`agent_refused`). The daemon
  keeps the nicknames of live sessions in `state/nicknames.json`, so they
  outlive its restarts (an update included); a session's goes when it
  ends. A stopped agent keeps its session's (`StoppedAgent.nickname`)
  and the session `stopped.resume` starts takes it over; a relay target
  does not. Pushes name a session with a nickname by it alone (`<host> ·
  <nickname>`), in place of its task and harness · folder.

## 0.28.0

### Added

- Host screen frames without base64 (#1974, capability
  `host_screen_binary`, announced by stagent and by the app in `hello`'s
  new `capabilities`): `host_screen.channel` hands out a one-use token,
  valid for 10 s,
  and `stagent host-screen-channel`, run by the app in a second exec
  channel of the tab's SSH connection with the token on its stdin, reaches
  the tab's bridge through a same-user socket (named pipe on Windows) and
  streams the frames as length-prefixed records (`u32` length, `u16`
  header length, a JSON header `{kind:"full", seq, width, height}`, the
  raw JPEG) — a quarter fewer bytes than `host_screen.frame`'s base64.
  Seq, acks, pacing, pause and stalls are unchanged. Until the channel is
  up, and whenever it goes, frames are `host_screen.frame` again (the
  frames it carried are no longer waited for), so an older app or a
  channel that cannot open keeps the picture.
- Host screen: only the parts of an Android emulator's picture that
  changed (#1974, capability `host_screen_tiles`, announced by stagent
  and by the app). Over the binary channel stagent compares each picture
  with the one sent last in cells of 64 px and sends the changed cells as
  a `tiles` record (`{kind:"tiles", seq, prev, width, height,
  image_width, image_height, tiles:[{x, y, w, h, len}]}`, the tiles'
  JPEGs as payload) that goes on frame `prev`. A full frame goes instead
  first, after resume, a stall, a new channel, a `host_screen.frame`, the
  target coming back, a new size or turn, a better quality (the settle
  300 ms after input), every 10 s, and when more than 90% of the cells
  or more than 16 rectangles changed. New `host_screen.keyframe` asks
  for the next frame whole (the app could not apply tiles). The
  emulator's frames are now encoded when sent, not when captured, so the
  images dropped by the flow control are never encoded, and on a goroutine
  of their own, so acks, pauses and inputs never wait for an encoding.
  Browsers and iOS
  simulators are unchanged. See PROTOCOL.md "Tiles".

### Changed

- Host screen: frames are smaller while the user operates the target
  (#1974). From each `host_screen.input` until the screen rests after the
  last one, the browser's screencast, the emulator's JPEGs and the
  simulator's MJPEG drop to a lower quality picked from the link's
  bandwidth, estimated from the acks (the difference of two frames' sizes
  over the difference of their ack times, the round trip cancelling) as
  the operation starts and kept until the screen rests: 50 on a fast link
  (2 MB/s or more), 40, or 30 at half the resolution under 1 MB/s (#1974's
  5 Mbit/s phone link), a level changing from one operation to the next
  only a quarter above or a fifth below a boundary; the simulator is at
  half the resolution at all three, since
  Apple's encoder hardly shrinks a frame for a lower quality. The screen
  rests once 300 ms pass with neither an input nor a changed frame — 300
  ms after the input on a still screen, 300 ms after the last frame of a
  scroll's momentum — and at the latest 5 s after the last input (a video
  a tap started). Then one frame of the normal quality is captured afresh
  (`Page.captureScreenshot`, the emulator's last image encoded again, a
  new video stream), so a still screen is never left blurred. Seq, acks,
  two frames in flight, 10 a second, stall and pause are as before;
  nothing changes on the wire. See PROTOCOL.md "Quality while operating".

## 0.27.0

### Added

- `Session.state_since` (unix ms, host clock): when the session entered
  its state, so an app can show how long an agent has worked, waited for
  the user or been done (#1958). `last_activity_at` cannot: a working
  agent's spinner keeps it at now. A move between `needs_approval` and
  `waiting_input` keeps it, and a short redraw after idle (output with no
  input and no hook, back to idle within `idle_after_ms` + 2 s) gives the
  idle's time back.

## 0.26.0

### Added

- Relays (リレー, #1930, capability `relay`): a conversation's content and
  its working tree go on in a new conversation of another agent — another
  harness, model or host. `relay.prepare` on the relay source reads the
  conversation (any of the nine harnesses, up to where it stood) into a
  harness-neutral Markdown document, the relay document: the first
  request, the last turns, the files touched and the working tree's state
  up front, then every message with tool calls and their output (each cut
  to 8 KiB), images as files, and the approvals and question left
  unanswered; thinking is left out. It can ask a live, idle source agent
  for a hand-off memo first. With the document go a git bundle of the
  commits no remote has, the staged and unstaged changes and the untracked
  files, packed into one gzip tar (512 MiB at most, `too_large` naming the
  bundle and the largest files otherwise) that the app carries from the
  source's bridge to the target's in chunks (`relay.read`,
  `relay.receive`, `relay.write`, resumable); within one host nothing is
  carried. `relay.start` on the target checks and unpacks it, finds the
  host's checkout of the same remote (`repo_missing` when there is none;
  `clone` clones it) and makes a named task on the source's branch whose
  new `relay` stage applies the changes and untracked files
  (`stagent task run --relay`), then starts the chosen harness with the
  model and a fixed instruction pointing at the document, in the source's
  directory of the worktree. `relay.abort` undoes a start that failed,
  `relay.discard` removes the package (the document stays), and
  `relay.progress` tells each stage; a failed `relay.prepare` names its
  relay in the error's new `data` (`{relay_id}`). Each daemon keeps the trace of its
  relays in `state/relays.json` (`relay.record`), shown as `relay` on
  sessions and conversations. Every relay method is refused to a coding
  agent's process tree.
- Claude Code's question rows (`Message.ask`, AskUserQuestion) carry
  their `options`, read from the tool call's input, as Qwen Code's,
  OpenCode's, Grok Build's and Antigravity CLI's do.

## 0.25.0

### Added

- Antigravity's limit windows. When Antigravity CLI (`agy`) is installed,
  the daemon runs `agy -p /usage --output-format json` (a read-only
  slash command: no agent turn, no quota spent) on the private API's
  schedule and records its quota under the account `antigravity` /
  `~/.gemini/antigravity-cli` with source `antigravity_usage`: its own
  models' `five_hour` and `seven_day`, and every other quota group's
  windows as `five_hour_<scope>` / `seven_day_<scope>` carrying the new
  optional window key `label` (the group's name, e.g. `Claude and GPT
  models`). A failed run becomes the windows' `error` like omp's. Limit
  notifications name the service `Antigravity` and a labelled window by
  its group (`Antigravity 5h (Claude and GPT models)`). stagent never
  reads agy's token.

## 0.24.0

### Added

- `usage.get` returns `conversations` — per day, how many conversations
  (harness and session id) spent tokens — and, with `daily: true`, `daily`
  rows per day and harness instead of `days` and `sessions`, so the app
  can show records over all time (#1864).

### Fixed

- A question (AskUserQuestion and the other question tools) raises its
  `waiting_input` notification however soon the agent asks it after the
  prompt (#1846). claude asks some 1.6 s after `UserPromptSubmit`, within
  `debounce_ms` (2 s by default), so the `working` in between was never
  recorded, the change was `idle` → `waiting_input`, and only one from
  `working` raised the notification. Entering `waiting_input` with a
  question now raises it from any other state; one without a question
  (an idle reminder) still only from `working`.

## 0.23.0

### Added

- Antigravity CLI (Google's `agy`) is a supported harness. `stagent
  integrate --harness antigravity` adds a group of stagent's,
  `ssh-term-stagent`, to the hooks file Antigravity CLI shares with the
  Antigravity app, `~/.gemini/config/hooks.json`, whose other groups
  (Orca's `orca-status`, the user's own) stay as they are; its hooks run
  `stagent hook antigravity <event>` for `SessionStart`, `PreInvocation`,
  `PreToolUse` (every tool), `PostToolUse` (`ask_question`) and `Stop` (on
  Windows the binary's path for `cmd /c`). `--remove antigravity` deletes
  the group (the file stagent created, when nothing else is left in it).
  A running Antigravity CLI reads the file again, so there is no restart
  note. `doctor` reports Antigravity CLI, and notes a group turned off with
  `"enabled": false`.
- `stagent hook antigravity` reads Antigravity CLI's camelCase payloads
  (`conversationId`, `transcriptPath`, `toolCall`, …), adds Claude Code's
  fields to them, and answers on stdout what Antigravity CLI reads there
  without deciding anything: `{"decision":"ask"}` for `PreToolUse` (its
  own permission rules decide; `{}` would deny the call), `{}` for the
  other events. A turn's first model call
  (`PreInvocation` with `invocationNum` 0) is `UserPromptSubmit`; the
  later ones are dropped; a `Stop` the user cancelled
  (`terminationReason` `USER_CANCELED`) is `StopCancelled`.
- Antigravity CLI's sessions change state from its hooks and its screen:
  working, its `ask_question` as a question, turn complete. It sends no
  hook when its permission menu shows, so its `PreToolUse` starts a prompt
  watch with the new `shown`: the holder reports the menu's coming
  (`holder.prompt_shown`, local IPC), which registers the approval, named
  by that `PreToolUse`'s tool, and its leaving, which closes it. A menu
  turned down or dismissed and an Esc while it works end the turn with no
  hook: its spinner runs for as long as it works, so the hook-derived
  `working` of such a session ends once the holder reports its output
  quiet.
- The holder reads Antigravity CLI's menus — its permission menus (`>
  1. Yes, run command`, long labels wrapped to the first column, read
  whole), its question and its folder trust prompt — so an approval
  closes when its menu leaves the screen and a chat message never lands on
  one. Its screen rules are `screenrules/builtin/antigravity.json`, with
  the new `menu.wrap` `first_column`; a `titled_dialog` with no edge above
  it is titled by the first line of the screen.
- The transcript readers, `stagent follow`, the conversation list and the
  usage count (per reply of the model) read Antigravity CLI's
  conversations (`~/.gemini/antigravity-cli/brain/<id>/.system_generated/logs/transcript_full.jsonl`,
  their directories from its `history.jsonl`, also for a conversation's
  first prompt, which it records without the conversation's id): prompts,
  replies, tool calls (summarized by its capitalized arguments,
  `CommandLine`, `Path`, …), `ask_question` as a question and its answer
  (`A<n>:` lines; `User Skipped` no answer) and the first line of a tool
  call that failed or was turned down. `stagent follow` finds the
  conversation by the presence lock it holds open, else by
  `--conversation <id>`, and `stopped.resume` continues it with `agy
  --conversation <id>`.
- The shell wrappers wrap `agy` and leave its non-interactive runs alone
  (`-p` / `--print` / `--prompt`, its commands, `--help`, `--version`).

### Fixed

- Output made only of key modifier options (`CSI > Pp;Pv m`) is no output
  activity, as DEC private mode changes are not: Antigravity CLI re-sends
  modifyOtherKeys with bracketed paste every 2.1 s while it waits, which
  kept its sessions working.

## 0.22.1

### Fixed

- A session waiting for the user — `needs_approval`, or `waiting_input`
  from a hook — goes on waiting until the user answers (#1648). Output
  activity 1 s or more after a hook ended its state, so a redraw the 1.5 s
  after a resize did not cover (or any other output while nobody
  answered) moved such a session to `working`, then `idle`: out of the
  app's "needs you" list, its approvals closed. For these two states it
  now counts only once input reached the program after the hook — any
  client's `session.input` or a terminal on the host, as when the user
  answers in the terminal. Holders report it as the new
  `Session.last_input_at`; a session whose holder is older keeps such a
  state until a hook, the prompt watch or Stop ends it.
- Two stagent processes creating the host id at the same time no longer
  end up with different ids (#1651). One of them could take the other's
  new file for an invalid one and replace it, after the other had already
  used its id.
- A daemon stopped while it was still starting, or while it accepted a
  connection, waits for everything it started before it finishes
  stopping (#1651).
- `stagent follow --session` streams the session's own conversation when
  two Pi agents, one per session, share a working directory
  (obutora/stagent#2, by @pcparts001). Both used to be followed as the
  directory's newest conversation: Pi opens its file only to append and
  its process title hides its arguments. follow now reads the daemon's
  record of the session (`sessions.list`): the transcript path its hooks
  reported, else its conversation id among the harness's newest, for the
  agent of the record's harness. The path counts only as a transcript of
  that harness under the agent's own roots (obutora/stagent#4), so a
  reported file elsewhere is never streamed to the app.
- `transcript.get` and `transcript.subscribe` by `session_id` read the
  transcript path a session's hooks reported only when it lies in the
  transcript directory of the session's harness, as a `path` request
  already had to. Any process of the user can report a hook, so a
  reported `~/.ssh` key or any other file was read and sent to the app
  if it parsed as the harness's transcript. A path elsewhere now counts
  as no transcript: the session's conversation id, when the daemon's
  index has it, names the file instead.
- A chat message (`session.input`) that ends the program is answered
  before the holder closes its connections; it used to fail with the
  connection closed although it was written.
- `stagent uninstall --level stop` right after a session registered no
  longer has that session's holder start the daemon again: the holder
  could miss the daemon's notice that the stop was deliberate when it
  came right behind the reply to its registration.

## 0.22.0

### Added

- Screen rules (#1584): how the holder tells each coding agent's menus
  and question UIs apart — its cursor, the patterns of its key hints,
  headers and titles, how many rows to look at, which way of finding a
  dialog's edge applies — is now data, built in as
  `internal/screenrules/builtin/<name>.json` (one file per harness and
  `common.json`). A host overrides them with files of the same name in
  `~/.ssh-term/agent/screen-rules/`, laid over the built-in ones member
  by member; holders read them when they start. So when Claude Code or
  Codex changes its screen, a host can follow it before a stagent release
  does. A file that cannot be used keeps the built-in rules and is listed
  by `stagent doctor` (`screen_rules`, a `problems` line). There is no
  remote update of the rules.
- `stagent explain (--session ID | --file SCREEN) [--harness H] [--json]`
  shows which rule matched a live session's screen (local IPC
  `session.explain`, read with the rules its holder started with) or a
  screen saved as text — menu, permission menu, question UI — the lines
  it matched, and whether the rule is built in or an override
  (PROTOCOL.md "Screen rules").
- Qwen Code (`qwen`) is a supported harness (#1587). `stagent integrate
  --harness qwen` installs an extension of stagent's,
  `~/.qwen/extensions/stagent/qwen-extension.json` (`$QWEN_HOME`
  honoured), whose hooks run `stagent hook qwen <event>`; Qwen Code's own
  settings are not edited, and `--remove qwen` deletes the extension.
  `doctor` reports Qwen Code (and notes `disableAllHooks`).
- Qwen Code's sessions change state from its hooks: working, approval
  (its `PermissionRequest` returns at once, as Qwen Code shows its menu
  only after it), its `ask_user_question` as a question, turn complete. The
  `idle_prompt` notification Qwen Code sends with every reply of its model
  counts only when no other hook comes close to it, i.e. after a menu was
  turned down on the PC.
- The holder reads Qwen Code's permission menu, which has no key hint and
  translated labels, so an approval closes when the menu leaves the screen
  and a chat message never lands on it. Its screen rules are
  `screenrules/builtin/qwen.json`: a menu told by its own end
  (`menu.ends`: the last option marked with its key in parentheses, then
  nothing but its spinner) and the dialog edge `shallow_indent`.
- The transcript readers, `stagent follow`, the conversation list and the
  usage count read Qwen Code's conversations
  (`~/.qwen/projects/<project>/chats/<id>.jsonl`, `$QWEN_RUNTIME_DIR` /
  `$QWEN_HOME` honoured; the sidecars beside them skipped; titled by its
  title sidecar), and `stopped.resume` continues them with `qwen --resume
  <id>`.
- The shell wrappers wrap `qwen` and leave its non-interactive runs alone:
  `-p`, `--acp`, `-o`, its subcommands, and a positional prompt (one-shot in
  Qwen Code) unless `-i` / `--prompt-interactive` is given.
- OpenCode V2 (`opencode`, 2.x) is a supported harness (#1589). `stagent
  integrate --harness opencode` installs a plugin of stagent's,
  `~/.config/opencode/plugins/ssh-term-stagent.js` (`$OPENCODE_CONFIG_DIR`
  and `$XDG_CONFIG_HOME` honoured), which OpenCode loads without a
  restart; `opencode.json` is not edited, and `--remove opencode` deletes
  the plugin. `doctor` reports OpenCode. OpenCode 1 is not integrated.
- OpenCode's sessions change state from its plugin's events: working,
  approval (the hook returns at once; OpenCode's `permission.replied`
  closes the approval however the menu was answered, the PC's answer
  included, as the new hook event `PermissionReplied`), its `question` tool
  as a question, turn complete. A turn cut short (a permission turned
  down, on the PC too, or the turn stopped) ends with the hook event
  `StopCancelled`, as Grok Build's: idle, no turn-complete notification. A
  session started in a stagent session or by the shell wrapper gets
  `--standalone` (OpenCode 2 or later), so its plugin runs in a server of
  its own with the session's environment instead of the shared background
  service; `opencode run` and OpenCode's other commands report nothing.
- The holder reads OpenCode's permission menu (one row of options without
  numbers or cursor) and its question, so a chat message never lands on
  them. A harness whose menus have no cursor of its own no longer reads
  another harness's numbered menus. Its screen rules are
  `screenrules/builtin/opencode.json`: the new member `dialogs`, dialogs
  right of a bar read the way their `kind` names (`choice_row`,
  `numbered_rows`), each with its rows and key hint.
- OpenCode keeps its sessions in a database: stagent keeps a record of each
  session the plugin reports
  (`~/.ssh-term/agent/state/opencode/<session id>.jsonl`), appended from
  `opencode session export --standalone <id>` as the conversation goes,
  which the transcript readers, `stagent follow`, the conversation list and
  the usage count read; `stopped.resume` continues a session with
  `opencode --standalone --session <id>`.
- The shell wrappers wrap `opencode` and leave its commands alone (`run`,
  `serve`, `session`, `mini`, …, `--help`, `--version`).
- Grok Build (xAI's `grok`) is a supported harness (#1590). `stagent
  integrate --harness grok` writes a hooks file of stagent's,
  `~/.grok/hooks/ssh-term-stagent.json` (`$GROK_HOME` honoured), whose
  hooks run `stagent hook grok <event>` (on Windows the binary with its
  arguments, no shell); Grok Build's `config.toml` is not edited, and
  `--remove grok` deletes the file. `doctor` reports Grok Build; a new note
  `grok_restart` (it reads hooks when it starts).
- Grok Build's sessions change state from its hooks: working, approval
  (its `permission_prompt` notification, named by the `PreToolUse` before
  it: Grok Build has no `PermissionRequest`), its `ask_user_question` as a
  question, turn complete (`Stop` with `reason` `end_turn`; the `Stop` it
  sends when it exits is dropped). A turn cut short by turning a menu down
  ends with the new hook event `StopCancelled`: idle, its approvals closed,
  no turn-complete notification. `stagent hook claude` drops the calls Grok
  Build makes from Claude Code's settings (`GROK_HOOK_EVENT` set), which
  reported Grok Build's sessions as claude's.
- The holder reads Grok Build's permission menu (numbered rows with a
  radio mark right of a bar, the highlight moved to the kind of row
  answered last), so an approval closes when the menu leaves the screen,
  wherever it was answered; its question card and its folder trust prompt
  are menus too, so a chat message never lands on them. Its screen rules
  are `screenrules/builtin/grok.json` (`dialogs` of the kinds `radio_rows`
  and `titled_rows`).
- The transcript readers, `stagent follow`, the conversation list and the
  usage count (per turn) read Grok Build's sessions
  (`~/.grok/sessions/<cwd>/<id>/updates.jsonl`, `$GROK_HOME` honoured;
  titled by its `summary.json`), and `stopped.resume` continues them with
  `grok --resume <id>`.
- The shell wrappers wrap `grok` and leave its non-interactive runs alone
  (`-p`, `--single`, `--prompt-file`, `--prompt-json`, its commands but
  `dashboard`).
- A question tool two harnesses name alike (`ask_user_question` of Qwen
  Code and Grok Build) is taken as the session's harness's.

### Fixed

- Windows: no console window flashes on screen while the daemon runs.
  The daemon and detached holders were started without a console
  (DETACHED_PROCESS), so every console program they ran — the periodic
  `omp` usage reads, `git`, `gh`, `codex --version` — got a console window
  of its own that opened and closed. They now start with a console that
  has no window (CREATE_NO_WINDOW), which those programs share.
- Reopening a session no longer makes it look busy or drops what its hook
  said. Opening a session from the app resizes it, and a full-screen
  agent repaints for the new size; that output read as work, so the
  session went `working` (`state_source` `activity`) for `idle_after_ms`,
  and a hook-derived state (`waiting_input` — the agent asked the user —
  or `idle`) was dropped for good. Output within 1.5 s of a resize no
  longer counts as work; a notification in it still does.

## 0.21.1

### Fixed

- Ending a session whose holder does not answer (終了 failing with "no
  holder answers"): a holder can stay registered — its session listed as
  live — while nothing answers on its socket: `stagent uninstall --level
  purge` (the app's "remove stagent from the server") or a tmp cleaner
  deleted it, the holder stopped accepting, or it hangs. `session.signal`
  `hangup`, `terminate` or `kill` then failed and the session stayed in
  the list until its program exited on its own. When no holder answers —
  no socket, the holder went away, or no answer within 5 s — the bridge
  now has the daemon end the session (local IPC `session.end {id,
  signal}`): it gives the program's process group and the terminal's
  foreground job the signal, waits up to 3 s for the holder to report the
  exit, then kills the program and the holder and records the end itself
  (a hangup still counts as one). The processes are found by the pids
  the holder registered, and count only as the holder's child or the
  process holding its daemon connection, or by a start time matching the
  session's: a reused pid is left alone. Holders started before the
  update are ended the same way. Removing a task or a worktree ends such
  sessions too instead of failing with sessions that did not stop. A
  daemon before 0.21.1 answers as before (PROTOCOL.md "Session").

## 0.21.0

### Added

- Stopped agents (止まった agent, #1583): on Linux and macOS the daemon
  keeps a note of the coding agent of every live session (harness,
  conversation, cwd, title, task; schedule runs excluded) in
  `state/agents.json` with the host's boot id (Linux
  `/proc/sys/kernel/random/boot_id`, macOS `kern.bootsessionuuid`). When
  it starts after a reboot those agents are stopped agents (`reason:
  reboot`); one whose holder went away without the agent ending is
  (`reason: lost`) — at once while the daemon runs, or at its next start
  in the same boot when the holder no longer answers. An agent that ended
  normally is not. `watch` lists them (`stopped`, `StoppedAgent`) and
  `stopped.updated` replaces the list; the bridge sends it again after
  restoring a watch. A stopped agent stays until it is resumed, removed
  (`stopped.remove`), continued in another session, or 7 days. The
  bridge's `stopped.resume {id, cols, rows, env?}` starts a new kept shell
  in the agent's cwd, tied to its task, running `/bin/sh -c "trap : INT;
  <resume command>; exec '<login shell>' -l"` (the harness registry's
  `Resume`: `claude --resume <id>`, `codex resume <id>`, `copilot
  --resume=<id>`, `omp --resume <id>`, `pi --session <id>`), or answers
  the live session that already carries the conversation (`existed:
  true`). Coding agents' process trees are refused (ADR 0004).
  Capability `stopped_agents` (PROTOCOL.md "Stopped agents"). A holder
  that registers again after a daemon restart gets its agent's
  conversation back at once instead of at the agent's next hook.

## 0.20.0

### Added

- Questions (質問, #1548): when claude asks with AskUserQuestion, the
  session waits for input with the question attached — `Session.question
  {tool, questions: [{id?, header?, question, multi?, options?[]}]}` —
  and its push says the first question (with the number of questions when
  there are several; `notification.question: true`, ❓ / ntfy tag
  `question`) instead of the fixed "Waiting for input". The question goes
  when it is answered (`PostToolUse`), the turn moves on, or its UI
  leaves the screen (answered, or cancelled with Esc, for which claude
  sends no hook): while a question is in force the daemon has the session's holder
  watch the screen for it (`holder.question_watch` / `holder.question_gone`,
  local IPC). Output while the question is up — moving the highlight or
  between tabs, toggling a multi-select — no longer ends it. Sessions of
  holders started before 0.20.0 keep the question until the next hook.
  claude's hooks add `PreToolUse` and `PostToolUse` for AskUserQuestion
  only (matcher); rerun `stagent integrate` and
  restart claude to get them. Any harness's hook naming a question tool
  (the harness registry's `QuestionTool`, the one place each harness's
  tool is named) is read the same way (PROTOCOL.md "Questions").
- Questions from Codex and omp (#1549): Codex's `request_user_input` and
  omp's `ask` are question tools too, so their questions show and push
  the same way. Codex's hooks add `PreToolUse` and `PostToolUse` for
  `request_user_input` only (matcher; measured with Codex 0.160.1 in
  Plan mode); omp's extension sends its `ask` tool's `tool_call` and
  `tool_result` as `PreToolUse` / `PostToolUse` with `tool_name` and
  `tool_input`. Rerun `stagent integrate` and restart Codex (it asks to
  review the new hooks) and omp to get them. Outside a stagent session
  a Codex or omp question is told in-app at its `PreToolUse`. The
  holder knows Codex's question UI by its `Question 1/2` header and key
  hint, so moving through it and opening its notes field (Tab) keep the
  question, and Esc, which interrupts Codex's turn with no hook, ends it.
- Agents' questions and the user's answers in conversations (チャット表示
  の会話, #1550): Claude Code's `AskUserQuestion`, omp's `ask` and Codex's
  `request_user_input` become a question row (a `tool` row whose text is
  the questions, no longer an empty `AskUserQuestion` / `request_user_input`
  or omp's intent) and an answer row (a `user` row with the options chosen
  — all of a multi-select — and the text typed), linked by the new
  `Message.ask {id, kind, questions[], declined?}`, whose questions are
  the same `QuestionItem` as `Session.question`'s (with `answers?[]`, no
  `options`); a question closed without an answer (omp, Codex) is a
  `system` row `Question dismissed`. Esc at Codex's question interrupts
  its turn: the call's output (`aborted by user after …`) names no tool,
  so it becomes that row only when its call id is a `request_user_input`
  call's found in the records before it (any page or read); another
  interrupted call (Codex's `wait` on a command) gets no row.
  The answers used to be dropped with the tool results. A question row
  nothing follows is waiting for the user.

### Fixed

- claude (2.1.322 to 2.1.325) runs AskUserQuestion through its
  permission flow: its `PermissionRequest` hook was registered as an
  approval ("Needs approval: AskUserQuestion"), held until the turn moved
  on, and the `permission_prompt` notification that follows marked the
  session `needs_approval`. A question tool's `PermissionRequest` now
  returns at once and registers nothing, and a notification while a
  question is pending changes nothing.

## 0.19.1

### Added

- omp's limit windows (omp の記録): when omp (oh-my-pi) is installed, the
  daemon runs `omp usage --history --json` every 2 minutes and `omp usage
  --json` while the app is in front (at most every 15 minutes), and
  records the Claude and Codex windows omp tells with source `omp_usage`
  — the week and a model's week (`seven_day_fable`) included, no
  five-hour window when the provider sends none. stagent never reads
  omp's tokens.

## 0.19.0

### Added

- A task's `scripts.setup` runs only when it is the source checkout's own
  or its content was approved for that checkout (ADR 0023). The script
  comes from the task's branch, a fork's PR included, so whoever made the
  PR could run anything on the host. A different one stops preparation
  before setup: the terminal shows the script, the task waits at stage
  `setup` with `setup_pending {script, hash}`, and the app's new
  `task.setup {id, hash, run}` runs it — approving that content (its
  SHA-256) for the checkout in `state/setup-approvals.json`, written by
  the daemon only, so the next task with it is not asked about — or skips
  it and starts the agent. A changed script is asked about again.
  `task.setup` and the waiting `task.await_setup` are refused to coding
  agents' process trees (ADR 0004) (#1546).
- `STAGENT_GIT_TIMEOUT_SCALE` in the login shell's environment (a
  positive number: `5` is five times as long) lengthens the new time
  limits of git and gh for a repository too large for them (LFS) (#1541).
- Usage (使用量): the daemon counts the tokens Claude Code spent on the
  host from its transcripts (sub-agent runs included) in the background
  and answers `usage.get {tz?, from?, to?}` with them by calendar day of
  the app's time zone × harness × model × project (input, output, cache
  reads, 5-minute and 1-hour cache writes, requests) and the 20
  conversations that spent the most. A streamed response counts once with
  its largest counts, lines a resumed conversation copied count once, the
  `<synthetic>` model and an unfinished last line do not count. Only what
  the transcripts gained is read: `state/usage-index.json` keeps how far
  each file was read and what it counted, so a restart reads nothing
  again; a file that shrank or was replaced is read again. Until the
  first scan since the start finishes `usage.get` says `scanning: true`;
  watchers get `usage.changed` when new usage was counted, at most every
  30 s. `usage.get` is served to coding agents' process trees.
  `stagent-bench -usage-mb` measures the scan (#1557). The scan merges
  every 4096 lines and keeps its progress when stopped, so a long file
  is never held whole.
  Codex, omp and pi are counted too (`counted`; #1558). Codex: each
  `token_count`'s `last_token_usage` from the rollouts in
  `<CODEX_HOME>/sessions` (older rollouts with only `total_token_usage`:
  the difference from the previous total, a total that went back being
  the new baseline), the cached input taken out of the input and counted
  as cache reads, the model of the `turn_context`; `info: null` lines are
  no requests. omp and pi: each assistant message's `usage`, its 1-hour
  cache writes, and the cost the agent wrote (`cost.total`), summed as
  the new `agent_cost` (US dollars) of `days[]` and `sessions[]`. Copilot
  CLI writes no input tokens and is not counted (#1558).
- `usage.report` (the statusLine relay, which runs under claude and so is
  served to coding agents) is taken only for a Claude configuration
  directory the manifest records the relay in, given as a clean absolute
  path, with bounded sizes, shares 0–100 and reset times within 8 days;
  it no longer carries `harness` and `source`. ADR 0004 states this
  exception. A measurement older than the one kept for the same window
  no longer replaces it (a restarted daemon re-reading an old rollout).
  `CLAUDE_CONFIG_DIR` with a trailing `/` is the same account. A private
  API call in flight when the key is turned off records nothing. The
  100% notification reads "100% used · resets at …", and the weekly
  window of a model is titled "Claude Week (Opus)" (#1556).
- Limit windows (上限の枠): `stagent integrate --statusline` makes Claude
  Code's statusLine `stagent statusline claude` in `~/.claude/settings.json`
  and `$CLAUDE_CONFIG_DIR/settings.json`, keeping the user's statusLine in
  the manifest (its other keys stay in place). The relay runs that
  statusLine with the same input and environment and returns its output
  and exit code (nothing without one), and sends the input's
  `rate_limits` to the daemon as `usage.report` — at most every 15 s per
  session (marks in `state/statusline/`), a 100 ms connect at most, never
  holding the statusLine back or starting a daemon. The daemon keeps the
  5-hour and 7-day windows per configuration directory in
  `state/usage-limits.json` (share, reset time, source `statusline`,
  measured time; a lower share of the same window and an older window
  are dropped, a missing window keeps its value) and returns them in
  `usage.get`'s new `limits[]`; a window past its reset comes back as
  `reset: true` without its share, and a change sends `usage.changed`.
  `--remove statusline` and `uninstall --level unhook` put the user's
  statusLine back byte for byte; one the user put in place of the relay is
  left alone, and `doctor`'s new `statusline` (`installed`, `replaced`,
  `user_status_line`, `files[]`) and `problems` report that the limit
  windows cannot be measured until the next `--statusline` relays it.
  Changes of two integrations to one file in one run (Claude's hooks and
  statusLine) no longer overwrite each other (#1559).
- Usage counts long prompts apart, for long-context prices (推定コスト in
  the app): each `days[]` row gains `long_context[]`, the part of the row
  whose requests had a prompt (input + cache reads + cache writes) over
  100K, 200K and 272K tokens, one entry per threshold with any. The
  thresholds are fixed in stagent; the app keeps the price table. The
  index's version went up, so every transcript is read again once
  (#1561).
- Codex's limit windows: the usage scan reads the `rate_limits` of the
  rollouts' `token_count` events (also `info: null` ones) — `primary` and
  `secondary`, each with `used_percent` (or `used_percentage`), the reset
  (`resets_at` in unix seconds, or `resets_in_seconds` from the event) and
  the length (`window_minutes` or `limit_window_seconds`): 300 minutes
  (±1) is `five_hour`, 10080 (±1) `seven_day`, another length
  `<minutes>m`, no length primary 5 hours and secondary weekly. Per
  `CODEX_HOME`, the newest event of all rollouts gives the account's
  windows (source `codex_rollout`, `measured_at` the event time) under
  the same rules as the statusLine's; a line with null or empty
  `rate_limits` changes nothing. Accounts in `limits[]` gain `plan`
  (Codex `plan_type`). The usage index version goes to 4, so every
  transcript is read once again (#1560).
- Limit window notifications (reason `usage_limit`): whenever a window's
  value is taken and at every usage scan, a window passing 80% is
  notified once (level `warn`) and passing 100% once (level `error`, new)
  per window and reset time, and a window that reached 100% once more
  when it resets (`info`); values measured more than an hour before are
  not compared, and what was notified is kept in
  `state/usage-alerts.json`, so a restart notifies nothing again. Title
  `Claude 5h` (pushes `<label> · Claude 5h`), body a fixed phrase with the
  reset time ("80% used · resets at 14:20"); the event carries `harness`,
  `window` and `resets_at`. New `notify.reasons.usage_limit` (default
  true); ntfy's sequence ID is the window and its reset time, links carry
  `u=<harness>` (the app's usage screen), level `error` pushes urgent on
  ntfy and red on Discord, and a digest takes the most serious level of
  what it folds (#1562).
- The private API (非公開 API) for the limit windows, off by default:
  `config.json`'s `usage.private_api.{claude,codex}` (set with
  `config.set`, refused to agents) makes the daemon also call Claude's
  `/api/oauth/usage` (token from the macOS Keychain item `Claude
  Code-credentials[-<sha256 of CLAUDE_CONFIG_DIR, 8 digits>]`, else
  `.credentials.json`) and Codex's `wham/usage` (`auth.json`), only while
  the app watches in the foreground, at most once per 15 minutes, or when
  the usage screen opens (`usage.get` `refresh_limits`) 5 minutes after
  the last call. Values are recorded with source `private_api` (Claude's
  weekly windows of a model `seven_day_<model>` and `extra_usage` too).
  Failures wait 30 s × 2^n up to 15 minutes, a 429 its `Retry-After`, a
  401/403 or a missing token an hour, and become each window's `error`
  (`{code, message, at, retry_at}`) in `usage.get`, the last value kept.
  Tokens are read only: never refreshed, written, logged or shown in
  `doctor` (#1563).

### Changed

- `task.remove` and `worktree.remove` delete a squash- or rebase-merged
  branch without gh too: when `git branch -d` refuses, git looks for the
  branch's changes in the task's `base` or the default branch (`git
  merge-tree --write-tree`; when the base changed the same lines since,
  `git cherry`, or the base's commit that touched exactly the branch's
  files), fetching the bases — only them: `git fetch origin <base>` of
  the task's `base` and the default branch — when neither git nor gh
  finds it merged, so a merge done on GitHub is seen without gh. A
  branch on GitHub with no gh, on another forge, or offline but merged
  locally goes; one with a commit after the merge stays, named in
  `kept_branch`. A git before 2.38 decides as before (`git branch -d`,
  then gh). Remote branches are still never pushed or deleted, and the
  task's own branch is never fetched (#1544).
- `worktree.list`'s `merged` is the same check, against the task's
  `base` for a task's worktree, so the worktree screen's merged mark and
  its select merged and clean pick what the removal would delete. It
  writes nothing to the repository: merge-tree's objects go to a
  temporary object directory (#1544).
- `worktree.remove` of a locked worktree is `refused`, its dry run
  listing the refusal `locked`, as `task.remove`'s; it was `bad_request`.
  Another tool's half-made worktree, whose `git worktree add` may still
  be at work, is refused the same way. An app before 0.19.0 shows either
  as the host's message (#1543).

### Fixed

- A branch found merged is deleted only at the commit that was checked
  (`git update-ref -d refs/heads/<branch> <commit>`), and never while it
  is checked out in a worktree: one that moved in the meantime stays,
  named in `kept_branch`. `git branch -D` deleted it at whatever commit
  it had reached (#1544).
- Cleaning up a `missing` task handles its branch as every removal does,
  deleting it when no commit would be lost and otherwise naming it in
  `kept_branch`; a task whose source checkout is gone names its branch
  as kept. Both left the branch without a word (#1544).
- 片付け's confirm no longer misses what git settings or submodules hide,
  and no longer takes the index lock (#1543). `task.remove`'s and
  `worktree.remove`'s `changes` (and `worktree.list`'s count) run `git
  status --untracked-files=all --ignore-submodules=none` with
  `GIT_OPTIONAL_LOCKS=0`: new files count with
  `status.showUntrackedFiles=no`, each listed, and changes inside a
  submodule count whatever its ignore setting. A worktree with
  submodules, which `git worktree remove` refuses, and a task's worktree
  the user locked are refused before any session stops, listed in the dry
  run as the new refusal kinds `submodules` and `locked`; they failed on
  git's error after the sessions had stopped.
- A `missing` task is `ready` again once its worktree is back: on
  `task.list` (and so on `task.create` of it) the daemon finds the
  worktree directory there with its `.git` and `git worktree list` of the
  source checkout still listing it. A task went missing while an external
  volume was unplugged or a network folder was out of sight, and stayed
  so for good. One git no longer lists stays missing, and cleaning up a
  missing task is unchanged (#1545).
- Unregistering a worktree whose directory is gone touches that worktree
  alone: `task.remove` of a missing task (and the worktree screen's
  `worktree.remove` of its worktree), its `worktree` stage, and preparing
  a task again run `git worktree remove <worktree>` instead of `git
  worktree prune` on the whole repository. Pruning also unregistered the
  repository's other worktrees on a volume taken away at the time (a
  task's or another tool's, such as Orca's), which did not come back as
  worktrees once the volume was back. Locked worktrees are never touched.
  A git before 2.18, which cannot remove a worktree whose directory is
  gone, still prunes (#1542).
- A task's worktree a killed `git worktree add` left half made (the
  preparing session stopped by 片付け, a crash, power lost: no files,
  locked with reason `initializing`) no longer blocks the task (#1539).
  `task.create` again removes it (`git worktree remove -f -f`) and adds
  the worktree anew, where it took it as it was and got the task ready
  with no files; `task.remove` takes it without `force` or archive, where
  git refused the locked worktree; `worktree.list` shows it unlocked and
  without changes, and `worktree.remove` removes it as the task's. Never
  while the task's preparing session is alive. Another tool's half-made
  worktree and a worktree the user locked stay untouched. stagent runs
  its own `git worktree add` in the C locale (`LC_ALL=C`, no `LANGUAGE`),
  so the add's lock reason is `initializing` on a host in another
  language too: git translates it, and a half-made worktree was then
  taken for one the user locked, blocking the task as before.
- A worktree that holds other worktrees git lists (`claude --worktree`'s
  `.claude/worktrees/*`) is no longer removed: `task.remove` and
  `worktree.remove` refuse it with the new error `refused`, whatever
  `force` and `stop_sessions` say, so an app that skips the dry run is
  refused too, and `stagent task remove` checks again before archive.
  Their dry runs list it in the new `refusals[]` (`{kind:
  "nested_worktrees", paths}`), the reasons no flag overrides, and
  `worktree.list` gives each worktree its `refusals`. When the outer
  worktree ignored the inner one, `git worktree remove`, even without
  `--force`, deleted it with the inner worktree and its uncommitted
  changes, and the dry run showed none of it. Once the inner worktrees are
  removed the outer one is cleaned up as before (#1538). `worktree.list`'s
  `refusals` carry every kind the dry run lists (`submodules` and
  `locked` too, from the same check), so the app's select merged and
  clean no longer picks a worktree that would be refused (#1543). A
  refusal `stagent task remove` finds after the bridge's check (the
  worktree locked while the sessions stopped) is answered `refused` too,
  not `internal`.
- Preparing and removing a task no longer wait for good on a git or gh
  that does not answer (0.18.1 stayed at `fetch` behind a macOS
  permission prompt). As Orca does, each command that can hang has a time
  limit: 120 s for `git fetch`, `gh issue develop`, `gh pr checkout` and
  the `gh pr view` asking whether a removed branch's pull request was
  merged, 180 s for `git worktree add`, 30 s for the `git status` before a
  removal. A fetch over its limit is skipped, with a line in the terminal
  saying so; `gh pr checkout` and `git worktree add` fail their stage
  ("timed out after …"), and `task.create` prepares the task again; the
  `git status` fails the removal before anything is removed.
  `scripts.setup` and `scripts.archive` have no limit: the terminal shows
  them and ^C stops them. A git command that fails because another git
  in the repository holds a lock (`index.lock`, …) runs again after 50,
  150 and 400 ms (#1541).
- 片付け finishes when the app's SSH connection drops in the middle of
  it. Without `scripts.archive` the bridge removed the worktree itself, so
  the connection closing stopped git halfway, the failure never reached
  the daemon and the task stayed `removing` — `task.remove` again `busy`
  — until the daemon restarted. Now every removal, a missing task's
  included (`--missing`), runs `stagent task remove` in a session of the
  source checkout, as one with archive did (ADR 0006): the worktree, the
  branch and the record go even after the
  bridge has exited, and an app that connects again gets `task.removed`
  with the kept branch. The daemon knows who carries a removal on — the
  bridge's connection while it stops the task's sessions, then that
  session (`task.progress` with `session_id`) — and takes the task back
  to `ready` (`error: "interrupted"`) as soon as it goes, so it can be
  removed again without a restart. `worktree.remove` of a worktree no
  task has runs the same way, in a session running `stagent task
  remove-worktree`. The empty `<worktree folder>/<repo name>` a
  `worktree.remove` leaves (`removed_parent`) is removed in that session
  too, so it no longer stays behind when the connection drops (#1540).

## 0.18.4

### Fixed

- `task.remove` of a task whose source checkout and worktree were both
  removed by hand only forgets its record, in any state. It ran the
  worktree stage in the missing source checkout and failed with `git
  worktree list --porcelain: chdir …: no such file or directory`, so such
  a task (one that had failed, typically) could never be cleaned up. A
  task whose worktree is still there without its source checkout is not
  touched.

## 0.18.3

### Fixed

- A raw client that attaches again with `since` resumes after a size
  change too. The holder answered with a snapshot whenever the session
  had been resized at or after `since`, even with nothing missed: the app
  resizes the session when the keyboard comes up or goes away, so coming
  back from the background often found the session resized and lost the
  byte-exact resume. The missed bytes are the ones the client would have
  received had it stayed attached, across the same resize (#1247).
  Sessions started before the update keep their old holder until they
  are opened again.

## 0.18.2

### Fixed

- A kept shell answers a program's DECRQM query for synchronized output
  (`CSI ? 2026 $ p`) as supported (reset, or set while the program has it
  on), also after RIS. The holder's emulator answers terminal queries while
  no local terminal does, and it reported the mode as not recognised, so a
  program that wraps large redraws in it wrote them bare: omp redraws its
  whole transcript (hundreds of KB) on every resize, and the app painted
  that redraw as it arrived, racing from the top of the transcript to its
  end whenever the keyboard came up. The raw stream carries the markers to
  the client, which honours them.

## 0.18.1

### Changed

- The macOS binaries are signed with Developer ID (identifier
  `com.obutora.stagent`) instead of the Go linker's ad-hoc signature.
  macOS kept a privacy permission given to an ad-hoc signed stagent (Full
  Disk Access, files on a removable volume) only for those exact bytes, so
  each update lost it: a session the GUI login session starts (a task's
  first session, `session.spawn`) then hung on the permission prompt as
  soon as it touched an external volume, and a task there stayed at
  `1/6 fetch` with no stage reported. Give the permission once more after
  this update; later updates keep it. `scripts/release.sh` signs them
  (`STAGENT_SIGN_KEY`, `STAGENT_SIGN_CERT`; required by `--publish`) and
  checks a rebuild against them with both signatures replaced by the same
  ad-hoc one.

## 0.18.0

### Added

- Worktrees (capability `worktrees`, every OS): the bridge lists every
  linked worktree git knows on the host, a task's or not (Orca's, `claude
  --worktree`'s, made by hand), and the other folders left in the
  worktree folder (`<folder>/*` and `<folder>/<repo name>/*` that are no
  worktree), and removes them one at a time. Repositories are found from
  `worktree_repos`, the task records, the worktree folder, the watch
  folders' worktrees and the sessions' working directories; a worktree
  inside another checkout (`.claude/worktrees/…`) is its repository's
  too (#1122).
- Bridge methods `worktree.list` (each worktree's branch, head, missing,
  locked and its reason, task, live sessions, uncommitted changes,
  unpushed commits and whether git sees it merged into the default
  branch; it never prunes and `git status` takes no optional lock),
  `worktree.sizes` (disk usage — Unix `st_blocks`, a file linked twice
  once; Windows the file sizes —, links and junctions never followed, a
  worktree inside another not counted in it; newest modification time;
  the total of worktrees and folders), `worktree.prs` (`gh pr view` of
  each branch of a repository with a github.com remote, a PR task's by
  its number; `merged` when the pull request was merged at the
  worktree's own commit), `worktree.watch` (add or remove a watched
  folder) and `worktree.remove`
  (a task's worktree is `task.remove`; another one goes by the same
  rules without archive — `not_clean`, `busy`, `stop_sessions`, the
  branch kept and named unless nothing is lost, never the remote; a
  folder is deleted, its dry run giving its size and largest entries;
  then an empty `<folder>/<repo name>`). The source checkout and a
  locked worktree are never removed. `worktree.watch` and
  `worktree.remove` are refused to coding agents' process trees. Each
  kind has a bridge queue of its own; `worktree.remove` shares
  `task.remove`'s (#1122).
- `config.json` gains `worktree_watch` (watched folders; `config.set`
  expands `~`, requires absolute paths, cleans and dedupes them) and
  `worktree_repos` (the source checkouts `worktree.list` found, written
  by the bridge through `config.set` when they change; one that is gone
  is dropped) (#1122).

### Changed

- `task.remove` falls back to `git worktree prune` when a git before
  2.18 cannot remove a worktree whose directory is gone.

## 0.17.0

### Added

- Schedules (定期実行, capability `schedules`, Linux and macOS; the daemon
  answers `schedule.*` `unsupported` on any other OS): the daemon runs a
  command (`kind: "command"`, `$SHELL -c` in the schedule's directory) or
  a coding agent (`kind: "agent"`) at the times a schedule names, each run
  a detached holder session (`stagent run --detached --schedule <id> --run
  <run_id>`, 120×40) whose `Session` has `schedule_id` and `run_id` and
  belongs to no task. Schedules live in `state/schedules.json`, each one's
  runs in `state/schedule-runs/<id>.jsonl`, both keeping the members a
  later stagent adds (#1091).
- Schedule methods on the daemon, forwarded by the bridge:
  `schedule.list`, `schedule.runs`, `schedule.preview` (what a run would
  execute, in which directory and what it is — `cwd_kind`, `task_id` —,
  the next three times and warnings, nothing saved), `schedule.output`,
  and `schedule.create`, `schedule.update` (a running run goes on as it
  started; the later of two changes wins), `schedule.pause` /
  `schedule.resume`, `schedule.run_now` (`trigger: now`, paused or not;
  `busy` while the previous run runs) and `schedule.remove` (with
  `stop_run` the running run is hung up, killed 5 s later, and neither
  notified nor counted as a failure), these five refused to coding agents'
  process trees. Watchers get `schedule.changed {id, entry?}` whenever a
  schedule or its newest run changes (#1092).
- Times: `when` is `daily`, `weekdays`, `weekly`, every N `hours`, `once`
  (a date and time; then no next time) or `cron` (a five-field
  expression with lists, ranges, steps and names; `bad_request` says what
  is wrong), on the wall clock of the schedule's own IANA `tz`, not the
  host's. On a daylight saving day each wall-clock time runs at most
  once: a skipped one at the time it turns into, a repeated one the first
  time. The daemon compares the wall clock with each schedule's next time
  every 30 s (not one long timer, which may not advance while the machine
  sleeps) and keeps the last time it dealt with (`last_at`): the times
  missed while the host slept, was off or the daemon was not running run
  once, as the newest of them, with `trigger: late` when over a minute
  after it, and a time is never run twice. A time that comes while the
  previous run still runs is recorded `skipped_overlap`; a once schedule
  whose time passes while paused, `skipped_paused`. The daemon gives each
  time with its `tz`'s UTC offset (`tz_offset`, `next_offset`,
  `next_offsets`) for the app to show, and `host_clock` when the host's
  own clock differs from the schedule's (#1093, #1097).
- Agent schedules: claude, codex or omp with a prompt, with one of three
  permissions — `read` (the default), `write` (change files in the
  directory) or `all` (anything, without asking) — mapped to each agent's
  own flags (claude `--permission-mode manual` / `acceptEdits` /
  `bypassPermissions` with `--permission-prompts none`, codex `--sandbox
  read-only` / `workspace-write` /
  `--dangerously-bypass-approvals-and-sandbox`, omp
  `--approval-mode=always-ask` / `write` / `yolo`; omp's `write` was
  measured to allow its write and edit tools outside the directory too,
  and no `bash`). A run starts the agent non-interactively with JSON
  output (`claude -p --output-format json`, `codex exec --json`, adding
  `--skip-git-repo-check` outside Git, `omp -p --mode json`, adding
  `--allow-home` in the home directory) under the new `stagent schedule
  agent` wrapper, which shows that JSON on the terminal as text and
  judges the run: `succeeded`, `denied` (it went to its end but
  operations were refused; `denials`) or `failed`, by the exit code alone
  with `unjudged` when the output is not that JSON. A run records the
  agent's `conversation_id` and its last reply; its session handles no
  approvals and raises no needs_approval, waiting_input or turn_complete
  notification. `schedule.preview` warns `codex_outside_git` and
  `writes_checkout` (#1096).
- Time limit, retries and stopping after failures, for command and agent
  schedules alike: `timeout_min` (default 60, `0` none) sends a run still
  running at it `terminate`, `kill` 10 s later, and records `timed_out`;
  `retries` (0–3) runs a `failed` or `timed_out` run again
  `retry_delay_min` (default 5) minutes after it ended, as a new try in
  the same run (`retry`, `retries`, `tries`; the entry's `retry_at` while
  it waits; not while the schedule is paused, and a daemon started again
  waits again), dropped when the next time, `run_now` or pausing comes
  first; `stop_after_failures` pauses the schedule when that many of its
  times in a row failed, retries included (`failed_in_row`,
  `auto_stopped`, the run's `auto_stopped`; `schedule.resume` clears
  them) (#1095).
- Runs and their output: a run is one line per time (the newest 200 per
  schedule) with its tries; a command's exit code 0 `succeeded`, else
  `failed`, `undetermined` when it was running while the daemon was not.
  `schedule.output {id, run_id, session_id?, before?, max_bytes?}` reads
  a try's output from the disk after its holder exited, as
  `session.scrollback` answers, or `gone: true` once it is no longer
  kept; coding agents may read it. Each try keeps a `summary` (a
  command's last 50 lines as plain text, an agent's last reply; 8 KiB at
  most). Retention keeps the output of each schedule's newest 5 runs past
  `scrollback_days`; they still count toward `scrollback_total_mib`
  (#1094).
- Notifications of schedules: `notify.reasons.schedule` (default on) and
  each schedule's `notify` (`problems` — the default —, `always`,
  `off`). The last result of a time (its retries done) is notified with
  reason `schedule`, a fixed phrase as its body and `schedule_id` /
  `run_id`; under `problems` only the first of problems in a row and the
  stop after failures, then "fixed" once a run succeeds. The
  notifications of a schedule replace one another (ntfy sequence ID
  `schedule_<id>`, the chat message), and their links carry `sc=` and
  `r=`. A run's session does not notify `exited` (#1102).
- Schedules on a Mac nobody is logged in to: a run whose holder could not
  start in the GUI login session records `outside_gui: true`, and an
  agent run that failed because claude could not log in records
  `auth_failed: true`. On a macOS host `schedule.preview` of a claude
  schedule warns `claude_gui_login` when there is no
  `~/.claude/.credentials.json`. The README says what
  `CLAUDE_CODE_OAUTH_TOKEN` and `ANTHROPIC_API_KEY` would cost instead
  (#1099).
- A run starts with the login shell's environment taken right before it
  (5 s in all, the daemon's own environment when that fails); the
  bridge's capture for `session.spawn` and `task.create` gives each of
  its two tries 5 s, 10 s in all. Both use the same capture.

## 0.16.0

### Added

- Pi (`pi`, earendil-works/pi) is a harness (`pi`): `stagent integrate
  --harness pi` writes an extension to Pi's agent directory
  (`$PI_CODING_AGENT_DIR`, `~` expanded, else `~/.pi/agent`) under
  `extensions/ssh-term-stagent.ts` that runs `stagent hook pi` on
  `session_start`, `before_agent_start` (the prompt), `agent_settled` (the
  end of the turn) and `session_shutdown`, and `--remove pi` / `uninstall
  --level unhook` delete it, also where the manifest recorded it under an
  earlier `PI_CODING_AGENT_DIR`; doctor reports Pi; a new note
  `pi_restart` when the extension changes. The extension stays silent
  without a terminal UI, with `-p` / `--print` or `--mode json` / `rpc`
  (also `--mode=…`) among Pi's arguments (Pi reports a UI in rpc mode),
  and in a pi that Pi's bash tool started (`PI_SESSION_ID`), so a nested
  Pi is not counted twice. Pi's process is recognized by its title `pi`
  and by its npm packages (`@earendil-works/pi-coding-agent`,
  `@mariozechner/pi-coding-agent`); its conversations (session format v3
  under `sessions/`) are listed, titled by `session_info` or the first
  prompt, read and followed; the shell wrapper wraps `pi` and leaves
  `-p` / `--print`, `--mode` other than `text`, `--no-session` and its
  package and account commands alone. Its hooks carry Pi's arguments
  (`argv`): Pi's process title hides them from the process table, and
  `parent_batch` is judged from them (#1112).
- GitHub Copilot CLI (`copilot`) is a harness (`copilot`): `stagent
  integrate --harness copilot` writes `$COPILOT_HOME/hooks/ssh-term-stagent.json`
  (default `~/.copilot/hooks/`), whose hooks run `stagent hook copilot
  <event>` from bash and from PowerShell for `SessionStart`, `SessionEnd`,
  `UserPromptSubmit`, `Stop`, `Notification` and `PermissionRequest`
  (PascalCase names: Copilot CLI then sends Claude Code's snake_case
  payload; `stagent hook copilot` also adds `session_id`,
  `transcript_path`, `tool_name`, `tool_input` from camelCase payloads);
  `--remove copilot` / `uninstall --level unhook` delete it, also where
  the manifest recorded it under an earlier `COPILOT_HOME`; doctor
  reports Copilot CLI; a new note `copilot_restart`. Its PermissionRequest
  hook returns at once and registers nothing (Copilot CLI runs it before
  its own permission checks); the `permission_prompt` notification
  registers the approval, named by the tool the latest permission check
  named, and the holder watches Copilot CLI's boxed menu like Codex's.
  Copilot CLI's notices of background work (`shell_completed`,
  `shell_detached_completed`, `agent_completed`, `agent_idle`) set no
  state. Its process is recognized by name (the native binary, also under
  its npm launcher) and npm package (`@github/copilot`); its conversations
  (`session-state/<id>/events.jsonl`) are listed, titled by
  `workspace.yaml`'s `name`, else `summary`, else the first prompt, read
  (records of unknown types and lines that do not parse are skipped) and
  followed (an open file of the session directory, `--resume[=]<id>`,
  `-r`, `--session-id`); the shell wrapper wraps `copilot` and leaves
  `-p` / `--prompt[=…]`, `--acp` and its subcommands alone (#1113).
- `holder.prompt_watch` gains `harness` (with `on`): the harness whose
  menu the approval brings, so Copilot CLI's menu (claude's `❯` cursor, in
  a box) is read as Copilot CLI draws it. Without it every harness's menus
  are looked for (#1113).

### Changed

- A user message whose content is a plain string (Pi) is read in omp's
  transcript format too (#1112).
- `omp_restart` is noted only when `integrate` changes the omp extension,
  not on every `integrate --harness omp`.

## 0.15.0

### Added

- `Session` gains `command_harness` (always present): the harness the
  session's command runs by itself (`claude`, `codex`, `omp` or `other`),
  judged from `command` as `harness` starts out. It stays `other` for a
  kept shell while hooks set `harness` to an agent running inside it, so
  the app tells "an agent inside a shell" without judging the command
  itself (#1109).

### Changed

- The harnesses stagent knows are listed in one place, the harness
  registry, and every list and judgement of them (`stagent integrate
  --harness` / `--remove`, doctor, the shell wrapper's functions and its
  rule for non-interactive runs, transcript roots, process recognition)
  is built from it. One judgement tells a program's harness for a
  session's command and for a process alike, so a session whose command
  is Codex's native binary (`codex-x86_64-…`, `codex-aarch64-…`) is now
  `codex`, as its process already was. The shell wrapper's scripts are
  generated from the registry: their text changes (the batch functions
  get one branch per command, the comments name no harness) but they
  wrap and leave alone the same runs; `stagent integrate
  --shell-wrapper` offers to rewrite an installed block (#1109).

## 0.14.0

### Added

- Tasks: a task can be tied to a name instead of an Issue or PR (`kind:
  name`, `Task.name`): a worktree on a branch of that name (or the app's)
  made from the base without gh, with the same copied files, shared
  directories, setup and 片付け as an issue's. Its key is the checkout
  and the name (an issue's number never matches it); it is never
  `in_place`. `task.create` and `task.register` gain `name`;
  `task.create` refuses an invalid name, a missing `worktree_folder` and
  a place that is a non-empty directory (`bad_request`). `task.preview`
  gains `name?` and `branch?` and answers `name_problem` (`invalid`,
  `task`, `folder`, `branch` or `no_folder`) while the app's name is
  typed. A push about a named task's session puts its name where an
  issue's `#N` goes (#877).
- `config.json` gains `worktree_folder`, the worktree folder (worktree
  の置き場): named tasks go in `<folder>/<checkout name>/<name>`, and
  with it set Issue and PR tasks in `<folder>/<checkout
  name>/<number>-<slug>` instead of next to the checkout. `config.set`
  expands a leading `~` with the host's home and refuses a path that is
  not absolute (#877).

### Fixed

- Host screen, Android: on Linux without `$XDG_RUNTIME_DIR` (an SSH
  session in a container without logind, `su`), the emulator's discovery
  file is also read where the emulator falls back to when `/run/user/<uid>`
  does not exist: `avd/running` in its user directory (`~/.android`, or
  `$ANDROID_EMULATOR_HOME`, `$ANDROID_PREFS_ROOT`, `$ANDROID_SDK_HOME` as
  the emulator takes them). Such an emulator was listed `no_grpc` and
  `host_screen.start` answered `unavailable` (#705).

## 0.13.0

### Added

- Host screen: an iOS simulator takes `text` of any script, Japanese
  included (it took ASCII only and answered other text `unsupported`;
  #649, #665). The text is put on the simulator's clipboard (`xcrun
  simctl pbcopy`) and pasted by what the app in front may do, read
  (never written) from the simulator's TCC.db: an app allowed to paste
  from other apps gets ⌘V, and keys (the Return of `enter`, the next
  text) wait 3 s after it, while iOS drops them under its "pasted from"
  banner; otherwise ASCII is typed after the 英数 key (LANG2), and other
  text is pasted with the edit menu's Paste, opened by tapping the user's
  cursor (`text` gains `x?`, `y?`). An app that never asked first gets a
  ⌘V iOS refuses, which shows its 「ほかのアプリからペースト」 in Settings.
  `host_screen.input` answers such a text `{via: "cmd_v" | "edit_menu" |
  "keys", app?}`; without the edit menu's Paste it fails with the new
  error `paste_by_hand`, the text left on the clipboard. The companion
  gains `accessibility_info` and `list_apps` in stagent's subset of
  idb.proto.

### Fixed

- Host screen, Android: the discovery file an emulator leaves behind
  when it stops (`avd/running/pid_<pid>.ini`) is no longer read once its
  `<pid>` is no running process (signal 0 on Linux and macOS, the
  process's handle on Windows; the file is left as it is). An emulator
  started with `-port` only on the serial of such a file was listed
  `connectable: true` with the file's gRPC port, and `host_screen.start`
  answered `{}`, then `gone` for good; it is now `no_grpc`. `start` of
  an emulator whose gRPC does not answer while `adb devices` lists its
  serial is `unavailable` (`no_grpc`) instead of `{}` and `gone`; one
  adb does not list still waits for its AVD to run again (#679).

## 0.12.0

### Added

- `host_screen.list`: on a host where stagent runs in Windows' WSL, the
  `browser` and `android` sections have `note: {code: "wsl", message}`
  (`Section<T>` gains `note?`), since the browsers and emulators on the
  Windows side are not visible from WSL (#675).
- Host screen: an Android emulator or iOS simulator that stops no longer
  ends the stream. After `state: "gone"` stagent looks for it every 3
  seconds and, once it runs again, connects anew and sends `state:
  "live"` and frames in the same tab: an emulator by its AVD on any
  serial (`Target` has `avd`; `grpc.port` and `grpc.token` read again),
  a simulator by its `udid` (its companion started again). `start` of
  one that is not running answers `{}` and sends `gone`, then waits the
  same way; so does an iOS `start` while simctl fails to list (a
  timeout, say), which was `not_found`. Only no Xcode is still
  `not_found` (#662).
- Host screen: `host_screen.pause` and `host_screen.resume` (no params,
  `{}`) stop and restart capturing while the app does not show the tab
  (another tab, the app in the background, the screen off; #634).
  `pause` drops the frame kept and stops the target's capture: a
  browser's `Page.stopScreencast` (its WebSocket stays open), an Android
  emulator's `streamScreenshot` cut, an iOS simulator's MJPEG video
  stream closed (the companion kept, asked `describe` every 5/3 s so it
  does not shut down idle). `resume` sends one full frame at once, then
  streams again. Like `ack`, both are answered at once, never behind a
  slow `input`; without a stream → `bad_request`; `pause` while paused
  and `resume` while not paused → `{}`. Acks are answered while paused
  (#651).

### Changed

- `host_screen.input` on an Android emulator pastes every `text`, ASCII
  too (gRPC `setClipboard`, then `KEYCODE_PASTE`), instead of `adb shell
  input text`, which a Japanese Gboard typed as romaji to kana ("wifi
  test" became "ウィフぃてｓｔ"). `enter` alone sends only `KEYCODE_ENTER`
  and leaves the clipboard alone (#672).
- Host screen: an Android emulator's image with the same pixels as the
  last one is dropped before JPEG encoding, so a still display sends no
  frame (the emulator sends about 20 a second); an iOS simulator's MJPEG
  is quality 0.5 (was 0.7) at scale 0.5 and `fps` 0 (#662).
- Host screen: at most 10 frames a second are sent. A frame captured
  within 100 ms of the last one sent waits in the place that keeps the
  newest frame (the one used while two frames wait for their ack), and
  is sent once 100 ms passed (#651).

### Fixed

- Host screen, Android: an `emulator-<port>` that `adb devices` shows
  `offline` without a discovery file (any process listening on an odd
  port of 5555–5585) is no longer listed as a `no_grpc` emulator, nor
  asked `emu avd name` (which held `host_screen.list` up ~2 s);
  `host_screen.start` finds no emulator there. Booting emulators (offline
  with a file) and ones without a file in the `device` state are still
  listed (#673).
- `host_screen.list` lists browsers on Linux (WSL too): Chromium writes
  its command line over its arguments as one space-joined string, so no
  browser's `--remote-debugging-port` / `--remote-debugging-pipe` was
  found and none was listed. Such a command line is now read for its
  executable and switches (split at ` --`; a `--user-data-dir` with
  spaces is found, child processes with `--type=` are still left out);
  NUL-separated command lines read as before (#671).

## 0.11.0

### Added

- Host screen (ホストの画面, ADR 0008): `host_screen.list`,
  `host_screen.start`, `host_screen.ack`, `host_screen.stop` and the
  notifications `host_screen.frame` and `host_screen.state` show a page of
  a browser an agent drives in an app tab, over the tab's own bridge. The
  browsers listed are the user's Chromium-family browsers started with
  `--remote-debugging-port` (`0` read from `DevToolsActivePort`), each
  port checked with `/json/version`, with their page targets and the tool
  told by the profile path. A page is shown with one
  `Page.captureScreenshot` and then `Page.startScreencast` (JPEG, quality
  70); at most two frames wait for the app's ack, of the frames taken
  meanwhile only the newest is kept, and a stalled app gets the
  screencast paused and resumed with a full frame. Served to bridges
  under a coding agent too (#640).
- `host_screen.list`: a browser started with `--remote-debugging-pipe`
  only is listed with `connectable: false` and `reason: "pipe_only"`
  (with its tool), and `cdp_ports` names ports on 127.0.0.1 by hand: each
  that answers `/json/version` as CDP is listed with `manual: true`, in
  one item with a browser found on the same port; a port outside 1–65535
  is `bad_request` (#642).
- Host screen: Android emulators. `host_screen.list` has an `android`
  section: the emulators of `adb devices -l` (never a physical device),
  matched by serial with the files they advertise their gRPC port in
  (`avd/running/pid_<pid>.ini`), with the AVD name; one without gRPC
  (started with `-port` only) is `connectable: false`, `reason:
  "no_grpc"`, and a host without adb gets `missing: {code:
  "adb_not_found"}`. `host_screen.start {target: {kind: "android",
  serial}}` shows the emulator through its gRPC `streamScreenshot`
  (Bearer `grpc.token`, RGB888 at half resolution, encoded to JPEG
  quality 70); `width` and `height` are the display's px and swap when
  it turns, and a stopped emulator sends `state: "gone"` (#643).
- Host screen of an iOS simulator (macOS only, capability
  `host_screen_ios`): `host_screen.list` has an `ios` section with the
  booted iOS simulators (`xcrun simctl`; `missing` `xcode_not_found`
  without Xcode, `simctl_failed` with simctl's error as the message when
  it fails or runs out of time, a simulator `companion_not_found` without
  idb_companion), and `host_screen.start {target: {kind: "ios", udid}}`
  shows one through an idb_companion started for the stream on a private
  Unix socket (no TCP port): its MJPEG `video_stream` (half resolution,
  quality 0.7, redrawn screens only), sized in points. The companion is
  stopped with the stream (`stop`, another `start`, the bridge exiting;
  `--idle-shutdown-time` should stagent die), and a simulator shut down
  sends `state: "gone"`. Other hosts answer `unsupported` (#645).
- `host_screen.input` operates the page shown: `tap`, `drag`, `scroll`,
  `text` and `navigate` (`back`, `forward`, `reload`, `url`), points as
  fractions of the frame turned into CSS px with the screencast's
  metadata (`deviceWidth`, `deviceHeight`, `offsetTop`,
  `pageScaleFactor`). A browser gets only `Input.*` (`insertText` for
  text in any script, an Enter key event for `enter`), `Page.navigate`,
  `Page.reload` and the history's `Page.getNavigationHistory` and
  `Page.navigateToHistoryEntry`; `key` is `unsupported`. Inputs
  run in order on `start`'s queue while acks are answered at once, so a
  slow input never stops the frames (#641).
- `host_screen.input` operates an Android emulator: `tap`, `drag` and
  `scroll` (one swipe from the cursor) through gRPC `sendTouch` in the
  display's px, turned back with the emulator's rotation; `key` `back`,
  `home`, `recents` through `adb shell input keyevent` (works with
  `hw.keyboard=no`, no gRPC `sendKey`); `text` through `adb shell input
  text` when printable ASCII, else gRPC `setClipboard` and
  `KEYCODE_PASTE`, with `KEYCODE_ENTER` for `enter`. `navigate` is
  `unsupported` (#644).
- `host_screen.input` operates an iOS simulator: `tap`, `drag`, `scroll`
  (one swipe from the cursor), `text` of ASCII and `key: "home"`, as HID
  events on the stream's idb_companion `hid` stream, kept open and
  reopened when the companion ends it (no program per input). Points are
  fractions of the frame in pt; text is typed as key presses of a US
  keyboard (Shift for capitals and the upper symbols), `enter` as Return.
  `back`, `recents`, `navigate` and text with a character other than
  ASCII (Japanese input is pending, #649) are `unsupported`. A drag cut
  short (the bridge ending) lifts its touch, and stopping the stream lets
  the companion perform what was sent (up to a second) before stopping
  it (#646).

## 0.10.1

### Fixed

- Windows: a task's shared directories (`worktree.sharedDirectories`) of a
  source checkout on a network share (a UNC path or a mapped drive) are
  no longer junctions. An administrator could make one there, but the
  share's server resolves it as its own path, so the copy stage said
  `linked` and the worktree's directory did not open. Such a directory is
  now a directory symbolic link, or copied with the one warning line when
  that cannot be made either (#531).
- `follow`: an omp chat showed the conversation of another agent in the
  same directory, the one the PC was just working in, while the terminal
  showed its own: an omp that has not written since it started (`omp -r`
  after picking a session, `omp -c`, a session resumed or switched to in
  omp, a new session before its first answer), and on macOS, where
  stagent cannot see open files, any omp once the other agent wrote last.
  The session omp records for the agent's terminal
  (`~/.omp/agent/terminal-sessions/`) now decides, and a new session not
  written yet shows no conversation instead of a guess.

## 0.10.0

### Added

- `github.status {items[{repo, kind, number, branch?}]}` (Windows,
  capability `github`) reports the state gh gives each issue or pull
  request (`OPEN`, `CLOSED`, `MERGED`), and for an issue with `branch`
  the state of that branch's pull request as `pr_state` (the answer
  echoing `branch`), so the app can
  mark tasks whose issue was closed or whose pull request was merged;
  `github.activity` only lists open ones. Items gh cannot answer are left
  out (#502).
- Tasks (タスク): an Issue or PR worked on in a worktree of a source
  checkout, or in the checkout itself (`in_place`). The daemon keeps them
  in `state/tasks.json` (mode 0600; only the daemon writes it, only
  `uninstall --level purge` removes it), keyed by the checkout's
  canonical path and the number. `task.list` answers every task in the
  order they were created, `watch` gains `tasks[]`, and `task.updated`
  (the whole `Task`) and `task.removed {id}` follow the changes. A `ready`
  task whose worktree directory is gone or that `git worktree list` no
  longer lists becomes `missing` on `task.list`; a `preparing` task whose
  prepared session ended or never registered becomes `failed` with
  `error: "interrupted"`, also after a daemon restart, and a task still
  `removing` when the daemon starts is `ready` with that error, keeping
  its `stage`. A change `tasks.json` cannot take is not made: the call
  answers `internal`. After a daemon restart the bridge's restored watch
  sends every task as `task.updated` and gone ones as `task.removed`
  (#502).
- `Session.task_id`: the daemon ties a session to the worktree task whose
  worktree holds its `cwd` (also live sessions, when the task is
  registered), and to an `in_place` task only its prepared session and
  sessions started with the new `session.spawn {task_id}` (#502).
- Local IPC for the bridge and `stagent task`: `task.register` (atomic by
  the key; a `failed` task is prepared again, another number's `in_place`
  task on the checkout is the new error `in_use`), `task.progress {id,
  stage, error?, session_id?}` and `task.forget {id}`, refused with
  `agent_refused` to a coding agent's process tree like `config.set`.
  `stop` on a task already `removing` is `busy`, so only one removal runs;
  stage `agent` with an error from the prepared session fails a `ready`
  task. Error codes `not_clean` and `busy` are reserved for `task.remove`
  (#502).
- Pushes of a session tied to a task are titled `<host> · #N <title>` on
  ntfy, the generic webhook and chat destinations; a digest of several is
  not (#502).
- `task.create` (bridge, spawn queue) creates a task and starts its first
  session: the daemon registers it (`{task, session?, existed}`: a `ready`
  task starts nothing, a `preparing` one answers its live prepared
  session, a `failed` one is prepared again), the bridge makes the empty
  directory `<parent of the checkout>/<checkout name>-<N>` and starts the
  session there (in the checkout itself for `in_place`), so its `cwd` is
  the task's place from the start. In it the internal `stagent task run
  <id> -- <command…>` fetches, makes the branch (an issue's `<N>-<slug>`
  or the given `branch`, linked with `gh issue develop`, made locally
  from `base` when gh fails; a PR's head branch with `gh pr checkout` in
  a detached worktree), adds or adopts the worktree, runs `orca.yaml`'s
  `scripts.setup` (login shell; on Windows a `.cmd` runner, or Git for
  Windows' bash for a `#!` script) and then becomes the agent, reporting
  each stage with `task.progress` and showing everything in the
  terminal. A failing stage leaves the task `failed` without an agent —
  also when the agent itself cannot be started after stage `agent`;
  `task.create` again carries on. An empty `command` opens a terminal.
  Refused with `agent_refused` to a coding agent's process tree (#502).
- A task's prepared session reports the harness of the command `stagent
  task run` runs (`Session.harness`), and a Codex there gets
  `--no-daemon` like any other (#502).
- A worktree task gets its files to copy and shared directories in the
  new `copy` stage of `stagent task run`, between `worktree` and `setup`:
  `orca.yaml`'s `worktree.sharedDirectories` of the source checkout that
  are gitignored are linked (a symbolic link; on Windows a junction, else
  a directory symbolic link; one inside another listed one goes with it),
  then the gitignored files the checkout's
  `.worktreeinclude` (Orca's rules: literal paths — a line with `*`, `?`
  or `[` is invalid —, at most 1,000, a file
  up to 256 KiB) and the app's patterns (`config.json`
  `repos.<checkout>.worktree_include`, git pathspec globs) select are
  copied, up to 2 GiB and 50,000 entries. Tracked, not ignored, missing,
  unmatched, invalid and over-the-limit entries and what lies in a linked
  directory are skipped with a line in the terminal (tracked ones
  silently); a destination that exists is left alone, so a retry copies
  only what is missing. A directory that cannot be linked is one warning
  line and what is listed under it is copied instead; nothing here fails
  the task (#502).
- `task.preview {repo, worktree_include?}` (bridge, its own queue,
  allowed for agent descendants) answers what a new worktree of the
  checkout would get, resolved by the same code: `copies` (at most 500,
  `truncated`), `links`, `skipped` with the reason (`tracked`,
  `not_ignored`, `missing`, `no_match`, `under_link`, `invalid`,
  `limit`), `total_bytes`, the checkout's `orca.yaml` `setup` and
  `orca_error`. `worktree_include` tries patterns that are not saved
  (#502).
- `config.json` `repos.<checkout>.worktree_include`, set one checkout at
  a time with `config.set` (`null` removes one); `config.set` refuses
  with `bad_request` a key that is not an absolute clean path and a
  pattern that is empty, a negation, absolute or has a `..` or `.git`
  component (#502).
- `task.remove {id, force?, stop_sessions?, skip_archive?, dry_run?}`
  (bridge, its own queue) removes a task (片付け). `dry_run` reports the
  worktree's uncommitted changes as `git status --porcelain` lines
  (`changes[]`, ignored files and shared-directory links left out),
  the branch's commits on no remote (`unpushed`) and the task's live
  sessions (`sessions[]`). Changes need `force` (`not_clean`), live
  sessions `stop_sessions` (`busy`): they get hangup, then kill after 5 s,
  and sessions bound to the task meanwhile are stopped too. A `preparing`
  task is `busy` without `stop_sessions`; with it its sessions are stopped
  first (it fails, interrupted) and the removal goes on, `in_place` too.
  Then `orca.yaml`'s `scripts.archive` of the source checkout runs in the
  worktree — in a session of the source checkout running the internal
  `stagent task remove <id>`, so its output shows in a terminal — unless
  `skip_archive`; only the shared directories' links are unlinked, `git
  worktree remove` runs, and the branch is deleted when git sees it
  merged or gh says its pull request was merged at the branch's commit
  (a squash merge; a PR task's pull request is looked up by its number,
  so a fork's is found too), otherwise kept and named in `kept_branch`; remote
  branches are never deleted. Each stage is `Task.stage` while
  `removing`; a failing one (archive, `git worktree remove`) takes the
  task back with its `error`, keeping that `stage` (the app offers to skip
  the archive when it is `archive`), and answers `internal`; a second
  removal of a task being removed is `busy`. The reply comes when
  the removal has finished. A `missing` task is forgotten and its
  worktree pruned, an `in_place` one only forgotten. Refused with
  `agent_refused` to a coding agent's process tree (#502).
- `task.forget` takes `kept_branch?` and `task.removed` carries it, so
  every watcher learns the branch a removal kept (#502).

### Fixed

- A chat message no longer lands on claude's workspace trust prompt
  (`Accessing workspace:`, shown at startup in a folder not trusted yet).
  Its options have no numbers, so the holder did not see a menu, and the
  message's Enter picked the highlighted `No, exit`, ending claude. Now
  `session.input` refuses the message with `menu_open` while the prompt is
  up, as on Codex's folder trust prompt; the user answers it in the
  terminal, and claude then sends the initial prompt it held. stagent
  writes no trust (#502).
- `session.spawn` of a program that ends at once no longer fails with
  `holder exited during start` when the holder ended with it before the
  bridge reached it: the answer is the session the daemon lists. The same
  race made `task.create` report a task run that failed at once as a
  start failure, and `task.remove` an archive that failed at once (#502).
- Under proot's fake root (`proot -0`, an Ubuntu guest on Android), the
  chat view and the agent probe find the agents: stagent took its
  own uid from `geteuid`, which proot fakes, and every process's from
  `/proc/<pid>/status`, which proot leaves at the kernel's uid, so every
  process counted as another user's. On Linux stagent now reads its own
  uids from `/proc/self/status` too; elsewhere the uids agree and nothing
  changes (#529).

## 0.9.0

### Added

- The GitHub screen works on native Windows hosts, which have no `sh` for
  the app's scripts: on Windows the bridge announces `github` and serves
  `github.repos` (the git working trees the user worked in last, newest
  first, with the fields of the app's sh script; candidates are the
  working directories of the user's processes under their SSH connections
  and holders, read from the PEB, the sessions' `cwd` and the latest 50
  conversations' `cwd`; at most 20 are inspected) and `github.activity`
  (gh's open pull requests and issues, the branch's pull request, the
  repository's description; `gh: missing` with `package_manager: winget`
  or `unauthenticated`). Both run git and gh on their own queue, so the
  daemon and spawns never wait for them, and answer agent descendants
  too. Linux and macOS bridges neither announce nor serve them. A bare
  PowerShell a holder starts (a `shell: true` session of a host whose
  sshd runs PowerShell) gets a prompt wrapper that keeps the process's
  working directory at the shell's location, so `Set-Location` / `sl` /
  `cd..` move the repository the GitHub screen sees; the session keeps
  its command as given. The shell wrapper's PowerShell profile block has
  the same prompt wrapper, for the terminals sshd starts in PowerShell
  (an update rewrites the block on hosts that have it) (#502).

## 0.8.0

### Added

- Pushes can go to Discord, Slack and Telegram: `notify.chat {enabled,
  url}`, a chat destination next to the generic webhook (both can be on
  and both get every push). The one-line `url` names the service — a
  Discord webhook (`https://discord.com/api/webhooks/<id>/<token>`,
  `discord://<id>/<token>`), a Slack Incoming Webhook
  (`https://hooks.slack.com/services/…`, `slack://<a>/<b>/<c>`) or a
  Telegram bot and chat (`tgram://<bot token>/<chat id>`) — and stagent
  builds each service's message itself: the reason's emoji, the
  host-labelled title and the body, as a Discord embed (yellow for a
  warning, no mentions), Slack text (`&<>` escaped, no unfurling) or
  Telegram plain text (no link preview). `config.set` refuses any other
  `url`, Slack Workflow webhooks included, with `bad_request`. The `url`
  is a secret: it never shows in `last_error` (channel `chat`),
  `notify.test` errors, `stagent doctor` or the log. The bridge announces
  `push_chat` (#471).
- `notify.test {channels?: ["ntfy" | "webhook" | "chat"]}` tests only the
  channels named; without `channels`, every enabled one as before. An
  unknown name is `bad_request`, named channels that are all off
  `not_configured` (#471).
- `notify.click_page`: the open page (`https://sshterm.iru-yo.com/open`,
  set by the app) that chat destinations and the generic webhook link to,
  with `h=<host_id>` and `s=<session id>` in its fragment
  (`<click_page>#h=…&s=…`). A push of one session gets an "Open in SSH
  Term" link (in `notify.lang`): a link button on Discord
  (`?with_components=true`) and Telegram (inline keyboard), a link at the
  end of the text on Slack; a digest, `notify.test` and a push of no
  session get none. The generic webhook's JSON gains `click_url` (the
  host only, `#h=…`, for a digest and `notify.test`); its other keys stay.
  No `click_page`, no link. ntfy's `Click` still uses `notify.click_base`.
  `config.set` refuses a `click_page` that is not an absolute https URL
  without query and fragment with `bad_request` (#472).
- On Discord and Telegram, the chat destination replaces and resolves
  like ntfy: the next message of a session is sent first, then the
  older one deleted (Discord `DELETE …/messages/<id>`, Telegram
  `deleteMessage`; one Telegram no longer deletes after 48 hours is
  marked resolved instead), and when the session settles its message is
  edited, not deleted: ☑️ in place of the reason's emoji, "(resolved)"
  after the title in `notify.lang` (ja `（解決済み）`), the body as it
  was and the same "Open in SSH Term" button (Discord: grey embed,
  components sent again; Telegram: `editMessageText` with `reply_markup`
  sent again). A digest's message is marked resolved once all its
  sessions have settled and is never deleted by a later message of one
  of them. The unresolved messages survive a daemon restart in
  `state/chat-messages.json` (mode 0600: ids, sent time and the SHA-256
  of `notify.chat.url`, never the URL or its token); a session gone over
  the restart has its message marked resolved at once. Changing
  `notify.chat.url` or removing `chat` forgets the messages of the old
  URL without editing them. A failed delete or edit is never retried nor
  a failed push (`last_error`): a 404 lets the message go, a 429 or a
  connection error lets it go with one log line. Slack messages are only
  sent, and the generic webhook still gets no clear (#473).
- A failed push to the chat destination says why: `last_error.chat` gains
  `kind` (`revoked`, `unreachable`, `rate_limited`, `rejected`, `server`,
  `network`; Telegram by `error_code`) and its `error` adds the service's
  short reason after the status line (`404 Not Found: Unknown Webhook
  (10015)`; Discord's `message` and code, Telegram's `description`,
  Slack's error body; 200 characters at most, dropped whole if it holds
  the URL or a token). A queued push answered 429 with a wait of 5 s or
  less is sent once more after the wait (`notify.test` is not); only a
  failed resend is recorded. Pushes keep going after a failure, and the
  log shows only the first of a run of the same kind. `config.set`
  changing `notify.chat.url` removes `last_error.chat`; `stagent doctor`
  names the kind and, for `revoked`, says to set a new URL from the app
  (#474).

## 0.7.2

### Fixed

- A chat message whose turn to be written comes after an approval menu
  came up is no longer typed into the menu. The holder looked for a menu
  only when `session.input` arrived, then wrote the message's text from
  its input queue without looking again, so a menu shown in between could
  take the text's first characters as its keys. The queue now looks again
  right before writing the text and drops the whole message (text and
  Enter) if a menu is up; `session.input` answers a chat message only once
  its text is written, and with `menu_open` when it was dropped, so the
  app sends it again after the menu as it does for one refused on arrival
  (#423).
- A chat message sent while Codex shows its update notice or folder trust
  prompt at startup is no longer typed into it. The holder refused chat
  messages only on approval menus (`1. Yes…`), so the message's Enter
  picked `1. Update now` (Codex updated itself) or `1. Trust and continue`
  (the folder was trusted). `session.input` with `paste` and `submit` now
  fails with `menu_open` while any menu is on the screen — numbered
  options with one under the cursor and a key hint below them, as the app
  reads menus — and an Enter that would land on one is held as for an
  approval (#440).
- A numbered prompt sent to Codex no longer reads as a menu while Codex
  works on it. Codex's status line (`• Working (3s • esc to interrupt)`)
  blinks its bullet to `◦`, which the holder did not take for a
  transcript entry, so the line's `esc` read as a menu's key hint under
  the prompt's numbered lines and chat messages were refused with
  `menu_open` (#440).
- Windows: a `\\.\pipe\stagent-<SID>` another user created first with a
  DACL that refuses the user is now reported with its owner — `blocked`
  in `hello` and `stagent doctor`, `foreign_owner` for requests — instead
  of failing as a plain access denied. stagent reads the owner by name
  (`READ_CONTROL` only); a pipe that refuses that too still fails as
  before, and one the user owns, or `BUILTIN\Administrators` owns (an
  administrator's elevated daemon dialed unelevated), keeps its access
  denied (#422).

## 0.7.1

### Security

- On macOS, stagent now also refuses connections from processes in a
  sandbox (Seatbelt), as Claude Code and Codex run their commands. The
  macOS sandbox has no PID namespace, so a sandboxed command allowed to
  reach `~/.ssh-term/agent/run` (`sandbox.network.allowUnixSockets`)
  could double fork (or `setsid`) out of the agent's process tree, and
  so past the parent walk of 0.7.0, while staying sandboxed. Such a
  connection, and one handed to such a child, now gets `agent_refused`
  as a holder or the daemon answers an agent's; hooks and reads are
  still served. stagent asks `sandbox_check`, which Apple does not
  document; if a macOS lacks it or it answers otherwise, this check is
  left out and the parent walk alone decides, as in 0.7.0 (ADR 0004,
  #415).

## 0.7.0

### Fixed

- A Codex approval answered with Esc no longer keeps the session in
  `needs_approval` (and in `approvals.list`) until the next turn ends.
  Codex ends the turn without Stop on Esc, and blinks its terminal title
  while the prompt is up, so the output never went quiet for the answer
  to show as new activity. The holder now watches for Codex's approval
  menu as it does for claude's (`holder.prompt_watch`): the approval
  closes as `cancelled` once the menu leaves the screen, however it was
  answered — Esc, Yes, on the PC or from SSH Term (#320).
- A chat message sent from the app no longer answers an approval menu.
  The app checked its own copy of the screen, which lags behind the
  host's, and the holder wrote the message's Enter without looking, so a
  menu that came up meanwhile took it as `1. Yes`. `session.input` with
  `paste` and `submit` now fails with the new error `menu_open`, writing
  nothing, while claude's or Codex's approval menu is on the screen; a
  menu that shows up between the paste and the Enter holds the Enter until
  the menu has been gone for 400 ms, and input typed after it went drops
  the Enter, leaving the message in the input box. Answers to menus
  (`text`, `keys`) are never held (#402).
- `stagent follow` on Linux with the Codex or omp sessions directory
  behind a symlink (a symlinked `~/.codex` or `CODEX_HOME`, or a home
  under `/home -> /var/home`): a fresh agent no longer shows a
  transcript another agent has open. The open file's path, which Linux
  gives with symlinks resolved, now comes back spelled under the
  sessions directory, as the directory listing spells it, so the other
  agent's claim on it matches (#406).

### Security

- With the home on a network file system, scrollback lives in
  `/var/tmp/stagent-<uid>/sessions`; stagent now refuses that parent
  directory unless it is a real directory (not a symlink) owned by the
  user and closed to others, as it does for the run directory in `/tmp`.
  Another user who created it first could otherwise swap `sessions` to
  read or forge scrollback. Segment files are also opened with
  `O_NOFOLLOW`, so a planted symlink can no longer make the holder
  truncate and overwrite the file it points to (#405).
- A pasted chat message can no longer leave bracketed paste and be typed
  as keys: stagent removed `ESC[201~` from pastes only once, so
  `ESC[20ESC[201~1~` (e.g. copied from a malicious page) became the end
  marker. It is now removed until none is left (#404).
- stagent no longer talks to a daemon or session that another user
  serves. The daemon already refused to start in a `/tmp/stagent-<uid>`
  someone else created first, but hooks, the bridge, `stagent follow`,
  `attach`, `ls` and `install` still connected to whatever socket was
  there, as they did on Windows to a `\\.\pipe\stagent-<SID>` another user
  created. Every connection now checks the owner of the socket (the
  server's uid) or pipe (its owner SID; `BUILTIN\Administrators`, the
  owner of an elevated administrator's daemon, counts as the user's own)
  and refuses another user's. Such a blocked location is reported with its
  owner: as `blocked` in `hello` and `stagent doctor`, and as the new
  error `foreign_owner` for requests that need it (#403).
- stagent now refuses connections from coding agents' process trees
  (Linux, macOS). A holder refuses every connection from a process that
  claude, codex or omp started, found by walking the connecting process's
  parents, and the daemon refuses them `config.set`, `presence.set`,
  `notify.test` and `daemon.shutdown`; hooks, holders and reads are still
  served. An agent whose sandboxed commands run without asking could
  otherwise type approvals or "user instructions" into its own session
  with `session.input`, or commands into another kept shell outside its
  sandbox. A connection whose process already exited, or whose parents
  cannot be followed, is refused too. A process that leaves its parents
  (a double fork, such as `setsid -f`) escapes the walk, so this holds agents
  sandboxed in their own PID namespace (bubblewrap), not macOS sandboxes.
  The new error `agent_refused` says why, and `stagent attach` shows it;
  `stagent install` run by an agent no longer replaces the daemon (nor
  kills it), so run it in your own terminal, and `stagent bridge` run by
  one answers `session.spawn` with it instead of starting a holder it
  could not reach. Locations set with `STAGENT_HOME` and Windows are not
  checked (ADR 0004, #401).
- Sessions started before the update keep running their old holder, which
  has none of the above (no `agent_refused`, no `menu_open`), until they
  are opened again; nothing restarts them.

## 0.6.0

### Added

- WSL を動かし続ける: `integrate --wsl-keep-running` (WSL) sets
  `[general] instanceIdleTimeout=-1` in the Windows user's `.wslconfig`
  (found through interop, written through `/mnt/c`), so WSL no longer
  shuts the distribution down — ending detached sessions and kept shells —
  some 30 s after the last SSH connection or Windows terminal using it
  closes. One line changes and every other byte is kept; the edit is
  recorded in the manifest. `--remove wsl-keep-running` and `uninstall
  --level purge` undo only that edit (restoring the original file, or
  taking out just stagent's line when the file changed since); a line the
  user wrote is never touched. A Windows profile that cannot be reached is
  `error_code` `wslconfig_unreachable`. Either direction notes
  `wsl_restart`: WSL reads the file when it starts (PROTOCOL.md).
- `stagent wsl-shutdown --json` (WSL) runs `wsl.exe --shutdown` so the
  setting applies now; it stops every distribution, this command included.
- `doctor` reports `persistence.wsl` on WSL: the distribution,
  `.wslconfig`'s path, `instance_idle_timeout`, `networking_mode`,
  `keep_running_needed` (with a `problems` line when WSL stops the
  distribution when idle) and `keep_running_by_stagent`.

### Changed

- `doctor` reports `persistence.linger_needed: false` on WSL: WSL keeps
  the user's login session for as long as the distribution runs, so
  lingering changes nothing there.

### Fixed

- Codex 0.157 or later: the hooks of every stagent session reach their own
  session. Codex otherwise runs its threads in one shared `codex app-server
  --managed-daemon` that keeps the environment of the codex that started
  it, so later sessions' hooks carried the first session's
  `STAGENT_SESSION_ID` and their states showed on that session. The holder
  starts a Codex CLI 0.156 or later with `--no-daemon` (not `codex agents`,
  `--remote`, or a command that already has it) (#319).

## 0.5.0

### Added

- Kept shells on Windows: `session.spawn {shell: true}` no longer fails
  with `unsupported`. It runs `SHELL` as sshd sets it (its
  `DefaultShell`; cmd.exe when that is unset), or `%ComSpec%` when
  `SHELL` is empty, without `-l` (Windows PowerShell 5.1 exits on it).
  The Windows `hello` adds the capability `persist_shell`; Linux and macOS
  keep relying on `persist` (PROTOCOL.md).
- `doctor` reports, on Windows, each installed PowerShell (5.1, and 7
  when `pwsh` is on `PATH`) with its effective execution policy
  (`powershell[]`: `execution_policy`, `loads_profile`), and whether it
  runs with RedirectionGuard (`redirection_guard`), which every process
  started over SSH inherits from sshd: tools reached through a junction a
  user made (scoop's shims) fail in kept shells. A PowerShell that does
  not run its profile (`Restricted`, `AllSigned`) adds a `problems` line.
- `integrate --execution-policy` (Windows) sets `RemoteSigned` for the
  current user in each PowerShell that does not run its profile, and only
  there. Group Policy keeping the old policy fails the change with
  PowerShell's own message (`error_code` `execution_policy_overridden`).
- `integrate --shell-wrapper` notes `cmd_not_wrapped` on Windows when
  sshd's default shell is cmd: the wrapper goes into the PowerShell
  profiles only. `login_shell` is that shell (`cmd.exe`).
- Agents started without a stagent session on Windows get their own
  reasons: `ssh` for one started in an SSH session (the PowerShell
  wrapper does not wrap there and the agent ends with the connection), and
  `no_terminal` for one without the wrapper's marker and with no shell
  (PowerShell, pwsh, cmd, bash) above it, i.e. started by a program
  rather than a terminal. The hook sends `ssh` and, on Windows,
  `terminal_ancestor` to the daemon.

### Changed

- PROTOCOL.md describes `terminate` and `hangup` on Windows as the code
  does them: ^C, then `TerminateProcess(…, 1)` after 3 seconds (no
  Ctrl-Break). A child with a console of its own (`start ""`) outlives a
  hung-up shell.
- Codex conversations are told apart by the `originator` of their rollout
  file (all OSes): the terminal UI (`codex-tui`) is judged as before, the
  desktop app (`Codex Desktop`) and the IDE extension count as `ide`, and
  `codex exec`, SDK runs and subagent threads are not recorded. The notify
  program, which gets no `transcript_path`, finds the file by its
  `thread-id` under `$CODEX_HOME/sessions`.
- Windows: Codex is integrated through its hooks, as elsewhere, instead of
  the notify program (Codex runs hooks on Windows now, and the Codex app
  may already use `notify` itself, which stagent never replaces). The
  hook command leaves the path bare, or uses PowerShell's call operator,
  because Codex runs it with PowerShell; the note `codex_notify_fallback`
  no longer has the reason `windows`.

### Fixed

- Windows: the `esc` key (and a lone Esc in `text`) of `session.input`
  reaches Claude Code. Behind a pseudo console in win32-input-mode it is
  now sent as that mode's Esc key event; Claude Code ignored the bare
  byte, so the app's Esc button could not cancel its prompts.
- Windows: a `submit` after `text`/`paste` waits 250 ms instead of 30 ms.
  Codex gets no bracketed paste there and took the Enter as a line break
  of the pasted text, so chat prompts stayed unsent in its input box.
- Output that only sets or resets DEC private modes (`CSI ? … h/l`) no
  longer counts as activity: Oh My Pi on Windows re-enables bracketed
  paste every second, which kept its session `working` while it waited.
- Removing the Codex integration takes out the trust tables Codex wrote
  for stagent's hooks together with the blank line before each, so
  `config.toml` reads as it did before (one blank line was left per
  table).
- Windows: closing the console window of a passthrough session (the
  PowerShell wrapper's `stagent run`) counts as a hangup: `session_ended`
  carries `hung_up` and the exit (code 1) is no abnormal one, so it is no
  longer pushed. An agent that exits with an error on its own still is.
- Codex integrated through the notify program (it had no hooks then)
  switches to hooks once it has them: `doctor` reports such a Codex as not
  `integrated`, and `integrate --harness codex` removes stagent's notify
  line while it adds the hooks, so a turn is no longer reported twice.
  Removing the integration does not put the line back; a notify program
  of the user's stays as it is.
- A passthrough session (the shell wrappers' `stagent run`) whose
  terminal stops reading without hanging up — a Windows console with a
  selection, an SSH client gone silently — no longer stops its output
  reaching the app. Before, the app's terminal froze while the program
  went on (its conversation still reached the chat), the frozen screen
  kept the session `working`, and the program blocked on output and
  stopped reading input. A write to such a terminal that makes no
  progress for 2 s now drops its output; once it reads again it is
  redrawn from the screen (#281).
- Windows: `stagent bridge` exits when the SSH session process that runs
  it (`sshd -z`) ends, even if its stdin never reaches EOF. Killing that
  process left the connection's bridge running (about 12 MB each) with no
  app (#270).
- Windows: `doctor` and `integrate --execution-policy` read Windows
  PowerShell's execution policy when stagent runs under PowerShell 7 (sshd's
  default shell pwsh). The `PSModulePath` PowerShell 7 hands down made
  Windows PowerShell load PowerShell 7's `Get-ExecutionPolicy`, which fails
  there, so a RemoteSigned 5.1 was reported as Restricted (`problems` and
  the app's status line) (#177).

## 0.4.2

### Fixed

- Removing integrations (`integrate --remove`, `uninstall --level unhook`)
  leaves the home as it was before them: the directories stagent created
  for a file it then deletes go too once empty (`~/.omp/agent/extensions`,
  `~/.omp`), and a `<file>.sshterm-bak-<time>` backup is deleted once its
  content is restored. A backup of a file changed since stagent's edit
  stays until `uninstall --level purge` (PROTOCOL.md).
- A holder started with `stagent run --detached` over an SSH exec channel
  (stderr a pipe) no longer dies of SIGPIPE when it logs after the
  connection closed — when `install` replaces the daemon, say. Once the
  program runs, its stderr goes to `log/<id>.log`, like a holder the app
  starts.
- macOS: claude started in a session from the app (`session.spawn`) is
  logged in while you are logged in to the GUI. The login keychain is
  locked for SSH sessions, so the bridge now starts the holder through a
  one-off launchd job in the GUI login session (`gui/<uid>`); without a
  GUI login it starts as before, and a `/login` there is kept in
  `~/.claude/.credentials.json` (PROTOCOL.md).

## 0.4.1

### Changed

- `install` and `integrate` `notes[]` are objects `{code, text, args?}`
  instead of strings: `text` is the English remark, `code` (with `args`)
  lets the app word it in its own language (codes in PROTOCOL.md). Apps
  that read the objects need a host of 0.4.1 or later.

### Fixed

- `doctor` judges whether the last wrapper start survives logout with
  logind's current `KillUserProcesses` and lingering: `stagent run`
  records where it ended up (`placement`), so `linger_needed` is true
  again after `integrate --remove linger`.

## 0.4.0

The bridge protocol stays 1: 0.3.0 apps keep working with a 0.4.0 host.

### Changed

- **Push notifications no longer include a normal exit or a program's own
  terminal notification by default.** Pushed by default: `needs_approval`,
  `waiting_input`, `turn_complete` and abnormal `exited` (an exit code other
  than 0, or a lost session). A normal `exited` and `terminal` (OSC
  9/99/777, BEL) stay in-app `notification` events; `notify.reasons`
  brings them back (`"exited": "all"`, `"terminal": true`).
- Hooks of programs not started through stagent (an IDE, `claude -p`, the
  SDK) notify in-app only; they are no longer pushed, and their approvals
  are neither held nor registered.
- Approvals: only claude running in a stagent session holds its
  PermissionRequest hook, with no time limit. claude keeps the hook after
  the prompt is answered (until the approved tool finished), so the
  session's holder watches its screen: once claude's permission menu has
  left it — answered anywhere (the PC, Remote Control, SSH Term) — the
  approval closes as `cancelled`, the hook returns, its `needs_approval`
  goes and its push is cleared. In sessions whose holder still runs 0.3.0
  (held from before the update) the approval closes only when claude ends
  the hook or at Stop. Codex's hook returns at once; its approval closes
  on output or Stop.
- `config.set` applies a JSON Merge Patch (RFC 7396) and stores only the
  values it names; unknown keys are kept.
- `notify.test` answers `not_configured` (and sends nothing) when no
  channel is enabled.
- `stagent run --handoff=auto` (what the shell wrappers run) keeps the
  program running detached when its terminal closes, unless
  `STAGENT_HANDOFF=0` or `disable_handoff`. Before it starts, a terminal
  session prints how many agent sessions are held on the host.
- Shell wrappers (bash/zsh, fish, PowerShell) always use `--handoff=auto`,
  export `STAGENT_SHELL_WRAPPER=1` and leave non-interactive runs
  (`claude -p`, `codex exec`, `omp -p`) unwrapped; bash's block also goes
  into an existing `~/.bash_profile`. PowerShell builds `$bin` from
  `$env:USERPROFILE` (ASCII).
- `stagent install` finishes an update: it rewrites existing wrapper blocks
  once and replaces a daemon of another version (`replaced_daemon`);
  held sessions re-register and stay listed.
- A shell session promoted to the agent its hooks report returns to
  harness `other` once that agent is gone.
- A session the app ended with `session.signal hangup` is not an abnormal
  exit, on every OS: the holder records the hangup (`holder.ended` and
  `session_ended` carry `hung_up`).
- Linux: `stagent run` and `stagent daemon` move into a scope of the user's
  systemd when `KillUserProcesses=yes` or lingering is on, so agents survive
  logging out; the bridge no longer starts holders through `systemd-run`.
- macOS: `stagent run` and `stagent daemon` move to the user's per-user
  bootstrap port, so what they start keeps the network, keychain and DNS
  after a GUI logout. `integrate --service` installs into `user/<uid>`.

### Added

- `notify.reasons` (`needs_approval`, `waiting_input`, `turn_complete`,
  `terminal`: booleans; `exited`: `off` / `error` / `all`), `notify.lang`
  (`en` / `ja` / `ko` / `zh`: the fixed phrases and digest titles) and
  `notify.skip_when_claude_app_notifies` (no pushes for sessions whose
  hooks run with `CLAUDE_CODE_BRIDGE_SESSION_ID`).
- Presence: no push while someone is at the session — a keystroke at its
  terminal on the host within 60 s, or within 10 min while that terminal
  has the focus (`Session.focused`, from focus reports), or the holder's
  `$CLAUDE_CLIENT_PRESENCE_FILE` (`Session.presence_file`) exists. A
  passthrough session's push waits 15 s and is dropped when the session
  settles meanwhile.
- `presence.set {foreground}`: no push while an app watching the host is in
  the foreground; the bridge restores it after a daemon restart.
- A session's ntfy notification is replaced by its next one (sequence ID)
  and cleared (`PUT <topic>/<sequence id>/clear`) once the session
  settles: its approval closed, it went back to working, it ended. Servers
  without sequence IDs or clear (ntfy before 2.16) get plain notifications
  and one log line.
- `notify.host_label` titles every push with the host
  (`<label> · <harness> · <project>`, digests `<label>: …`).
- `notify.last_error`: the last failed push per channel, kept across daemon
  restarts, in `config.get` / `config.set` and `stagent doctor`.
- `host_id` (random, in `hello` and `doctor`) and `notify.click_base`: ntfy
  pushes link to `click_base` with `h=<host_id>` and `s=<session id>`.
  `NotificationData.session_id`.
- `Session.attached` (a client is attached) and
  `Session.last_local_input_at` (last keystroke at a terminal on the host:
  its own passthrough terminal or `stagent attach`, which now sends
  `session.input` with `local`); `stagent ls` shows it as PC INPUT.
- Agents started without a stagent session: hooks report how they started
  (`shell_wrapper`, `entrypoint`, `parent_tty`, `parent_batch`), and the
  daemon lists them in memory (`watch`'s `unwrapped[]`,
  `unwrapped.updated`, `doctor`'s `unwrapped`) with a reason
  (`old_terminal`, `bypassed`, `ide`).
- `integrate`: `result`, `login_shell` and per-change `error_code`;
  `--linger` (Linux; undone only if stagent enabled it) and `--terminal`
  (macOS Terminal's `noWarnProcesses`).
- `doctor`: `shell_wrapper.last_run_at` / `last_run_survives_logout`,
  `persistence.linger_needed` / `linger_reason`, macOS `bootstrap_swapped`
  and `terminal`, claude's `remote_control_at_startup`.

### Removed

- `approval.respond` (now `unknown_method`), the hook's allow / deny
  output, `approval_timeout_sec` and `Approval.expires_at`.
