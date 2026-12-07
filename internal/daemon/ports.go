package daemon

import (
	"slices"
	"sync"
	"time"

	"github.com/obutora/stagent/internal/wire"
)

// While an app watches, the daemon looks up the TCP ports each live
// session's program and its descendants listen on (Session.ports), for the
// app to forward and open a dev server started in the session. Only the
// ports that serve a page at / are listed: the agents and their MCP and IDE
// helpers listen on ports that answer 404 there. Nobody watching, nothing
// is looked up: a lookup walks the process table and, on macOS, runs lsof.

const (
	defaultPortInterval = 3 * time.Second
	defaultPageRecheck  = 30 * time.Second
)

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
			s.pages = nil
		}
		return false
	}
	d.mu.Unlock()
	found, err := d.opts.PortProbe(roots)
	d.mu.Lock()
	if err != nil {
		if err.Error() != *lastErr {
			*lastErr = err.Error()
			d.logf("daemon: listening ports: %v", err)
		}
		return true
	}
	if len(found) != len(roots) {
		return true
	}
	*lastErr = ""
	// A session that ended or registered another program meanwhile is
	// left to the next lookup.
	current := func(i int) bool {
		s := live[i]
		return d.sessions[s.s.ID] == s && !s.ended && s.s.PID == roots[i]
	}
	checks := d.pageChecksLocked(live, found, current)
	for i, s := range live {
		if !current(i) {
			continue
		}
		for p := range s.pages {
			if !slices.Contains(found[i], p) {
				delete(s.pages, p)
			}
		}
		for _, p := range found[i] {
			if v, ok := checks[p]; ok {
				if s.pages == nil {
					s.pages = map[wire.Port]pageVerdict{}
				}
				s.pages[p] = v
			}
		}
		noPage := func(p wire.Port) bool { return !s.pages[p].page }
		shown := found[i]
		if slices.ContainsFunc(shown, noPage) {
			shown = slices.DeleteFunc(slices.Clone(shown), noPage)
		}
		if slices.Equal(s.s.Ports, shown) {
			continue
		}
		s.s.Ports = nil
		if len(shown) > 0 {
			s.s.Ports = shown
		}
		d.sessionChangedLocked(s)
	}
	return true
}

// pageVerdict is whether a port served a page when it was checked last.
type pageVerdict struct {
	page bool
	at   time.Time
}

// pageChecksLocked checks whether the ports found for the current live
// sessions serve a page: those not checked yet, and those that served none
// PageRecheck ago (a server still starting). The checks run at once,
// without d.mu.
func (d *Daemon) pageChecksLocked(live []*session, found [][]wire.Port, current func(int) bool) map[wire.Port]pageVerdict {
	var due []wire.Port
	now := time.Now()
	for i, s := range live {
		if !current(i) {
			continue
		}
		for _, p := range found[i] {
			v, ok := s.pages[p]
			if (!ok || !v.page && now.Sub(v.at) >= d.opts.PageRecheck) && !slices.Contains(due, p) {
				due = append(due, p)
			}
		}
	}
	if len(due) == 0 {
		return nil
	}
	d.mu.Unlock()
	page := make([]bool, len(due))
	var wg sync.WaitGroup
	for i, p := range due {
		wg.Go(func() { page[i] = d.opts.PageCheck(p) })
	}
	wg.Wait()
	d.mu.Lock()
	now = time.Now()
	out := make(map[wire.Port]pageVerdict, len(due))
	for i, p := range due {
		out[p] = pageVerdict{page: page[i], at: now}
	}
	return out
}
