// Package detect derives a session state from its terminal output alone:
// the program's own status reports (OSC 7501) say what it does, and beat
// everything below; desktop-notification escapes (OSC 9, OSC 777;notify,
// OSC 99) and BEL mean the program wants the user, output means it is
// working, and silence for IdleAfter means it is idle. It reports
// transitions only and runs no timer while nothing can change.
package detect

import (
	"bytes"
	"sync"
	"sync/atomic"
	"time"

	"github.com/obutora/stagent/internal/wire"
)

// Notification is one notification the program emitted.
type Notification struct {
	Title string
	Body  string
	Bell  bool // a bare BEL rather than an OSC notification
}

// Command is a shell command that ended: OSC 133 ; C started it and OSC
// 133 ; D ended it (the shell's prompt marks).
type Command struct {
	Exit     int  // its exit code, when HasExit
	HasExit  bool // D carried a numeric exit code
	Duration time.Duration
}

// Timer is the subset of *time.Timer the detector uses.
type Timer interface {
	Reset(d time.Duration) bool
	Stop() bool
}

// Clock abstracts time for tests.
type Clock interface {
	Now() time.Time
	AfterFunc(d time.Duration, f func()) Timer
}

type realClock struct{}

func (realClock) Now() time.Time                            { return time.Now() }
func (realClock) AfterFunc(d time.Duration, f func()) Timer { return time.AfterFunc(d, f) }

// bellInterval rate-limits bell notifications (shells ring on every failed
// completion); the state still changes on each bell.
const bellInterval = time.Second

// redrawGrace: output this soon after a resize is the program redrawing
// for the new size (full-screen TUIs repaint on SIGWINCH), not work.
const redrawGrace = 1500 * time.Millisecond

// Config configures a Detector. Callbacks run synchronously, one at a time,
// with the detector locked: they must not call back into the detector.
type Config struct {
	IdleAfter time.Duration // default 3s
	// OnState receives each state change (wire.State*) and its source.
	OnState func(state, source string)
	// OnNotify receives every notification the program emitted.
	OnNotify func(Notification)
	// OnProgram receives the program status records after each change
	// (nil: none left).
	OnProgram func(*wire.ProgramStatus)
	// Reply writes the terminal's answer to a query the program sent (the
	// OSC 7501 feature query) to the program's input; nil: unanswered.
	Reply func([]byte)
	// OnResume receives the body of every OSC 7577 report (Program Resume
	// Protocol) the parser held whole, under the detector's lock: it must
	// not block, and body is its own.
	OnResume func(body []byte)
	// OnCommand receives each shell command that ended (OSC 133 C … D).
	// A prompt (A) without a D, a full reset and the process's exit drop
	// the command unreported.
	OnCommand func(Command)
	Clock     Clock // default: real time
}

// Detector is the output-derived state machine of one session. States:
// working, idle, waiting_input, exited.
//
//   - Any output: idle → working. waiting_input is sticky until input is
//     written to the program (Input): a program that asked for the user
//     usually redraws its prompt afterwards, which is not work.
//   - Output within redrawGrace of a resize (Resized) starts no work: the
//     program redraws for the new size. Reopening a session from the app
//     resizes it, and that redraw must neither list the session as working
//     nor override its hook-derived state.
//   - No output for IdleAfter while working → idle (one timer, re-armed
//     lazily: it fires at most once per IdleAfter while output flows).
//   - OSC 9 / 777;notify / 99, or BEL outside a string sequence →
//     notification + waiting_input.
//   - Exited → exited, final.
//
// Program status records (OSC 7501) the program reported override those
// states but exited (program.go: programRecords.sessionState); with none
// left, the states above apply again.
type Detector struct {
	mu        sync.Mutex
	cfg       Config
	idleAfter time.Duration
	// state and source are the output-derived state; shown and
	// shownSource the state last reported (OnState), the records' when
	// they make one.
	state, source      string
	shown, shownSource string
	prog               programRecords
	awaitInput         bool
	lastOutput         time.Time
	// cmdStart: when the shell command running now started (OSC 133 C),
	// zero while none.
	cmdStart time.Time
	timer    Timer
	armed    bool
	lastBell time.Time
	p        parser
	// redrawUntil: unix ns until which output starts no work (Resized).
	// Atomic so that the holder can mark a resize under its own lock,
	// which the state callbacks take after the detector's.
	redrawUntil atomic.Int64
}

