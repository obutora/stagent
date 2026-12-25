// Package paths resolves where stagent keeps its binary, state, sockets and
// scrollback on the current host. Every other package takes a *Layout rather
// than computing paths itself, so tests and the load bench can isolate a whole
// installation by setting STAGENT_HOME.
package paths

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// EnvHome overrides the home directory. Tests and the bench point it at a
// temporary directory; it also namespaces the IPC endpoints so an isolated
// installation never talks to the real daemon.
const EnvHome = "STAGENT_HOME"

// Layout is the resolved file-system layout of one installation.
type Layout struct {
	Home     string // user home (or STAGENT_HOME)
	Root     string // <Home>/.ssh-term/agent
	BinDir   string // <Root>/bin
	Bin      string // <BinDir>/stagent[.exe]
	Manifest string // <Root>/manifest.json
	Config   string // <Root>/config.json
	// ScreenRules holds the host's overrides of the rules the holder reads
	// agents' screens with (screenrules): <Root>/screen-rules/<name>.json
	ScreenRules string
	HostID      string // <Root>/host-id — the host's random id (hostid)
	StateDir    string // <Root>/state
	EventLog    string // <StateDir>/events.log (segments get a numeric suffix)
	Index       string // <StateDir>/index.json — conversation list cache
	// WrapperRun records the last start of `stagent run --handoff=auto`,
	// which only the shell wrappers pass (WrapperRunRecord):
	// <StateDir>/wrapper-run
	WrapperRun string
	// NotifyErrors holds the last failed push per channel:
	// <StateDir>/notify-errors.json
	NotifyErrors string
	// ChatMessages holds the unresolved messages the chat destination
	// took (ids only, never the URL): <StateDir>/chat-messages.json
	ChatMessages string
	// Tasks holds the tasks; only the daemon writes it:
	// <StateDir>/tasks.json
	Tasks string
	// SetupApprovals holds the scripts.setup contents the user approved
	// for each source checkout (ADR 0023); only the daemon writes it:
	// <StateDir>/setup-approvals.json
	SetupApprovals string
	// Schedules holds the schedules (定期実行) and ScheduleRuns their runs
	// (<id>.jsonl); only the daemon writes them: <StateDir>/schedules.json,
	// <StateDir>/schedule-runs
	Schedules    string
	ScheduleRuns string
	// Suggestions holds the suggestions (やることの提案); only the daemon
	// writes it: <StateDir>/suggestions.json. SuggestDir is where the agent
	// that makes them runs, with what it reads: <StateDir>/suggest
	Suggestions string
	SuggestDir  string
	// StoppedAgents holds the agents of live sessions and the stopped
	// agents (止まった agent) with the boot they were recorded in; only
	// the daemon writes it: <StateDir>/agents.json
	StoppedAgents string
	Relays        string // <StateDir>/relays.json
	Delegations   string // <StateDir>/delegations.json — the delegation requests (ADR 0030); only the daemon writes it
	Nicknames     string // <StateDir>/nicknames.json — the nicknames (呼び名) of live sessions; only the daemon writes it
	Resumes       string // <StateDir>/resumes.json — the limit stops and booked resumes (リセットで続ける) of live sessions; only the daemon writes it
	RelayOut      string // <StateDir>/relay-out — relay.prepare's packages (relay source)
	RelayIn       string // <StateDir>/relay — received packages and relay documents (relay target)
	Drafts        string // <StateDir>/drafts — the replies being written (package draft); the hooks and extensions write them
	UsageIndex    string // <StateDir>/usage-index.json — the usage counted from the transcripts; only the daemon writes it
	// UsageLimits holds the last value of every limit window (上限の枠),
	// per account; only the daemon writes it: <StateDir>/usage-limits.json
	UsageLimits string
	// UsageAlerts holds what was notified of each limit window (80%,
	// 100%, reset), so a restart does not notify it again; only the
	// daemon writes it: <StateDir>/usage-alerts.json
	UsageAlerts string
	// StatusLineMarks holds one file per Claude session whose modification
	// time is when `stagent statusline claude` last sent its limit windows
	// (it sends at most every 15 s): <StateDir>/statusline
	StatusLineMarks string
	DataDir         string // per-session scrollback segments; local disk even when Home is on NFS
	LogDir          string // <Root>/log — stderr of detached processes
	RunDir          string // sockets (unix) / lock and pid files (all OSes), 0700
	DaemonAddr      string // IPC address of the daemon
	UploadsDir      string // <Home>/.ssh-term/uploads — files sent from the app
	// DataOnNetworkFS reports that Home is on a network file system and
	// DataDir was moved to local disk.
	DataOnNetworkFS bool
	// Isolated reports that STAGENT_HOME is set.
	Isolated bool

	pipePrefix string // windows: `\\.\pipe\stagent-<sid>[-<hash>]`
	// sharedRunDir: RunDir lies in the shared temporary directory, where
	// another user could have created it first.
	sharedRunDir bool
}

