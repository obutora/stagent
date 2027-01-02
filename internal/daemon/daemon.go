// Package daemon is `stagent daemon`: the per-user session registry, event
// log, hook integration (state, notifications, pending approvals), push
// notifications, transcript access and scrollback retention. It never sees
// PTY bytes — holders keep the terminal and report state transitions only.
package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/obutora/stagent/internal/bootid"
	"github.com/obutora/stagent/internal/bootstrap"
	"github.com/obutora/stagent/internal/daemonclient"
	"github.com/obutora/stagent/internal/eventlog"
	"github.com/obutora/stagent/internal/follow"
	"github.com/obutora/stagent/internal/fsutil"
	"github.com/obutora/stagent/internal/harness"
	"github.com/obutora/stagent/internal/hostid"
	"github.com/obutora/stagent/internal/loginenv"
	"github.com/obutora/stagent/internal/notify"
	"github.com/obutora/stagent/internal/paths"
	"github.com/obutora/stagent/internal/ports"
	"github.com/obutora/stagent/internal/proc"
	"github.com/obutora/stagent/internal/resumerules"
	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/schedule"
	"github.com/obutora/stagent/internal/task"
	"github.com/obutora/stagent/internal/transcript"
	"github.com/obutora/stagent/internal/usage"
	"github.com/obutora/stagent/internal/version"
	"github.com/obutora/stagent/internal/wire"
)

// Options configures a Daemon. Zero fields take defaults.
type Options struct {
	Layout *paths.Layout
	// Roots of the harness transcripts (nil: transcript.DefaultRoots).
	Roots transcript.Roots
	// GoneGrace: a holder connection that drops without holder.ended counts
	// as a lost session unless the holder re-registers within this time.
	GoneGrace time.Duration
	// EndedLinger: how long an ended session stays listed.
	EndedLinger time.Duration
	// TranscriptPoll: tail interval while a transcript is subscribed.
	TranscriptPoll time.Duration
	// AgentProbe reports whether the agents of promoted shell sessions
	// still run (default: follow.AgentProbe; see probe.go), and
	// ProbeInterval how often it is asked.
	AgentProbe    func([]follow.SessionAgent) ([]bool, error)
	ProbeInterval time.Duration
	// PortProbe returns the ports each pid's process tree listens on
	// (default: ports.Of; see ports.go), and PortInterval how often it is
	// asked while an app watches. PageCheck tells whether a port serves a
	// page (default: ports.ServesPage), which a session lists only then;
	// PageRecheck is when a port that served none is checked again
	// (default 30 s).
	PortProbe    func(roots []int) ([][]wire.Port, error)
	PortInterval time.Duration
	PageCheck    func(wire.Port) bool
	PageRecheck  time.Duration
	// ToolInterval is how often the agents' transcripts are read for
	// Session.last_tool while an app watches (lasttool.go).
	ToolInterval time.Duration
	// PushGrace: how long a passthrough session's push waits (default
	// 15 s; tests shorten it).
	PushGrace time.Duration
	// UnwrappedTTL: how long an agent started without a stagent session
	// stays listed after its last hook (default 12h; see unwrapped.go).
	UnwrappedTTL time.Duration
	// PrepareGrace: how long a preparing task waits for its prepared
	// session to register before it counts as interrupted (default 30 s;
	// see tasks.go).
	PrepareGrace time.Duration
	Logf         func(format string, args ...any)
	// Bootstrap is what `stagent daemon` found swapping its bootstrap port
	// (macOS), reported by daemon.status.
	Bootstrap bootstrap.Result
	// Guard refuses some methods to coding agents' process trees (ADR
	// 0004; default: harness.NewGuard(Layout)). Its lineage, when there is
	// a guard, also serves delegation requests.
	Guard *harness.Guard
	// Lineage reads the ancestry of each connection where there is no
	// Guard, which tells the agent and session a delegation request comes
	// from (ADR 0030; default: harness.NewLineage, nil on Windows).
	Lineage *harness.Lineage
	// Now is the wall clock schedules run by and hooks are timed by
	// (default time.Now), and ScheduleTick how often it is compared with
	// the schedules' times (default 30 s). RunStartGrace: how long a run's
	// holder has to register (default 30 s; see schedules.go). AfterFunc
	// starts the timers that go with the hooks' times (default
	// time.AfterFunc; replyIdleLocked): tests run them on a fake Now.
	Now           func() time.Time
	AfterFunc     func(d time.Duration, f func()) Timer
	ScheduleTick  time.Duration
	RunStartGrace time.Duration
	// HostLocation is the host's own clock, which schedule entries name
	// where it differs from their zone (default time.Local). Tests set a
	// zone here: assigning time.Local races with every timer that fires.
	HostLocation *time.Location
	// LoginEnv takes the login shell's environment before each schedule
	// run (default: loginenv.Capture of this stagent, runLoginEnvWithin at
	// most), and SpawnHolder starts the run's holder and tells whether it
	// is outside the GUI login session (default: proc.StartHolder).
	LoginEnv    func() ([]string, error)
	SpawnHolder func(exe string, args []string, dir string, env []string, logPath string) (pid int, outsideGUI bool, err error)
	// UsageScanInterval: how often the transcripts are scanned for new
	// usage (default 10 s; usage.get also asks for a scan), and
	// UsageChangedEvery the least time between two usage.changed
	// (default 30 s). UsageBeforeFile, when set, is called before each
	// file the scan reads (tests hold the scan with it). See usage.go.
	UsageScanInterval time.Duration
	UsageChangedEvery time.Duration
	UsageBeforeFile   func(path string)
	// PrivateAPI calls the harnesses' private usage APIs (default: the
	// real endpoints; on macOS the Keychain too, unless STAGENT_HOME is
	// set), and PrivateAPITick is how often the daemon looks whether one
	// is due (default 15 s). See usage_private.go.
	PrivateAPI     usage.PrivateAPI
	PrivateAPITick time.Duration
	// OmpBin finds omp's executable ("" when not installed; default: PATH
	// then the per-user tool directories, nil — omp never run — when
	// STAGENT_HOME is set), Omp runs its usage command, and
	// OmpHistoryEvery is how often its snapshots are read (default 2
	// min). See usage_omp.go.
	OmpBin          func() string
	Omp             usage.OmpUsage
	OmpHistoryEvery time.Duration
	// AgyBin finds Antigravity CLI's executable ("" when not installed;
	// default: PATH then the per-user tool directories, nil — agy never
	// run — when STAGENT_HOME is set) and Agy runs its /usage. See
	// usage_agy.go.
	AgyBin func() string
	Agy    usage.AgyUsage
	// BootID reads the id of the host's current boot ("" when unknown;
	// default bootid.Get): agents.json recorded in another boot means the
	// host restarted (stopped.go).
	BootID func() string
	// ResumeTick is how often booked resumes are looked at and Codex's
	// rollouts read for limit stops (default 10 s; see resume.go).
	ResumeTick time.Duration
}

// Timer is a timer started by Options.AfterFunc; *time.Timer is one.
type Timer interface {
	// Stop keeps the timer from running, reporting whether it did.
	Stop() bool
}

const (
	defaultGoneGrace      = 3 * time.Second
	defaultEndedLinger    = 10 * time.Minute
	defaultTranscriptPoll = time.Second
	// outboxSize bounds the messages queued for one connection; a bridge
	// that falls this far behind is disconnected (it resyncs with `since`).
	outboxSize = 1024
)

