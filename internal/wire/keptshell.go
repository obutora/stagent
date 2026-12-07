package wire

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
)

// ---------------------------------------------------------------------------
// Kept shells (保持シェル) across a host restart, and the programs they bring
// back (OSC 7577 and the resume rules). Linux and macOS only, with the
// stopped agents (CapStoppedAgents).
//
// A kept shell is a session whose program is the user's login shell
// (session.spawn {shell: true}, a task opened as a terminal), or a program
// followed by the login shell (KeptShellCommand: a stopped agent resumed, a
// stopped shell restored). Its holder gives the shell a fresh
// OSC7577_TOKEN, reads the reports of the programs that run in it, follows
// the shell's directory and tells the daemon (holder.resume). The daemon
// keeps them with the agents in agents.json; after the host restarts each
// kept shell is a stopped shell (止まったシェル), which stopped.restore
// brings back in its directory — with the program it recorded, when the
// rules trust it, once.

const (
	// Served by the bridge (spawn queue): restore a stopped shell in a new
	// session (StoppedRestoreParams → StoppedResumeResult); refused to
	// coding agents' process trees (ADR 0004).
	MethodStoppedRestore = "stopped.restore"
	// holder → daemon notification (HolderResumeParams): the shell's
	// directory and the program records of the session, whole.
	MethodHolderResume = "holder.resume"
)

// KeptShellScript runs "$@" (the program; /usr/bin/env looks it up on PATH,
// so no shell function, alias or builtin takes its place and no element is
// ever read as shell source), then the login shell "$0" in its place. trap
// keeps the script going when a SIGINT reaches the process group.
const KeptShellScript = `trap : INT; /usr/bin/env -- "$@"; exec "$0" -l`

// KeptShellCommand is a session's command that runs argv and then the login
// shell shell, in the same session.
func KeptShellCommand(shell string, argv []string) []string {
	return append([]string{"/bin/sh", "-c", KeptShellScript, shell}, argv...)
}

// RestoreCommand is the command of a restored kept shell: the login shell
// shell, after program when there is one to run.
func RestoreCommand(shell string, program []string) []string {
	if len(program) == 0 {
		return []string{shell, "-l"}
	}
	return KeptShellCommand(shell, program)
}

// loginShells are the shells a kept shell's program may be.
var loginShells = []string{"ash", "bash", "csh", "dash", "elvish", "fish", "ksh", "mksh", "nu", "oksh", "pdksh", "sh", "tcsh", "xonsh", "yash", "zsh"}

// KeptShellLogin returns the login shell of a session whose command is a kept
// shell: `<shell> -l` (or the shell alone) of a known shell, or
// KeptShellCommand's form.
func KeptShellLogin(command []string) (string, bool) {
	if len(command) >= 4 && command[0] == "/bin/sh" && command[1] == "-c" && command[2] == KeptShellScript {
		return command[3], command[3] != ""
	}
	if len(command) == 1 || len(command) == 2 && command[1] == "-l" {
		if filepath.IsAbs(command[0]) && slices.Contains(loginShells, filepath.Base(command[0])) {
			return command[0], true
		}
	}
	return "", false
}

// LoginShellName reports whether a process name (or path) is that of a
// shell a kept shell's program may run under.
func LoginShellName(name string) bool {
	return slices.Contains(loginShells, strings.TrimPrefix(filepath.Base(name), "-"))
}

// Sources of a ProgramRecord.
const (
	ProgramReported = "reported"
	ProgramDetected = "detected"
)

// ProgramRecord is a program a kept shell could bring back, as its holder
// found it: Source reported (it sent an OSC 7577 report, Argv) or detected
// (it ran in front of the shell, found by its command line). PID, Name and
// StartedAt (unix ms) name the process; Launch is its command line as the
// OS shows it (nil when unreadable); Cwd the directory to resume in
// (CwdReported: from the report's cwd key, which must still exist);
// ReportedAt when it was recorded (unix ms). ProgramDiffers: the process is
// not the program Argv starts; Wrapped: it runs under a program that is
// not a shell. EndedAt (unix ms) is set once the process exited.
type ProgramRecord struct {
	Source         string   `json:"source"`
	PID            int      `json:"pid"`
	Name           string   `json:"name,omitempty"`
	StartedAt      int64    `json:"started_at,omitempty"`
	Argv           []string `json:"argv,omitempty"`
	Launch         []string `json:"launch,omitempty"`
	Cwd            string   `json:"cwd,omitempty"`
	CwdReported    bool     `json:"cwd_reported,omitempty"`
	ReportedAt     int64    `json:"reported_at"`
	ProgramDiffers bool     `json:"program_differs,omitempty"`
	Wrapped        bool     `json:"wrapped,omitempty"`
	EndedAt        int64    `json:"ended_at,omitempty"`
}

// HolderResumeParams is holder.resume: the kept shell's directory (Cwd,
// "" while unknown) and its program records — the one a program reported
// (OSC 7577) and the one found in front of the shell; nil when none. The
// holder sends the whole state after each change and after registering.
type HolderResumeParams struct {
	ID       string         `json:"id"`
	Cwd      string         `json:"cwd,omitempty"`
	Reported *ProgramRecord `json:"reported,omitempty"`
	Detected *ProgramRecord `json:"detected,omitempty"`
}

// Why a kept shell stopped (StoppedShell.Reason): StoppedReboot or
// StoppedLost, as for the stopped agents.

// StoppedShell is a kept shell whose holder went away under it. The list
// is ordered newest found_at first, then newest started_at. Shell is the
// login shell, Cwd its last directory; Program the program it would bring
// back (nil when none).
type StoppedShell struct {
	ID        string          `json:"id"` // the old session's id
	Shell     string          `json:"shell"`
	Cwd       string          `json:"cwd"`
	Nickname  string          `json:"nickname,omitempty"`
	TaskID    string          `json:"task_id,omitempty"`
	StartedAt int64           `json:"started_at"`
	FoundAt   int64           `json:"found_at"`
	Reason    string          `json:"reason"`
	Program   *StoppedProgram `json:"program,omitempty"`
}

// StoppedProgram is what the rules in force make of a stopped shell's
// program record: Program its name; Trusted with the Rule and the Command
// a restore runs (ReportedCommand: as reported, when that differs), else
// UntrustedReason (resumerules.Reason*). Tried: a restore already tried
// it, so it is not run again.
type StoppedProgram struct {
	Program         string   `json:"program"`
	Source          string   `json:"source"`
	Cwd             string   `json:"cwd,omitempty"`
	ReportedAt      int64    `json:"reported_at"`
	Trusted         bool     `json:"trusted"`
	Rule            string   `json:"rule,omitempty"`
	Command         []string `json:"command,omitempty"`
	ReportedCommand []string `json:"reported_command,omitempty"`
	UntrustedReason string   `json:"untrusted_reason,omitempty"`
	Tried           bool     `json:"tried,omitempty"`
}

// StoppedRestoreParams: stopped.resume's, and ShellOnly restores the
// shell without its program.
type StoppedRestoreParams struct {
	StoppedResumeParams
	ShellOnly bool `json:"shell_only,omitempty"`
}

// ResumeConfig is config.json's resume: Auto restores the kept shells by
// itself after the host restarts (default off: the user restores them);
// Defaults false leaves out the built-in rules; Trust adds, changes or
// removes (false) rules by name (resumerules.Parse).
type ResumeConfig struct {
	Auto     bool                       `json:"auto,omitempty"`
	Defaults *bool                      `json:"defaults,omitempty"`
	Trust    map[string]json.RawMessage `json:"trust,omitempty"`
}