// Resolve computes the layout for the current user. It does not create
// anything; call EnsureDirs for that.
func Resolve() (*Layout, error) {
	home, isolated := os.Getenv(EnvHome), true
	if home == "" {
		isolated = false
		h, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("resolve home: %w", err)
		}
		home = h
	}
	return resolve(home, isolated)
}

func resolve(home string, isolated bool) (*Layout, error) {
	root := filepath.Join(home, ".ssh-term", "agent")
	exe := "stagent"
	if runtime.GOOS == "windows" {
		exe = "stagent.exe"
	}
	l := &Layout{
		Home:        home,
		Root:        root,
		BinDir:      filepath.Join(root, "bin"),
		Bin:         filepath.Join(root, "bin", exe),
		Manifest:    filepath.Join(root, "manifest.json"),
		Config:      filepath.Join(root, "config.json"),
		ScreenRules: filepath.Join(root, "screen-rules"),
		HostID:      filepath.Join(root, "host-id"),
		StateDir:    filepath.Join(root, "state"),
		LogDir:      filepath.Join(root, "log"),
		UploadsDir:  filepath.Join(home, ".ssh-term", "uploads"),
		Isolated:    isolated,
	}
	l.EventLog = filepath.Join(l.StateDir, "events.log")
	l.Index = filepath.Join(l.StateDir, "index.json")
	l.WrapperRun = filepath.Join(l.StateDir, "wrapper-run")
	l.NotifyErrors = filepath.Join(l.StateDir, "notify-errors.json")
	l.ChatMessages = filepath.Join(l.StateDir, "chat-messages.json")
	l.Tasks = filepath.Join(l.StateDir, "tasks.json")
	l.SetupApprovals = filepath.Join(l.StateDir, "setup-approvals.json")
	l.Schedules = filepath.Join(l.StateDir, "schedules.json")
	l.ScheduleRuns = filepath.Join(l.StateDir, "schedule-runs")
	l.Suggestions = filepath.Join(l.StateDir, "suggestions.json")
	l.SuggestDir = filepath.Join(l.StateDir, "suggest")
	l.StoppedAgents = filepath.Join(l.StateDir, "agents.json")
	l.Relays = filepath.Join(l.StateDir, "relays.json")
	l.Delegations = filepath.Join(l.StateDir, "delegations.json")
	l.Nicknames = filepath.Join(l.StateDir, "nicknames.json")
	l.Resumes = filepath.Join(l.StateDir, "resumes.json")
	l.RelayOut = filepath.Join(l.StateDir, "relay-out")
	l.RelayIn = filepath.Join(l.StateDir, "relay")
	l.Drafts = filepath.Join(l.StateDir, "drafts")
	l.UsageIndex = filepath.Join(l.StateDir, "usage-index.json")
	l.UsageLimits = filepath.Join(l.StateDir, "usage-limits.json")
	l.UsageAlerts = filepath.Join(l.StateDir, "usage-alerts.json")
	l.StatusLineMarks = filepath.Join(l.StateDir, "statusline")
	l.DataDir = filepath.Join(l.StateDir, "sessions")
	if !isolated && isNetworkFS(home) {
		l.DataOnNetworkFS = true
		l.DataDir = filepath.Join(localDataBase(), fmt.Sprintf("stagent-%s", userTag()), "sessions")
	}
	if err := l.resolveIPC(isolated); err != nil {
		return nil, err
	}
	return l, nil
}