// Daemon is one running daemon.
type Daemon struct {
	opts    Options
	layout  *paths.Layout
	log     *eventlog.Log
	sender  *notify.Sender
	digest  *notify.Digester
	index   *transcript.Index
	roots   transcript.Roots
	started time.Time
	logf    func(format string, args ...any)

	// cfgMu serializes config.set's read-modify-write of config.json.
	cfgMu sync.Mutex

	mu        sync.Mutex
	cfg       wire.Config // as stored (zeros = defaults)
	eff       wire.Config // cfg.WithDefaults()
	sessions  map[string]*session
	approvals map[string]*approval
	unwrapped map[string]*unwrappedRec // by harness + "\x00" + conversation id
	watchers  map[*connState]struct{}
	conns     map[*connState]struct{}
	tails     map[*tailSub]struct{}
	tailing   bool
	probing   bool
	portsOn   bool // the ports loop runs (ports.go)
	toolsOn   bool // the last tool loop runs (lasttool.go)
	sweep     *time.Timer
	closed    bool
	// promptGens numbers holder prompt and question watches
	// (holder.prompt_watch, holder.question_watch).
	promptGens int64
	// chatSent: sessions with a chat message from before the restart
	// whose holder answered; it is theirs again once they register.
	chatSent map[string]bool
	// tasks in the order they were created (tasks.json); prepAt: when a
	// preparing task was prepared (or the daemon started); removingFrom:
	// the state a removing task returns to when a step fails; removers:
	// who carries each removal on (see remover). review fires
	// reviewTasksLocked at reviewAt.
	tasks        []*wire.Task
	prepAt       map[string]time.Time
	removingFrom map[string]string
	removers     map[string]remover
	review       *time.Timer
	reviewAt     time.Time
	// setupWaits: the task.await_setup waiting on each task's pending
	// scripts.setup; setupDecided: task.setup's last decision for each
	// (see setup.go).
	setupWaits   map[string]setupWait
	setupDecided map[string]wire.TaskSetupParams

	// schedules in the order they were created (schedules.json);
	// schedDue: when each runs next; runs: their records; pendingRuns:
	// the runs whose end is not recorded yet, by run id.
	schedules   []*wire.Schedule
	schedDue    map[string]time.Time
	runs        schedule.RunLog
	pendingRuns map[string]*pendingRun
	// retryWaits: the retry each schedule waits to run, by schedule id
	// (kept in memory only: a daemon restart drops them).
	retryWaits map[string]*retryWait
	// suggestions as suggestions.json keeps them (suggestions.go).
	suggestions suggestionsFile

	// usage counts the tokens of the transcripts (see usage.go);
	// usageNudge asks its goroutine for a scan. usageSent is when
	// usage.changed was last sent and usageTimer the pending one.
	usage      *usage.Scanner
	usageNudge chan struct{}
	// limits keeps the limit windows (上限の枠) usage.report brings.
	limits *usage.Limits
	// alerts is what was notified of the limit windows; alertMu orders
	// the checks (see usage_alerts.go).
	alerts     *usage.Alerts
	alertMu    sync.Mutex
	usageSent  time.Time
	usageTimer *time.Timer
	// apiNudge asks the private API goroutine to look now; apiOpened (under
	// mu) holds the requested harnesses since it last looked. apiMu orders
	// recording a call's result against turning the API off (taken before
	// mu; see usage_private.go).
	apiNudge  chan struct{}
	apiOpened limitRefresh
	apiMu     sync.Mutex

	// Stopped agents (stopped.go): bootID is the current boot's; agents
	// the records of live sessions' agents, by session id; stopped the
	// stopped agents; claims the stopped.claim in force, by stopped agent
	// id; resumed the session that continued each stopped agent that went
	// that way; agentsSave the pending write of agents.json.
	bootID     string
	agents     map[string]*agentRec
	stopped    []wire.StoppedAgent
	claims     map[string]stoppedClaim
	resumed    map[string]string
	agentsSave *time.Timer
	// Kept shells (keptshells.go): shells the records of live kept
	// shells, by session id; stoppedShells the stopped shells; rules the
	// resume rules in force (config resume).
	shells        map[string]*shellRec
	stoppedShells []stoppedShell
	rules         *resumerules.Rules

	// relays: the relay trace (relays.go), oldest recorded first.
	relays []relayLink

	// nicknames: the nicknames of live sessions, by session id, as
	// nicknames.json keeps them (nicknames.go), with the ids of those the
	// daemon gave (autoNamed), of the sessions whose nickname is settled
	// (settled) and of the muted sessions (muted).
	nicknames map[string]string
	autoNamed map[string]bool
	settled   map[string]bool
	muted     map[string]bool

	// treeLocks: a lock for each work tree recorded or restored, by git
	// directory; recordAfter: until when a directory's state is not
	// recorded, as it took too long (turns.go).
	treeLocks   map[string]chan struct{}
	recordAfter map[string]time.Time

	// groups: the groups of the live sessions the user placed (groups.go).
	groups map[string][]wire.SessionGroup

	// delegations: the delegation requests (delegations.go), oldest
	// first; delegTimer fires the next review, noticeTimer the next look
	// at the notices that wait (delegation_notice.go).
	delegations []*delegationRec
	delegTimer  Timer
	noticeTimer Timer
	// resumes: the limit stops and booked resumes of live sessions, by
	// session id, as resumes.json keeps them (resume.go).
	resumes map[string]*resumeRec

	// Host questions (asks.go): asking is the question shown, askWaiting
	// those waiting behind it, oldest first.
	asking     *askRec
	askWaiting []*askRec

	shutdown     chan struct{}
	shutdownOnce sync.Once
	wg           sync.WaitGroup
}