// New returns a detector in state working (the program just started) with
// the idle timer armed.
func New(cfg Config) *Detector {
	if cfg.Clock == nil {
		cfg.Clock = realClock{}
	}
	if cfg.IdleAfter <= 0 {
		cfg.IdleAfter = 3 * time.Second
	}
	d := &Detector{cfg: cfg, idleAfter: cfg.IdleAfter, state: wire.StateWorking, source: wire.SourceActivity,
		shown: wire.StateWorking, shownSource: wire.SourceActivity}
	d.p.resume = cfg.OnResume
	d.mu.Lock()
	d.lastOutput = cfg.Clock.Now()
	d.arm()
	d.mu.Unlock()
	return d
}

// State returns the current state and its source.
func (d *Detector) State() (state, source string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.shown, d.shownSource
}

// SetIdleAfter changes the quiet period (the daemon's idle_after_ms).
func (d *Detector) SetIdleAfter(v time.Duration) {
	if v <= 0 {
		return
	}
	d.mu.Lock()
	d.idleAfter = v
	d.mu.Unlock()
}

// Feed processes a chunk of program output. Escape sequences may be split
// across chunks. A chunk of DEC private mode sets and resets, key
// modifier options and program status reports only (`CSI ? Pm h/l`, `CSI
// > Pp;Pv m`, `OSC 7501 ; … ST`) changes nothing on screen and is not
// work: Oh My Pi on Windows re-enables bracketed paste every second while
// it waits, Antigravity CLI bracketed paste and modifyOtherKeys every
// 2.1 s, and `stagent status` writes a report alone. Neither is output
// within redrawGrace of a resize (notifications in it still count).
func (d *Detector) Feed(b []byte) {
	if len(b) == 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.state == wire.StateExited {
		return
	}
	d.p.feed(b, d)
	if drawsNothing(b) {
		return
	}
	now := d.cfg.Clock.Now()
	if now.UnixNano() < d.redrawUntil.Load() {
		return
	}
	d.lastOutput = now
	switch {
	case d.state == wire.StateIdle,
		d.state == wire.StateWaitingInput && !d.awaitInput:
		d.set(wire.StateWorking, wire.SourceActivity)
	}
	if d.state == wire.StateWorking {
		d.arm()
	}
}

// drawsNothing reports whether b consists of whole `CSI ? Pm h` / `CSI ?
// Pm l` sequences (DEC private modes), `CSI > Pp ; Pv m` ones (the key
// modifier options, XTMODKEYS) and `OSC 7501 ; … ST` ones (program status)
// and nothing else.
func drawsNothing(b []byte) bool {
	for len(b) > 0 {
		if bytes.HasPrefix(b, []byte("\x1b]7501;")) {
			// Up to its ST: BEL or ESC \.
			rest := b[2:]
			end := bytes.IndexAny(rest, "\x07\x1b")
			switch {
			case end < 0:
				return false
			case rest[end] == 0x07:
				b = rest[end+1:]
			case end+1 < len(rest) && rest[end+1] == '\\':
				b = rest[end+2:]
			default:
				return false
			}
			continue
		}
		if len(b) < 4 || b[0] != 0x1b || b[1] != '[' || (b[2] != '?' && b[2] != '>') {
			return false
		}
		i := 3
		for i < len(b) && (b[i] >= '0' && b[i] <= '9' || b[i] == ';') {
			i++
		}
		if i == 3 || i >= len(b) {
			return false
		}
		if final := b[i]; b[2] == '?' && final != 'h' && final != 'l' || b[2] == '>' && final != 'm' {
			return false
		}
		b = b[i+1:]
	}
	return true
}

// Resized records that the terminal was resized: output for redrawGrace
// from now is the program redrawing, not work. Safe to call under locks the
// state callbacks take.
func (d *Detector) Resized() {
	d.redrawUntil.Store(d.cfg.Clock.Now().Add(redrawGrace).UnixNano())
}

// Input records that input was written to the program, which ends a sticky
// waiting_input: the next output counts as work again.
func (d *Detector) Input() {
	d.mu.Lock()
	d.awaitInput = false
	d.mu.Unlock()
}

