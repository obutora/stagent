package daemon

import (
	"slices"
	"time"
)

// While an app watches, the daemon looks up the TCP ports each live
// session's program and its descendants listen on (Session.ports), for the
// app to forward and open a dev server started in the session. Nobody
// watching, nothing is looked up: a lookup walks the process table and, on
// macOS, runs lsof.

const defaultPortInterval = 3 * time.Second

// startPortsLocked starts the ports loop unless it runs or no app watches.
func (d *Daemon) startPortsLocked() {
	lastErr := ""
	d.whileWatchedLocked(&d.portsOn, d.opts.PortInterval, func() bool { return d.portsRoundLocked(&lastErr) })
}

// whileWatchedLocked starts the loop *on tells of unless it runs or no
// app watches: round at once and then every `every`, until round reports
// nothing left to do or the daemon shuts down, when *on goes false again.
// round runs with d.mu held and returns with it held; it may let go of it
// in between.
func (d *Daemon) whileWatchedLocked(on *bool, every time.Duration, round func() bool) {
	if *on || d.closed || len(d.watchers) == 0 {
		return
	}
	*on = true
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			d.mu.Lock()
			more := round()
			*on = more
			d.mu.Unlock()
			if !more {
				return
			}
			select {
			case <-t.C:
			case <-d.shutdown:
				d.mu.Lock()
				*on = false
				d.mu.Unlock()
				return
			}
		}
	}()
}

// portsRoundLocked looks the ports up once; false once no app watches or
// no session lives. lastErr is the error it logged last.
func (d *Daemon) portsRoundLocked(lastErr *string) bool {
	var live []*session
	var roots []int
	if len(d.watchers) > 0 && !d.closed {
		for _, s := range d.sessions {
			if !s.ended && s.s.PID > 0 {
				live = append(live, s)
				roots = append(roots, s.s.PID)
			}
		}
	}
	if len(live) == 0 {
		// What nobody watches goes stale: the next watch would get it.
		for _, s := range d.sessions {
			s.s.Ports = nil
		}
		return false
	}
	d.mu.Unlock()
	found, err := d.opts.PortProbe(roots)
	d.mu.Lock()
	switch {
	case err != nil:
		if err.Error() != *lastErr {
			*lastErr = err.Error()
			d.logf("daemon: listening ports: %v", err)
		}
	case len(found) == len(roots):
		*lastErr = ""
		for i, s := range live {
			// A session that ended or registered another program
			// meanwhile is left to the next lookup.
			if d.sessions[s.s.ID] != s || s.ended || s.s.PID != roots[i] || slices.Equal(s.s.Ports, found[i]) {
				continue
			}
			s.s.Ports = nil
			if len(found[i]) > 0 {
				s.s.Ports = found[i]
			}
			d.sessionChangedLocked(s)
		}
	}
	return true
}