// New opens the event log and loads the configuration.
func New(opts Options) (*Daemon, error) {
	if opts.Layout == nil {
		return nil, errors.New("daemon: no layout")
	}
	if opts.GoneGrace <= 0 {
		opts.GoneGrace = defaultGoneGrace
	}
	if opts.EndedLinger <= 0 {
		opts.EndedLinger = defaultEndedLinger
	}
	if opts.TranscriptPoll <= 0 {
		opts.TranscriptPoll = defaultTranscriptPoll
	}
	if opts.ProbeInterval <= 0 {
		opts.ProbeInterval = defaultProbeInterval
	}
	if opts.PortProbe == nil {
		opts.PortProbe = ports.Of
	}
	if opts.PortInterval <= 0 {
		opts.PortInterval = defaultPortInterval
	}
	if opts.PageCheck == nil {
		opts.PageCheck = ports.ServesPage
	}
	if opts.PageRecheck <= 0 {
		opts.PageRecheck = defaultPageRecheck
	}
	if opts.ToolInterval <= 0 {
		opts.ToolInterval = defaultToolInterval
	}
	if opts.PushGrace <= 0 {
		opts.PushGrace = defaultPushGrace
	}
	if opts.UnwrappedTTL <= 0 {
		opts.UnwrappedTTL = defaultUnwrappedTTL
	}
	if opts.PrepareGrace <= 0 {
		opts.PrepareGrace = defaultPrepareGrace
	}
	if opts.Logf == nil {
		opts.Logf = log.Printf
	}
	if opts.AgentProbe == nil {
		if p, err := follow.NewAgentProbe(); err != nil {
			opts.Logf("daemon: agent probe: %v (shell sessions keep the agent's harness)", err)
		} else {
			opts.AgentProbe = p.Running
		}
	}
	if opts.Guard == nil {
		opts.Guard = harness.NewGuard(opts.Layout)
	}
	if opts.Lineage == nil {
		opts.Lineage = harness.NewLineage()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.HostLocation == nil {
		opts.HostLocation = time.Local
	}
	if opts.AfterFunc == nil {
		opts.AfterFunc = func(d time.Duration, f func()) Timer { return time.AfterFunc(d, f) }
	}
	if opts.ScheduleTick <= 0 {
		opts.ScheduleTick = defaultScheduleTick
	}
	if opts.RunStartGrace <= 0 {
		opts.RunStartGrace = defaultRunStartGrace
	}
	if opts.LoginEnv == nil {
		opts.LoginEnv = func() ([]string, error) {
			exe, err := daemonclient.Exe()
			if err != nil {
				return nil, err
			}
			return loginenv.Capture(exe, runLoginEnvWithin)
		}
	}
	if opts.SpawnHolder == nil {
		opts.SpawnHolder = proc.StartHolder
	}
	if opts.UsageScanInterval <= 0 {
		opts.UsageScanInterval = defaultUsageScanInterval
	}
	if opts.UsageChangedEvery <= 0 {
		opts.UsageChangedEvery = defaultUsageChangedEvery
	}
	if opts.PrivateAPITick <= 0 {
		opts.PrivateAPITick = defaultPrivateAPITick
	}
	if opts.PrivateAPI.Keychain == nil && runtime.GOOS == "darwin" && !opts.Layout.Isolated {
		opts.PrivateAPI.Keychain = usage.MacKeychain
	}
	if opts.OmpBin == nil && !opts.Layout.Isolated {
		home := opts.Layout.Home
		opts.OmpBin = func() string { return findTool(home, "omp") }
	}
	if opts.AgyBin == nil && !opts.Layout.Isolated {
		home := opts.Layout.Home
		opts.AgyBin = func() string { return findTool(home, "agy") }
	}
	if opts.OmpHistoryEvery <= 0 {
		opts.OmpHistoryEvery = defaultOmpHistoryEvery
	}
	if opts.BootID == nil {
		opts.BootID = bootid.Get
	}
	if opts.ResumeTick <= 0 {
		opts.ResumeTick = defaultResumeTick
	}
	l := opts.Layout
	if err := l.EnsureDirs(); err != nil {
		return nil, err
	}
	cfg, err := loadConfig(l.Config)
	if err != nil {
		opts.Logf("daemon: config: %v (using defaults)", err)
	}
	eff := cfg.WithDefaults()
	hostID, err := hostid.Ensure(l.HostID)
	if err != nil {
		opts.Logf("daemon: host id: %v (pushes carry no link)", err)
	}
	elog, err := eventlog.Open(l.EventLog, eventlog.Options{
		MaxEvents: eff.Retention.EventsMax,
		MaxAge:    time.Duration(eff.Retention.EventsDays) * 24 * time.Hour,
	})
	if err != nil {
		return nil, fmt.Errorf("daemon: event log: %w", err)
	}
	tasks, err := loadTasks(l.Tasks)
	if err != nil {
		opts.Logf("daemon: tasks: %v (starting without tasks)", err)
	}
	schedules, err := loadSchedules(l.Schedules)
	if err != nil {
		opts.Logf("daemon: schedules: %v (starting without schedules)", err)
	}
	suggestions, err := loadSuggestions(l.Suggestions)
	if err != nil {
		opts.Logf("daemon: suggestions: %v (starting without suggestions)", err)
	}
	relays, err := loadRelays(l.Relays)
	if err != nil {
		opts.Logf("daemon: relays: %v (starting without the relay trace)", err)
	}
	delegations, err := loadDelegations(l.Delegations)
	if err != nil {
		opts.Logf("daemon: delegations: %v (starting without delegation requests)", err)
	}
	roots := opts.Roots
	if roots == nil {
		roots = transcript.DefaultRoots(l.Home, os.Getenv)
	}
	d := &Daemon{
		opts:      opts,
		layout:    l,
		log:       elog,
		sender:    notify.NewSender(l.NotifyErrors, l.ChatMessages, hostID, opts.Logf),
		index:     transcript.OpenIndex(l.Index, roots),
		roots:     roots,
		started:   time.Now(),
		logf:      opts.Logf,
		cfg:       cfg,
		eff:       eff,
		sessions:  map[string]*session{},
		approvals: map[string]*approval{},
		unwrapped: map[string]*unwrappedRec{},
		watchers:  map[*connState]struct{}{},
		conns:     map[*connState]struct{}{},
		tails:     map[*tailSub]struct{}{},
		shutdown:  make(chan struct{}),
		chatSent:  map[string]bool{},

		tasks:        tasks,
		prepAt:       map[string]time.Time{},
		removingFrom: map[string]string{},
		setupWaits:   map[string]setupWait{},
		setupDecided: map[string]wire.TaskSetupParams{},
		removers:     map[string]remover{},

		schedules:   schedules,
		schedDue:    map[string]time.Time{},
		runs:        schedule.RunLog{Dir: l.ScheduleRuns},
		pendingRuns: map[string]*pendingRun{},
		retryWaits:  map[string]*retryWait{},
		suggestions: suggestions,

		usage:      usage.Open(l.UsageIndex, roots),
		limits:     usage.OpenLimits(l.UsageLimits),
		alerts:     usage.OpenAlerts(l.UsageAlerts),
		usageNudge: make(chan struct{}, 1),
		apiNudge:   make(chan struct{}, 1),

		agents:  map[string]*agentRec{},
		claims:  map[string]stoppedClaim{},
		resumed: map[string]string{},
		shells:  map[string]*shellRec{},

		relays: relays,

		nicknames: map[string]string{},
		autoNamed: map[string]bool{},
		settled:   map[string]bool{},
		muted:     map[string]bool{},
		groups:    map[string][]wire.SessionGroup{},
		resumes:   map[string]*resumeRec{},

		treeLocks:   map[string]chan struct{}{},
		recordAfter: map[string]time.Time{},

		delegations: delegations,
	}
	// Errors of a private API turned off while the daemon was down.
	for _, h := range privateAPIHarnesses {
		if !eff.Usage.PrivateAPI.On(h) {
			if _, err := d.limits.ClearErrors(h); err != nil {
				opts.Logf("daemon: usage limits: %v", err)
			}
		}
	}
	d.usage.BeforeFile = opts.UsageBeforeFile
	d.digest = notify.NewDigester(func(ns []wire.NotificationData) {
		d.mu.Lock()
		cfg := d.eff.Notify
		d.mu.Unlock()
		d.sender.SendDigest(cfg, ns)
	})
	d.restoreChat()
	d.setRulesLocked()
	d.restoreAgents()
	d.restoreNicknames()
	d.restoreResumes()
	// A preparing task's holder registers again shortly after a restart;
	// the review fails those whose session does not come back. A removal
	// the restart cut short is over: the task is ready again, its stage
	// naming where the removal stopped.
	d.mu.Lock()
	for _, t := range d.tasks {
		switch t.State {
		case wire.TaskPreparing:
			d.prepAt[t.ID] = d.started
		case wire.TaskRemoving:
			t.State, t.Error = wire.TaskReady, wire.TaskErrInterrupted
			d.taskChangedLocked(t)
		}
	}
	d.reviewTasksLocked(d.started)
	d.restoreSchedulesLocked()
	d.restoreDelegationsLocked()
	d.mu.Unlock()
	return d, nil
}

// restoreChat takes back the chat messages sent before the restart: one of
// a session whose holder still answers is the session's again once the
// holder registers (and resolved when the session settles); any other is
// marked resolved now. Messages sent through another chat URL than the
// configured one are forgotten.
func (d *Daemon) restoreChat() {
	cfg := d.eff.Notify
	d.sender.Reconfigure(cfg)
	for _, id := range d.sender.ChatSessions(cfg) {
		if notify.IsAskKey(id) {
			// A question does not outlive the daemon.
			d.sender.ResolveChat(cfg, id)
			continue
		}
		if !notify.IsSessionKey(id) {
			continue // a schedule's or a limit window's message stays until a newer replaces it
		}
		if d.holderAnswers(id) {
			d.chatSent[id] = true
		} else {
			d.sender.ResolveChat(cfg, id)
		}
	}
}

// Serve accepts connections on ln until Shutdown. It closes ln.
func (d *Daemon) Serve(ln net.Listener) error {
	d.goTracked(d.runSweep)
	if schedulesServed {
		d.goTracked(d.runSchedules)
	}
	d.goTracked(d.runUsage)
	d.goTracked(d.runPrivateAPI)
	d.goTracked(d.runResumes)
	go func() {
		<-d.shutdown
		ln.Close()
	}()
	for {
		c, err := ln.Accept()
		if err != nil {
			select {
			case <-d.shutdown:
				return nil
			default:
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return err
		}
		if !d.goTracked(func() { d.serveConn(c) }) {
			c.Close()
		}
	}
}

// goTracked runs f in a goroutine Shutdown waits for, or reports false once
// Shutdown has started. wg.Add happens under d.mu with d.closed unset, so it
// never races the wg.Wait in Shutdown (Serve may start after Shutdown, or
// accept a connection while it runs).
func (d *Daemon) goTracked(f func()) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return false
	}
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		f()
	}()
	return true
}