// ExpandHome resolves "", "~", "~/..." and `~\...` against Home; any
// other p is returned as it is.
func (l *Layout) ExpandHome(p string) string {
	switch {
	case p == "" || p == "~":
		return l.Home
	case strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`):
		return filepath.Join(l.Home, p[2:])
	}
	return p
}

// HolderAddr is the IPC address a session holder listens on.
func (l *Layout) HolderAddr(sessionID string) string {
	if runtime.GOOS == "windows" {
		return l.pipePrefix + "-" + sessionID
	}
	return filepath.Join(l.RunDir, "s", sessionID+".sock")
}

// ChannelAddr is the IPC address a bridge's binary frame channel
// (host_screen.channel) is reached at; id is 16 lowercase hex chars, so
// the socket path is no longer than a holder's.
func (l *Layout) ChannelAddr(id string) string {
	if runtime.GOOS == "windows" {
		return l.pipePrefix + "-b-" + id
	}
	return filepath.Join(l.RunDir, "b-"+id+".sock")
}

// HolderSocketDir is the directory holding holder sockets on unix (empty on
// Windows, where holders use named pipes). The daemon scans it on start.
func (l *Layout) HolderSocketDir() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	return filepath.Join(l.RunDir, "s")
}

// SessionDataDir is where one session's scrollback segments live.
func (l *Layout) SessionDataDir(sessionID string) string {
	return filepath.Join(l.DataDir, sessionID)
}

// EnsureDirs creates every directory of the layout with owner-only access.
// A RunDir in the shared temporary directory, and a DataDir moved to the
// shared local disk (with its per-user parent), are validated instead of
// repaired (ensurePrivateDir).
func (l *Layout) EnsureDirs() error {
	dirs := []string{l.Root, l.BinDir, l.StateDir, l.LogDir}
	// The parent must be ours before sessions is used in it: whoever owns
	// /var/tmp/stagent-<uid> could swap sessions out. sessions itself is
	// validated too, not chmodded: a parent that was ever open to others
	// may hold their sessions (or a symlink to their directory).
	if l.DataOnNetworkFS {
		if err := ensurePrivateDir(filepath.Dir(l.DataDir)); err != nil {
			return err
		}
		if err := ensurePrivateDir(l.DataDir); err != nil {
			return err
		}
	} else {
		dirs = append(dirs, l.DataDir)
	}
	// RunDir first: the holder socket directory is created inside it.
	if l.sharedRunDir {
		if err := ensurePrivateDir(l.RunDir); err != nil {
			return err
		}
	} else {
		dirs = append(dirs, l.RunDir)
	}
	if d := l.HolderSocketDir(); d != "" {
		dirs = append(dirs, d)
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
		// MkdirAll leaves pre-existing directories alone; tighten them.
		if runtime.GOOS != "windows" {
			if err := os.Chmod(d, 0o700); err != nil {
				return err
			}
		}
	}
	return nil
}

// KeepFreshInterval is how often KeepFresh touches its paths: well below
// the age (days) after which tmp cleaners such as systemd-tmpfiles delete
// unused entries of /tmp.
const KeepFreshInterval = time.Hour

// KeepFresh sets the access and modification times of every existing path
// to now every KeepFreshInterval until ctx is done, so that a tmp cleaner
// does not delete the run directory or a socket of a process that is still
// serving. Missing paths and errors are ignored. It is a no-op on Windows:
// RunDir is not in a temporary directory there, and opening a named pipe
// path to set its times would connect to the pipe.
func KeepFresh(ctx context.Context, paths ...string) {
	if runtime.GOOS == "windows" {
		return
	}
	t := time.NewTicker(KeepFreshInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			touch(now, paths)
		}
	}
}

func touch(now time.Time, paths []string) {
	for _, p := range paths {
		os.Chtimes(p, now, now)
	}
}

// homeTag is a short stable hash of the home directory, used to keep the
// IPC endpoints of isolated (STAGENT_HOME) installations apart.
func homeTag(home string) string {
	sum := sha256.Sum256([]byte(home))
	return hex.EncodeToString(sum[:4])
}