// Seen records that the user typed into the session: they saw what the
// done and error records said, which go.
func (d *Detector) Seen() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.state != wire.StateExited && d.prog.seen() {
		d.programChanged()
	}
}

// Exited moves to the final state exited. The working and blocked records
// go with the process; done and error ones stay to be seen.
func (d *Detector) Exited() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.disarm()
	if d.state != wire.StateExited && d.prog.promptOrExit() {
		d.publishProgram()
	}
	d.set(wire.StateExited, wire.SourceProcess)
}

// Stop releases the timer without a transition.
func (d *Detector) Stop() {
	d.mu.Lock()
	d.disarm()
	d.mu.Unlock()
}

func (d *Detector) notified(n Notification) {
	d.awaitInput = true
	d.set(wire.StateWaitingInput, wire.SourceTerminal)
	if n.Bell {
		now := d.cfg.Clock.Now()
		if !d.lastBell.IsZero() && now.Sub(d.lastBell) < bellInterval {
			return
		}
		d.lastBell = now
	}
	if d.cfg.OnNotify != nil {
		d.cfg.OnNotify(n)
	}
}

func (d *Detector) set(state, source string) {
	if d.state == state {
		return
	}
	d.state, d.source = state, source
	if state != wire.StateWorking {
		d.disarm()
	}
	d.report()
}

// report tells the state the session shows when it changed: exited, else
// the program records' state, else the output-derived one.
func (d *Detector) report() {
	state, source := d.state, d.source
	if state != wire.StateExited {
		if st := d.prog.sessionState(); st != "" {
			state, source = st, wire.SourceProgram
		}
	}
	if state == d.shown && source == d.shownSource {
		return
	}
	d.shown, d.shownSource = state, source
	if d.cfg.OnState != nil {
		d.cfg.OnState(state, source)
	}
}

// publishProgram hands the records to OnProgram.
func (d *Detector) publishProgram() {
	if d.cfg.OnProgram != nil {
		d.cfg.OnProgram(d.prog.status())
	}
}

// programChanged publishes the records and the state they make.
func (d *Detector) programChanged() {
	d.publishProgram()
	d.report()
}

// sink: what the parser found in the output (d.mu held).

func (d *Detector) programReport(r programReport) {
	if d.prog.apply(r, d.cfg.Clock.Now()) {
		d.programChanged()
	}
}

func (d *Detector) programQuery() {
	if d.cfg.Reply != nil {
		d.cfg.Reply([]byte(programReply))
	}
}

func (d *Detector) conEmuProgress(st, pct int) {
	if d.prog.conEmuProgress(st, pct, d.cfg.Clock.Now()) {
		d.programChanged()
	}
}

func (d *Detector) promptStart() {
	d.cmdStart = time.Time{}
	if d.prog.promptOrExit() {
		d.programChanged()
	}
}

func (d *Detector) commandStart() {
	d.cmdStart = d.cfg.Clock.Now()
}

func (d *Detector) commandEnd(code int, ok bool) {
	if d.cmdStart.IsZero() {
		return
	}
	c := Command{HasExit: ok, Duration: d.cfg.Clock.Now().Sub(d.cmdStart)}
	if ok {
		c.Exit = code
	}
	d.cmdStart = time.Time{}
	if d.cfg.OnCommand != nil {
		d.cfg.OnCommand(c)
	}
}

func (d *Detector) fullReset() {
	d.cmdStart = time.Time{}
	if d.prog.reset() {
		d.programChanged()
	}
}

func (d *Detector) arm() {
	if d.armed {
		return
	}
	d.armed = true
	if d.timer == nil {
		d.timer = d.cfg.Clock.AfterFunc(d.idleAfter, d.fire)
		return
	}
	d.timer.Reset(d.idleAfter)
}

func (d *Detector) disarm() {
	if d.armed && d.timer != nil {
		d.timer.Stop()
	}
	d.armed = false
}

func (d *Detector) fire() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.armed {
		return // stopped after it had already fired
	}
	d.armed = false
	if d.state != wire.StateWorking {
		return
	}
	if quiet := d.cfg.Clock.Now().Sub(d.lastOutput); quiet < d.idleAfter {
		d.armed = true
		d.timer.Reset(d.idleAfter - quiet)
		return
	}
	d.set(wire.StateIdle, wire.SourceActivity)
}