// Shutdown stops accepting, closes every connection and releases resources.
// Pending approvals close and release their hooks. Safe to call more than once.
func (d *Daemon) Shutdown() {
	d.shutdownOnce.Do(func() {
		close(d.shutdown)
		d.mu.Lock()
		d.closed = true
		for _, ap := range d.approvals {
			d.resolveLocked(ap)
		}
		for _, s := range d.sessions {
			s.stopTimers()
		}
		for _, r := range d.unwrapped {
			r.expire.Stop()
		}
		if d.sweep != nil {
			d.sweep.Stop()
		}
		if d.review != nil {
			d.review.Stop()
		}
		if d.usageTimer != nil {
			d.usageTimer.Stop()
		}
		// A pending write of agents.json is done now (the host may be
		// shutting down).
		if d.agentsSave != nil {
			d.agentsSave.Stop()
			d.agentsSave = nil
			d.saveAgentsLocked()
		}
		d.askStopLocked()
		for _, r := range d.agents {
			if r.prune != nil {
				r.prune.Stop()
			}
		}
		for _, r := range d.shells {
			if r.prune != nil {
				r.prune.Stop()
			}
			if r.programs != nil {
				r.programs.Stop()
			}
		}
		conns := make([]*connState, 0, len(d.conns))
		var holders []*rpc.Conn
		for cs := range d.conns {
			conns = append(conns, cs)
			if cs.holderID != "" && cs.c != nil {
				holders = append(holders, cs.c)
			}
		}
		d.mu.Unlock()
		// Tell holders this stop is deliberate so they do not start a new
		// daemon while reconnecting (see holder daemonLink).
		for _, c := range holders {
			c.Notify(wire.MethodDaemonStopping, nil)
		}
		for _, cs := range conns {
			cs.nc.Close()
		}
		d.wg.Wait()
		d.digest.Flush()
		d.sender.Close()
		if err := d.log.Close(); err != nil {
			d.logf("daemon: event log: %v", err)
		}
	})
}

// Done is closed when Shutdown starts (daemon.shutdown, signals).
func (d *Daemon) Done() <-chan struct{} { return d.shutdown }

// ---------------------------------------------------------------------------
// Connections

// connState is one connection: a holder, a hook, a bridge or a CLI.
type connState struct {
	nc net.Conn
	c  *rpc.Conn // set by the first message

	// Guarded by Daemon.mu.
	out      *outbox
	holderID string
	subs     []*tailSub
	// foreground: the app on this connection said it is in the foreground
	// (presence.set).
	foreground bool
	// ask: this connection's watch takes host questions (WatchParams.Ask;
	// never a coding agent's connection).
	ask bool

	// refusal is decided when the connection is accepted (see
	// agentRefusal); logged is owned by the connection's handler.
	refusal *wire.Error
	logged  bool
	// lineage is the connecting process and its ancestors, read when the
	// connection was accepted (lineageErr: why they could not be), which
	// tell where a delegation request comes from (delegations.go).
	lineage    []harness.Ancestor
	lineageErr error
}

func (d *Daemon) serveConn(nc net.Conn) {
	// Decided now, not on the first refused method: an agent's process
	// could otherwise keep the connection open until the agent exits, and
	// call them once its parents no longer lead to an agent. The ancestry
	// is read once, for both.
	cs := &connState{nc: nc, lineageErr: errors.New("unsupported")}
	switch g := d.opts.Guard; {
	case g != nil:
		lineage, err := g.Trace(nc)
		cs.refusal = g.Refusal(lineage, err)
		if delegationServed {
			cs.lineage, cs.lineageErr = lineage, err
		}
	case delegationServed && d.opts.Lineage != nil:
		cs.lineage, cs.lineageErr = d.opts.Lineage.Trace(nc)
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		nc.Close()
		return
	}
	d.conns[cs] = struct{}{}
	d.mu.Unlock()
	err := rpc.Serve(context.Background(), nc, func(ctx context.Context, c *rpc.Conn, m *wire.Msg) (any, error) {
		if cs.c == nil {
			d.mu.Lock()
			cs.c = c
			d.mu.Unlock()
		}
		return d.handle(ctx, cs, m)
	})
	if err != nil && !errors.Is(err, net.ErrClosed) {
		d.logf("daemon: connection: %v", err)
	}
	d.connClosed(cs)
}

// agentRefusal is the error for the methods a connection from a coding
// agent's process tree may not call (ADR 0004): those that change settings
// or stop the daemon, those that change tasks, schedules, suggestions or stopped agents
// (or start one: stopped.claim), session.end, which ends a session,
// session.end_later and session.end_cancel, which book or drop its end,
// session.set_nickname, which names one, session.set_groups, which moves
// them in the user's list, session.restore_preview and session.restore,
// which put the user's files back, session.resume_at and
// session.resume_cancel, which book what is typed into one, relay.record
// and relay.forget, which change the relay trace, delegation.answer,
// which approves or refuses an agent's delegation request (ADR 0030),
// delegation.dispose, which drops the notice of one, browser.open,
// which opens a page on the user's machine, and the host questions
// (ask.open, ask.list, ask.answer): an agent asks through its harness's
// question tool, and must neither read nor answer the user's questions.
// Hooks, holders and readers (task.list, schedule.list included) are
// served.
func (d *Daemon) agentRefusal(cs *connState) *wire.Error {
	if cs.refusal != nil && !cs.logged {
		cs.logged = true
		d.logf("daemon: %s", cs.refusal.Message)
	}
	return cs.refusal
}

