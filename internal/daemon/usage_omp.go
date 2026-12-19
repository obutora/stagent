package daemon

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/obutora/stagent/internal/paths"
	"github.com/obutora/stagent/internal/usage"
	"github.com/obutora/stagent/internal/wire"
)

// omp の記録: when omp is installed, the private API goroutine also asks
// omp for the limit windows of the Claude and Codex accounts it is logged
// in to. `omp usage --history --json` (omp's own snapshots, no call to a
// provider) is read every OmpHistoryEvery; `omp usage --json` (omp calls
// the providers) only when the private API would be called — the app in
// front at most every 15 minutes, the usage screen opened 5 minutes after
// the last (usage.APISchedule). Windows go through recordLimits with
// source omp_usage; a failed live run becomes the error of the windows of
// the accounts omp measured.

// defaultOmpHistoryEvery is how often omp's snapshots are read.
const defaultOmpHistoryEvery = 2 * time.Minute

// ompState is what the goroutine remembers between looks.
type ompState struct {
	live      map[string]*usage.APISchedule
	historyAt time.Time       // the last read of the snapshots
	measured  map[string]bool // the harnesses omp has told windows of
}

// callOmp runs omp's usage command when due.
func (d *Daemon) callOmp(ctx context.Context, s *ompState, foreground bool, opened limitRefresh) {
	if d.opts.OmpBin == nil {
		return
	}
	now := d.opts.Now()
	targeted := len(opened) != 0 && !opened[""]
	historyDue := !targeted && (s.historyAt.IsZero() || now.Sub(s.historyAt) >= d.opts.OmpHistoryEvery)
	var due [len(privateAPIHarnesses)]string
	n := 0
	for _, h := range privateAPIHarnesses {
		if s.live[h].Due(now, foreground, opened.wants(h)) {
			due[n] = h
			n++
		}
	}
	if !historyDue && n == 0 {
		return
	}
	bin := d.opts.OmpBin()
	if bin == "" {
		return
	}
	o := d.opts.Omp
	o.Bin = bin
	if historyDue {
		s.historyAt = now
		ms, aerr := o.History(ctx)
		if ctx.Err() != nil {
			return
		}
		if aerr != nil {
			d.logf("daemon: omp usage --history: %s", aerr.Message)
		}
		d.recordOmp(s, ms)
	}
	// Keep the single bulk command for a normal poll when both are
	// due. Never pull in a provider on cooldown or not requested.
	if n == len(privateAPIHarnesses) && !targeted {
		d.liveOmp(ctx, s, o, now, "", privateAPIHarnesses[:])
		return
	}
	for _, h := range due[:n] {
		d.liveOmp(ctx, s, o, now, h, []string{h})
	}
}

func (d *Daemon) liveOmp(ctx context.Context, s *ompState, o usage.OmpUsage, now time.Time, filter string, harnesses []string) {
	ms, aerr := o.Live(ctx, filter)
	if ctx.Err() != nil {
		return
	}
	changed := false
	for _, h := range harnesses {
		next := s.live[h].Done(now, aerr)
		if aerr == nil {
			continue
		}
		d.logf("daemon: omp usage: %s: %s (next run %s)", h, aerr.Message, next.Format(time.RFC3339))
		if !s.measured[h] {
			continue
		}
		c, err := d.limits.RecordOmpError(h, d.privateAPIAccount(h).Dir, wire.UsageLimitError{
			Code: aerr.Code, Message: aerr.Message, At: now.UnixMilli(), RetryAt: next.UnixMilli(),
		})
		if err != nil {
			d.logf("daemon: usage limits: %v", err)
		}
		changed = changed || c
	}
	if aerr == nil && d.limits.SetOmpLogins(harnesses, ms) {
		changed = true
	}
	if aerr == nil {
		d.recordOmp(s, ms)
	}
	if changed {
		d.usageChanged()
	}
}

// recordOmp keeps the newest report per provider for the directory-based
// cache, alerts and resume. The app also gets the individual live logins.
func (d *Daemon) recordOmp(s *ompState, ms []usage.OmpMeasurement) {
	changed := false
	for len(ms) > 0 {
		m := ms[0]
		ms = ms[1:]
		// Both parsers group the reports by harness.
		for len(ms) > 0 && ms[0].Harness == m.Harness {
			if ms[0].At.After(m.At) {
				m = ms[0]
			}
			ms = ms[1:]
		}
		if s.measured == nil {
			s.measured = map[string]bool{}
		}
		s.measured[m.Harness] = true
		changed = d.recordLimits(m.Harness, d.privateAPIAccount(m.Harness).Dir, m.Measurement) || changed
	}
	if changed {
		d.usageChanged()
	}
}

// findTool is the executable name (omp, agy): PATH, then the per-user
// install directories (a launchd or systemd daemon's PATH often lacks
// ~/.local/bin); "" when it is not installed.
func findTool(home, name string) string {
	if p, err := exec.LookPath(name); err == nil {
		if abs, err := filepath.Abs(p); err == nil {
			return abs
		}
		return p
	}
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	for _, dir := range paths.ToolDirs(runtime.GOOS, home, os.Getenv) {
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() && (runtime.GOOS == "windows" || st.Mode()&0o111 != 0) {
			return p
		}
	}
	return ""
}