func (d *Daemon) handle(ctx context.Context, cs *connState, m *wire.Msg) (any, error) {
	switch m.Method {
	case wire.MethodConfigSet, wire.MethodPresenceSet, wire.MethodNotifyTest, wire.MethodDaemonShutdown,
		wire.MethodTaskProgress, wire.MethodTaskRegister, wire.MethodTaskForget,
		wire.MethodTaskSetup, wire.MethodTaskAwaitSetup,
		wire.MethodScheduleCreate,
		wire.MethodScheduleUpdate, wire.MethodScheduleRemove, wire.MethodSchedulePause, wire.MethodScheduleResume,
		wire.MethodScheduleRunNow,
		wire.MethodSuggestionConfigure, wire.MethodSuggestionRunNow, wire.MethodSuggestionDismiss,
		wire.MethodStoppedRemove, wire.MethodStoppedClaim, wire.MethodStoppedUnclaim,
		wire.MethodSessionEnd, wire.MethodSessionEndLater, wire.MethodSessionEndCancel, wire.MethodSessionSetNickname,
		wire.MethodSessionSetMuted, wire.MethodSessionSetGroups,
		wire.MethodSessionRestorePreview, wire.MethodSessionRestore,
		wire.MethodSessionResumeAt, wire.MethodSessionResumeCancel,
		wire.MethodRelayRecord, wire.MethodRelayForget,
		wire.MethodDelegationAnswer, wire.MethodDelegationDispose,
		wire.MethodBrowserOpen,
		wire.MethodAskOpen, wire.MethodAskList, wire.MethodAskAnswer:
		if werr := d.agentRefusal(cs); werr != nil {
			return nil, werr
		}
	}
	switch m.Method {
	case wire.MethodScheduleList, wire.MethodScheduleCreate, wire.MethodScheduleRuns, wire.MethodSchedulePreview,
		wire.MethodScheduleUpdate, wire.MethodScheduleRemove, wire.MethodSchedulePause, wire.MethodScheduleResume,
		wire.MethodScheduleRunNow, wire.MethodScheduleOutput,
		wire.MethodSuggestionGet, wire.MethodSuggestionConfigure, wire.MethodSuggestionRunNow, wire.MethodSuggestionDismiss:
		if !schedulesServed {
			return nil, wire.Errorf(wire.ErrUnsupported, "%s: schedules run on Linux and macOS only", m.Method)
		}
	}
	switch m.Method {
	case wire.MethodStoppedRemove, wire.MethodStoppedClaim, wire.MethodStoppedUnclaim:
		if !stoppedServed {
			return nil, wire.Errorf(wire.ErrUnsupported, "%s: stopped agents are kept on Linux and macOS only", m.Method)
		}
	}
	switch m.Method {
	case wire.MethodAskOpen, wire.MethodAskList, wire.MethodAskAnswer:
		if !asksServed {
			return nil, wire.Errorf(wire.ErrUnsupported, "%s: host questions are served on Linux and macOS only", m.Method)
		}
	}
	switch m.Method {
	// holder → daemon
	case wire.MethodHolderRegister:
		var s wire.Session
		if err := rpc.Decode(m, &s); err != nil {
			return nil, err
		}
		return d.holderRegister(cs, s)
	case wire.MethodHolderUpdate:
		var p wire.SessionPatch
		if rpc.Decode(m, &p) == nil {
			d.holderUpdate(cs, p)
		}
		return nil, nil
	case wire.MethodHolderNotify:
		var p wire.HolderNotifyParams
		if rpc.Decode(m, &p) == nil {
			d.holderNotify(cs, p)
		}
		return nil, nil
	case wire.MethodHolderCommandDone:
		var p wire.HolderCommandDoneParams
		if rpc.Decode(m, &p) == nil {
			d.holderCommandDone(cs, p)
		}
		return nil, nil
	case wire.MethodHolderEnded:
		var p wire.ClosedParams
		if rpc.Decode(m, &p) == nil {
			d.holderEnded(cs, p)
		}
		return nil, nil
	case wire.MethodHolderPromptGone:
		var p wire.HolderPromptGoneParams
		if rpc.Decode(m, &p) == nil {
			d.holderPromptGone(cs, p)
		}
		return nil, nil
	case wire.MethodHolderPromptShown:
		var p wire.HolderPromptGoneParams
		if rpc.Decode(m, &p) == nil {
			d.holderPromptShown(cs, p)
		}
		return nil, nil
	case wire.MethodHolderResume:
		var p wire.HolderResumeParams
		if rpc.Decode(m, &p) == nil {
			d.holderResume(cs, p)
		}
		return nil, nil
	case wire.MethodHolderQuestionGone:
		var p wire.HolderPromptGoneParams
		if rpc.Decode(m, &p) == nil {
			d.holderQuestionGone(cs, p)
		}
		return nil, nil

	// hook → daemon
	case wire.MethodHookEvent:
		var p wire.HookEventParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return d.hookEvent(cs, m.ID, p)

	// bridge → daemon
	case wire.MethodPing:
		return struct{}{}, nil
	case wire.MethodWatch:
		var p wire.WatchParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		d.watch(cs, m.ID, p)
		return rpc.Async, nil
	case wire.MethodSessionsList:
		return wire.SessionsListResult{Sessions: d.sessionList()}, nil
	case wire.MethodConversationsList:
		var p wire.ConversationsListParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return d.conversations(p)
	case wire.MethodUsageGet:
		var p wire.UsageGetParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		if p.RefreshLimits && cs.refusal == nil {
			d.refreshLimits(p.RefreshHarness)
		}
		return d.usageGet(p, cs.refusal == nil)
	case wire.MethodUsageReport:
		var p wire.UsageReportParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return nil, d.usageReport(p)
	case wire.MethodTranscriptGet:
		var p wire.TranscriptGetParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return d.transcriptGet(p)
	case wire.MethodTranscriptSubscribe:
		var p wire.TranscriptSubscribeParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return struct{}{}, d.transcriptSubscribe(cs, p)
	case wire.MethodTranscriptUnsubscribe:
		var p wire.TranscriptSubscribeParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		d.transcriptUnsubscribe(cs, p)
		return struct{}{}, nil
	case wire.MethodApprovalsList:
		return wire.ApprovalsListResult{Approvals: d.approvalList()}, nil
	case wire.MethodConfigGet:
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.configResultLocked(), nil
	case wire.MethodConfigSet:
		var p wire.ConfigSetParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return d.configSet(p.Config)
	case wire.MethodNotifyTest:
		var p wire.NotifyTestParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		d.notifyTest(cs.c, m.ID, p.Channels)
		return rpc.Async, nil
	case wire.MethodPresenceSet:
		var p wire.PresenceSetParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		d.mu.Lock()
		cs.foreground = p.Foreground
		d.mu.Unlock()
		if p.Foreground {
			d.nudgePrivateAPI()
		}
		return struct{}{}, nil
	case wire.MethodBrowserOpen:
		var p wire.BrowserOpenParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return d.browserOpen(p)
	case wire.MethodTaskList:
		return d.taskList(), nil
	case wire.MethodTaskSetup:
		var p wire.TaskSetupParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return struct{}{}, d.taskSetup(p)

	// bridge → daemon (schedules)
	case wire.MethodScheduleList:
		return d.scheduleList(), nil
	case wire.MethodScheduleCreate:
		var p wire.ScheduleCreateParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return d.scheduleCreate(p)
	case wire.MethodScheduleRuns:
		var p wire.ScheduleRunsParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return d.scheduleRuns(p)
	case wire.MethodSchedulePreview:
		var p wire.ScheduleCreateParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return d.schedulePreview(p)
	case wire.MethodScheduleUpdate, wire.MethodScheduleRemove, wire.MethodSchedulePause, wire.MethodScheduleResume,
		wire.MethodScheduleRunNow:
		return d.scheduleChange(cs, m)
	case wire.MethodScheduleOutput:
		var p wire.ScheduleOutputParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return d.scheduleOutput(p)

	// bridge → daemon (suggestions)
	case wire.MethodSuggestionGet:
		return d.suggestionGet(), nil
	case wire.MethodSuggestionConfigure:
		var p wire.SuggestionConfigureParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return d.suggestionConfigure(p.Settings)
	case wire.MethodSuggestionRunNow:
		return d.suggestionRunNow()
	case wire.MethodSuggestionDismiss:
		var p wire.SuggestionRef
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return d.suggestionDismiss(p.ID)

	// bridge, `stagent task` → daemon (tasks)
	case wire.MethodTaskRegister:
		var p wire.TaskRegisterParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return d.taskRegister(p)
	case wire.MethodTaskProgress:
		var p wire.TaskProgressParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return struct{}{}, d.taskProgress(cs, p)
	case wire.MethodTaskForget:
		var p wire.TaskRemoved
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return struct{}{}, d.taskForget(p)
	case wire.MethodTaskAwaitSetup:
		var p wire.TaskAwaitSetupParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return d.taskAwaitSetup(cs.c, m.ID, p)

	// bridge → daemon (stopped agents)
	case wire.MethodStoppedRemove:
		var p wire.StoppedRef
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		d.stoppedRemove(p.ID)
		return struct{}{}, nil
	case wire.MethodStoppedClaim:
		var p wire.StoppedClaimParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return d.stoppedClaim(p)
	case wire.MethodStoppedUnclaim:
		var p wire.StoppedClaimParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		d.stoppedUnclaim(p)
		return struct{}{}, nil

	// bridge → daemon (relay trace)
	case wire.MethodRelayRecord:
		var p wire.RelayRecordParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return struct{}{}, d.relayRecord(p)
	case wire.MethodRelayForget:
		var p wire.RelayRef
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return struct{}{}, d.relayForget(p.RelayID)

	// bridge → daemon (a session whose holder does not answer)
	case wire.MethodSessionEnd:
		var p wire.SessionEndParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		// Answered once the end is recorded, which can take endGrace,
		// without holding up the connection's other requests meanwhile.
		go func() { cs.c.ReplyResult(m.ID, struct{}{}, d.sessionEnd(p)) }()
		return rpc.Async, nil

	// bridge → daemon (a session's nickname)
	case wire.MethodSessionSetNickname:
		var p wire.SessionNicknameParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return struct{}{}, d.setNickname(p)
	case wire.MethodSessionSetMuted:
		var p wire.SessionMutedParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return struct{}{}, d.setMuted(p)
	case wire.MethodSessionSetGroups:
		var p wire.SessionSetGroupsParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return struct{}{}, d.setGroups(p)

	// agents in sessions, bridge, `stagent delegate`, `stagent mcp` →
	// daemon (delegation requests)
	case wire.MethodDelegationOpen:
		var p wire.DelegationOpenParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return d.delegationOpen(cs, p)
	case wire.MethodDelegationAnswer:
		var p wire.DelegationAnswerParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return d.delegationAnswer(p)
	case wire.MethodDelegationGet:
		var p wire.DelegationRef
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return d.delegationGet(p.ID)
	case wire.MethodDelegationList:
		var p wire.DelegationListParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return d.delegationList(cs, p), nil
	case wire.MethodDelegationDispose:
		var p wire.DelegationRef
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return d.delegationDispose(p.ID)
	// bridge → daemon (resume at reset)
	case wire.MethodSessionResumeAt:
		var p wire.ResumeAtParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return d.resumeAt(p)
	case wire.MethodSessionResumeCancel:
		var p wire.SessionRef
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return struct{}{}, d.resumeCancel(p)

	// bridge → daemon (closing with undo)
	case wire.MethodSessionEndLater:
		var p wire.EndLaterParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return d.endLater(p)
	case wire.MethodSessionEndCancel:
		var p wire.SessionRef
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return struct{}{}, d.endCancel(p)

	// bridge → daemon (timeline)
	case wire.MethodSessionTimeline:
		var p wire.SessionRef
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return d.timeline(p)
	case wire.MethodSessionRestorePreview, wire.MethodSessionRestore:
		var p wire.RestoreParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		// They run git for as long as the work tree takes; the connection's
		// other requests go on.
		if !d.goTracked(func() {
			var res any
			var err error
			if m.Method == wire.MethodSessionRestore {
				res, err = d.restore(p)
			} else {
				res, err = d.restorePreview(p)
			}
			cs.c.ReplyResult(m.ID, res, err)
		}) {
			return nil, wire.Errorf(wire.ErrUnavailable, "the daemon is stopping")
		}
		return rpc.Async, nil

	// `stagent ask` → daemon, bridge → daemon (host questions)
	case wire.MethodAskOpen:
		var p wire.AskOpenParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return d.askOpen(cs, m.ID, p)
	case wire.MethodAskList:
		return d.askList(), nil
	case wire.MethodAskAnswer:
		var p wire.AskAnswerParams
		if err := rpc.Decode(m, &p); err != nil {
			return nil, err
		}
		return struct{}{}, d.askAnswer(p)

	// install / doctor → daemon
	case wire.MethodDaemonStatus:
		return d.status(), nil
	case wire.MethodDaemonShutdown:
		cs.c.ReplyResult(m.ID, struct{}{}, nil)
		go d.Shutdown()
		return rpc.Async, nil
	}
	if m.ID == nil {
		return nil, nil
	}
	return nil, wire.Errorf(wire.ErrUnknownMethod, "%s", m.Method)
}

func (d *Daemon) connClosed(cs *connState) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.conns, cs)
	delete(d.watchers, cs)
	if cs.out != nil {
		cs.out.stop()
	}
	for _, sub := range cs.subs {
		delete(d.tails, sub)
	}
	cs.subs = nil
	if cs.holderID != "" {
		d.holderGoneLocked(cs)
	}
	if !d.closed {
		// Its questions end: their caller went away.
		d.askCallerGoneLocked(cs)
		// A removal this connection carried on is over.
		d.reviewTasksLocked(time.Now())
	}
}

func (d *Daemon) status() wire.DaemonStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := 0
	for _, s := range d.sessions {
		if !s.ended {
			n++
		}
	}
	st := wire.DaemonStatus{
		PID:       os.Getpid(),
		Version:   version.Version,
		StartedAt: d.started.UnixMilli(),
		Sessions:  n,
		Bridges:   len(d.watchers),
		Unwrapped: d.unwrappedListLocked(),
	}
	if v, known := d.opts.Bootstrap.SurvivesLogout(); known {
		st.BootstrapSwapped, st.BootstrapError = &v, d.opts.Bootstrap.Err
	}
	return st
}

// ---------------------------------------------------------------------------
// Outbound queue (watch pushes, transcript notifications)

// outbox serializes pushes to one connection through a bounded queue. When
// the queue overflows the connection is closed: a slow bridge must never
// block the daemon, and it recovers everything with `watch {since}`.
type outbox struct {
	c    *rpc.Conn
	q    chan *wire.Msg
	done chan struct{}
	once sync.Once
}

func newOutbox(c *rpc.Conn) *outbox {
	o := &outbox{c: c, q: make(chan *wire.Msg, outboxSize), done: make(chan struct{})}
	go o.run()
	return o
}

func (o *outbox) run() {
	for {
		select {
		case m := <-o.q:
			if err := o.c.Write(m); err != nil {
				o.c.Close()
				return
			}
		case <-o.done:
			return
		}
	}
}

func (o *outbox) push(m *wire.Msg) {
	select {
	case o.q <- m:
	default:
		o.stop()
		o.c.Close()
	}
}

func (o *outbox) stop() { o.once.Do(func() { close(o.done) }) }

// outLocked returns cs's outbox, creating it on first use.
func (cs *connState) outLocked() *outbox {
	if cs.out == nil {
		cs.out = newOutbox(cs.c)
	}
	return cs.out
}

func notification(method string, params any) *wire.Msg {
	b, err := json.Marshal(params)
	if err != nil {
		panic(err) // params are daemon-built values
	}
	return &wire.Msg{Method: method, Params: b}
}

// broadcastLocked pushes a notification to every watching connection.
func (d *Daemon) broadcastLocked(method string, params any) {
	if len(d.watchers) == 0 {
		return
	}
	m := notification(method, params)
	for cs := range d.watchers {
		cs.out.push(m)
	}
}

// emitLocked appends an event to the log and pushes it to watchers.
func (d *Daemon) emitLocked(sessionID, kind string, data any) wire.Event {
	return d.emitAsLocked(sessionID, kind, data, data)
}

// emitAsLocked is emitLocked for an event the event log keeps less of
// (logged) than the connected clients get (data).
func (d *Daemon) emitAsLocked(sessionID, kind string, logged, data any) wire.Event {
	ev, err := d.log.Append(wire.Event{SessionID: sessionID, Kind: kind, Data: eventData(logged)})
	if err != nil {
		d.logf("daemon: event log: %v", err)
	}
	ev.Data = eventData(data)
	d.broadcastLocked(wire.NotifyEvent, ev)
	return ev
}

func eventData(data any) json.RawMessage {
	if data == nil {
		return nil
	}
	b, err := json.Marshal(data)
	if err != nil {
		panic(err)
	}
	return b
}

// ---------------------------------------------------------------------------
// watch

func (d *Daemon) watch(cs *connState, id *int64, p wire.WatchParams) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reviewTasksLocked(time.Now())
	missed, truncated := d.log.Since(p.Since)
	if missed == nil {
		missed = []wire.Event{}
	}
	res := wire.WatchResult{
		Sessions:      d.sessionListLocked(),
		Approvals:     d.approvalListLocked(),
		Unwrapped:     d.unwrappedListLocked(),
		Tasks:         d.taskListLocked(),
		Stopped:       d.stoppedListLocked(),
		StoppedShells: d.stoppedShellListLocked(),

		Delegations: d.delegationListLocked(),
		Seq:         d.log.Seq(),
		Missed:      missed,
		Truncated:   truncated,
	}
	if schedulesServed {
		st := d.suggestionStateLocked()
		res.Suggestions = &st
	}
	b, err := json.Marshal(res)
	if err != nil {
		cs.c.ReplyError(id, wire.Errorf(wire.ErrInternal, "%v", err))
		return
	}
	// The reply goes through the outbox so it precedes every push made
	// after this snapshot.
	cs.outLocked().push(&wire.Msg{ID: id, Result: b})
	d.watchers[cs] = struct{}{}
	d.startPortsLocked()
	d.startToolsLocked()
	cs.ask = p.Ask && cs.refusal == nil
}

// ---------------------------------------------------------------------------
// Configuration

func loadConfig(path string) (wire.Config, error) {
	var c wire.Config
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return wire.Config{}, err
	}
	return c, nil
}

// configSet applies a JSON Merge Patch (RFC 7396) to config.json as stored:
// keys the patch does not name, including ones this version does not know,
// are kept, null deletes a key, and defaults are never written. The merged
// document must still decode as a Config.
func (d *Daemon) configSet(patch json.RawMessage) (wire.ConfigResult, error) {
	p, err := decodeJSON(patch)
	if err != nil {
		return wire.ConfigResult{}, wire.Errorf(wire.ErrBadRequest, "config: a JSON Merge Patch is required: %v", err)
	}
	d.cfgMu.Lock()
	defer d.cfgMu.Unlock()
	var stored any = map[string]any{}
	b, err := os.ReadFile(d.layout.Config)
	switch {
	case err == nil:
		// An unreadable document is already ignored (defaults); the patch
		// starts it over.
		if v, err := decodeJSON(b); err != nil {
			d.logf("daemon: config: %v (replaced by config.set)", err)
		} else {
			stored = v
		}
	case !errors.Is(err, os.ErrNotExist):
		return wire.ConfigResult{}, err
	}
	merged, ok := mergePatch(stored, p).(map[string]any)
	if !ok {
		return wire.ConfigResult{}, wire.Errorf(wire.ErrBadRequest, "config: the result must be a JSON object")
	}
	if err := d.worktreeFolder(p, merged); err != nil {
		return wire.ConfigResult{}, wire.Errorf(wire.ErrBadRequest, "%v", err)
	}
	if err := d.worktreeWatch(p, merged); err != nil {
		return wire.ConfigResult{}, wire.Errorf(wire.ErrBadRequest, "%v", err)
	}
	if err := worktreeRepos(p, merged); err != nil {
		return wire.ConfigResult{}, wire.Errorf(wire.ErrBadRequest, "%v", err)
	}
	if b, err = json.MarshalIndent(merged, "", "  "); err != nil {
		return wire.ConfigResult{}, err
	}
	var c wire.Config
	if err := json.Unmarshal(b, &c); err != nil {
		return wire.ConfigResult{}, wire.Errorf(wire.ErrBadRequest, "config: %v", err)
	}
	if c.Notify.Webhook.Enabled && c.Notify.Webhook.URL != "" &&
		!strings.HasPrefix(c.Notify.Webhook.URL, "https://") && !strings.HasPrefix(c.Notify.Webhook.URL, "http://") {
		return wire.ConfigResult{}, wire.Errorf(wire.ErrBadRequest, "webhook url must be http(s)")
	}
	if u := c.Notify.Chat.URL; u != "" {
		// The message names the formats, never the URL (a secret).
		if _, err := notify.ParseChat(u); err != nil {
			return wire.ConfigResult{}, wire.Errorf(wire.ErrBadRequest, "notify.chat.url: %v", err)
		}
	}
	if !wire.ValidLang(c.Notify.Lang) {
		return wire.ConfigResult{}, wire.Errorf(wire.ErrBadRequest, "notify.lang must be en, ja, ko or zh")
	}
	if !wire.ValidExited(c.Notify.Reasons.Exited) {
		return wire.ConfigResult{}, wire.Errorf(wire.ErrBadRequest, "notify.reasons.exited must be off, error or all")
	}
	if !wire.ValidContent(c.Notify.Content) {
		return wire.ConfigResult{}, wire.Errorf(wire.ErrBadRequest, "notify.content must be minimal, project or full")
	}
	if cb := c.Notify.ClickBase; cb != "" {
		if u, err := url.Parse(cb); err != nil || u.Scheme == "" {
			return wire.ConfigResult{}, wire.Errorf(wire.ErrBadRequest, "notify.click_base must be an absolute URL")
		}
	}
	if cp := c.Notify.ClickPage; cp != "" && !notify.ValidClickPage(cp) {
		return wire.ConfigResult{}, wire.Errorf(wire.ErrBadRequest, "notify.click_page must be an absolute https URL with no query or fragment")
	}
	if _, warnings := resumerules.Parse(c.Resume.Defaults, c.Resume.Trust, d.layout.Home); len(warnings) > 0 {
		return wire.ConfigResult{}, wire.Errorf(wire.ErrBadRequest, "%s", strings.Join(warnings, "; "))
	}
	if err := validRepos(p, c.Repos); err != nil {
		return wire.ConfigResult{}, wire.Errorf(wire.ErrBadRequest, "repos: %v", err)
	}
	if err := fsutil.WriteFileAtomic(d.layout.Config, b); err != nil {
		return wire.ConfigResult{}, err
	}
	d.mu.Lock()
	before := d.eff.Usage.PrivateAPI
	d.cfg, d.eff = c, c.WithDefaults()
	if d.eff.AskBlocked {
		d.askBlockedLocked()
	}
	after := d.eff.Usage.PrivateAPI
	d.sender.Reconfigure(d.eff.Notify)
	d.setRulesLocked()
	if stoppedServed {
		// The rules judge the stopped shells' programs anew.
		d.broadcastLocked(wire.NotifyStoppedUpdated, wire.StoppedUpdatedParams{
			Stopped: d.stoppedListLocked(), Shells: d.stoppedShellListLocked(),
		})
	}
	r := d.eff.Retention
	if err := d.log.SetRetention(r.EventsMax, time.Duration(r.EventsDays)*24*time.Hour); err != nil {
		d.logf("daemon: event log retention: %v", err)
	}
	res := d.configResultLocked()
	d.mu.Unlock()
	// Outside mu: it rewrites the limit windows and sends usage.changed.
	d.privateAPIConfigured(before, after)
	return res, nil
}

// configResultLocked is the reply of config.get and config.set.
func (d *Daemon) configResultLocked() wire.ConfigResult {
	return wire.ConfigResult{Config: d.eff, Notify: wire.NotifyStatus{LastError: d.sender.LastErrors()}}
}

// validRepos checks the repos entries the patch sets (null deletes one):
// a key is a source checkout's absolute, clean path; a worktree_include
// pattern is a git pathspec glob from its root, not empty, no negation,
// not absolute, without .. or .git (task.ValidRepoKey, task.ValidPattern).
// Whether the path exists does not matter. Entries the patch leaves alone
// are not checked again.
func validRepos(patch any, repos map[string]wire.RepoConfig) error {
	p, _ := patch.(map[string]any)
	set, _ := p["repos"].(map[string]any)
	for key, v := range set {
		if v == nil {
			continue
		}
		if err := task.ValidRepoKey(key); err != nil {
			return fmt.Errorf("%q: %v", key, err)
		}
		for _, pat := range repos[key].WorktreeInclude {
			if err := task.ValidPattern(pat); err != nil {
				return fmt.Errorf("%q: worktree_include %q: %v", key, pat, err)
			}
		}
	}
	return nil
}

// worktreeFolder stores the worktree_folder the patch sets (worktree
// の置き場) in merged as config.json keeps it: a leading ~ (~, ~/…, ~\…)
// expanded with the daemon user's home, absolute, clean. "" removes it,
// as null does. Whether it exists does not matter: task.create makes it.
func (d *Daemon) worktreeFolder(patch any, merged map[string]any) error {
	p, _ := patch.(map[string]any)
	s, ok := p["worktree_folder"].(string)
	switch {
	case !ok:
		return nil // absent or null; another type fails to decode
	case s == "":
		delete(merged, "worktree_folder")
		return nil
	}
	s = d.layout.ExpandHome(s)
	if !filepath.IsAbs(s) {
		return errors.New("worktree_folder must be an absolute path")
	}
	merged["worktree_folder"] = filepath.Clean(s)
	return nil
}

// worktreeWatch stores the worktree_watch the patch sets (見るフォルダ) in
// merged as config.json keeps it: each a leading ~ expanded with the
// daemon user's home, absolute, clean, each once. An empty list removes
// it, as null does. Whether they exist does not matter here.
func (d *Daemon) worktreeWatch(patch any, merged map[string]any) error {
	p, _ := patch.(map[string]any)
	list, ok := p["worktree_watch"].([]any)
	if !ok {
		return nil // absent or null; another type fails to decode
	}
	var dirs []any
	for _, v := range list {
		s, ok := v.(string)
		if !ok {
			return errors.New("worktree_watch must be a list of paths")
		}
		s = d.layout.ExpandHome(s)
		if !filepath.IsAbs(s) {
			return fmt.Errorf("worktree_watch: %q is not an absolute path", s)
		}
		s = filepath.Clean(s)
		if !slices.ContainsFunc(dirs, func(o any) bool { return task.SamePath(o.(string), s) }) {
			dirs = append(dirs, s)
		}
	}
	if len(dirs) == 0 {
		delete(merged, "worktree_watch")
		return nil
	}
	merged["worktree_watch"] = dirs
	return nil
}

// worktreeRepos checks the worktree_repos the patch sets: absolute, clean
// paths (the bridge's canonical source checkouts). An empty list removes
// it, as null does.
func worktreeRepos(patch any, merged map[string]any) error {
	p, _ := patch.(map[string]any)
	list, ok := p["worktree_repos"].([]any)
	if !ok {
		return nil // absent or null; another type fails to decode
	}
	for _, v := range list {
		s, ok := v.(string)
		if !ok {
			return errors.New("worktree_repos must be a list of paths")
		}
		if err := task.ValidRepoKey(s); err != nil {
			return fmt.Errorf("worktree_repos: %q: %v", s, err)
		}
	}
	if len(list) == 0 {
		delete(merged, "worktree_repos")
	}
	return nil
}

// mergePatch applies an RFC 7396 merge patch to target and returns the
// result: an object patch merges member by member (null removes the
// member), anything else replaces target.
func mergePatch(target, patch any) any {
	p, ok := patch.(map[string]any)
	if !ok {
		return patch
	}
	t, ok := target.(map[string]any)
	if !ok {
		t = map[string]any{}
	}
	for k, v := range p {
		if v == nil {
			delete(t, k)
		} else {
			t[k] = mergePatch(t[k], v)
		}
	}
	return t
}

// decodeJSON decodes one JSON value, keeping numbers as written.
func decodeJSON(b []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("trailing data after the JSON value")
	}
	return v, nil
}

// notifyTest pushes a test notification right away (no digest) to the
// enabled channels among channels (none: all of them) and emits it in-app,
// answering with the push error if a channel failed, bad_request for an
// unknown channel, or not_configured (nothing sent) when none of them is
// enabled.
func (d *Daemon) notifyTest(c *rpc.Conn, id *int64, channels []string) {
	d.mu.Lock()
	cfg, err := notify.Only(d.eff.Notify, channels)
	if err != nil {
		d.mu.Unlock()
		c.ReplyResult(id, nil, wire.Errorf(wire.ErrBadRequest, "notify.test: %v", err))
		return
	}
	n := wire.NotificationData{Title: "SSH Term", Body: notify.Text(cfg.Lang, notify.PhraseTest), Level: wire.LevelInfo, Reason: reasonTest}
	if !notify.Enabled(cfg) {
		d.mu.Unlock()
		c.ReplyResult(id, nil, wire.Errorf(wire.ErrNotConfigured, "no push channel is enabled"))
		return
	}
	d.emitLocked("", wire.EventNotification, n)
	d.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), notify.Timeout)
		defer cancel()
		if err := d.sender.Push(ctx, cfg, n); err != nil {
			c.ReplyResult(id, nil, wire.Errorf(wire.ErrUnavailable, "%v", err))
			return
		}
		c.ReplyResult(id, struct{}{}, nil)
	}()
}
