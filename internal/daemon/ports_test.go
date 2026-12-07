package daemon

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/wire"
)

// fakePorts stands in for ports.Of: listening holds the ports of each
// root pid.
type fakePorts struct {
	mu        sync.Mutex
	listening map[int][]wire.Port
	asked     int
}

func (p *fakePorts) of(roots []int) ([][]wire.Port, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked++
	out := make([][]wire.Port, len(roots))
	for i, r := range roots {
		out[i] = p.listening[r]
	}
	return out, nil
}

func (p *fakePorts) set(pid int, ports []wire.Port) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.listening[pid] = ports
}

func (p *fakePorts) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.asked
}

// waitRounds waits until the ports are looked up n more times.
func (p *fakePorts) waitRounds(t *testing.T, n int) {
	t.Helper()
	want := p.count() + n
	deadline := time.Now().Add(5 * time.Second)
	for p.count() < want {
		if time.Now().After(deadline) {
			t.Fatalf("ports looked up %d times, want %d", p.count(), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// fakePages stands in for ports.ServesPage: page holds the ports that
// serve a page, checked how often each port was checked.
type fakePages struct {
	mu      sync.Mutex
	page    map[int]bool
	checked map[int]int
}

func newFakePages() *fakePages {
	return &fakePages{page: map[int]bool{}, checked: map[int]int{}}
}

func (p *fakePages) check(port wire.Port) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.checked[port.Port]++
	return p.page[port.Port]
}

func (p *fakePages) set(port int, page bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.page[port] = page
}

func (p *fakePages) count(port int) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.checked[port]
}

func allPages(wire.Port) bool { return true }

// While an app watches, a session lists the ports its program's tree
// listens on, and each change goes out as session.updated; with no app
// watching nothing is looked up.
func TestSessionPortsWhileWatched(t *testing.T) {
	fp := &fakePorts{listening: map[int][]wire.Port{}}
	e := startDaemon(t, fastConfig(), Options{PortProbe: fp.of, PageCheck: allPages, PortInterval: 20 * time.Millisecond})
	h, _ := e.client()
	call(t, h, wire.MethodHolderRegister, testSession(sid), nil)
	fp.set(10, []wire.Port{{Port: 5173, Host: "127.0.0.1"}})
	time.Sleep(100 * time.Millisecond)
	if n := fp.count(); n != 0 {
		t.Fatalf("ports looked up %d times with no app watching", n)
	}

	watcher, events := e.client()
	call(t, watcher, wire.MethodWatch, wire.WatchParams{}, nil)
	sessionUpdate(t, events, "vite listens", sid, func(s wire.Session) bool {
		return slices.Equal(s.Ports, []wire.Port{{Port: 5173, Host: "127.0.0.1"}})
	})
	fp.set(10, []wire.Port{{Port: 5173, Host: "127.0.0.1"}, {Port: 24678, Host: "::1"}})
	sessionUpdate(t, events, "a second port", sid, func(s wire.Session) bool { return len(s.Ports) == 2 })
	fp.set(10, nil)
	sessionUpdate(t, events, "vite stopped", sid, func(s wire.Session) bool { return len(s.Ports) == 0 })

	watcher.Close()
	time.Sleep(60 * time.Millisecond)
	before := fp.count()
	time.Sleep(100 * time.Millisecond)
	if n := fp.count(); n != before {
		t.Fatalf("ports looked up %d more times after the app left", n-before)
	}
}

// Only the ports that serve a page at / are listed: each is checked when it
// appears, and the verdict holds while it stays listed; a port that goes
// away is checked again when it comes back (a restarted server).
func TestSessionPortsOnlyPages(t *testing.T) {
	fp := &fakePorts{listening: map[int][]wire.Port{}}
	pages := newFakePages()
	pages.set(5173, true)
	e := startDaemon(t, fastConfig(), Options{
		PortProbe: fp.of, PageCheck: pages.check, PageRecheck: time.Hour, PortInterval: 20 * time.Millisecond,
	})
	h, _ := e.client()
	call(t, h, wire.MethodHolderRegister, testSession(sid), nil)
	both := []wire.Port{{Port: 5173, Host: "127.0.0.1"}, {Port: 57058, Host: "127.0.0.1"}}
	fp.set(10, both)

	watcher, events := e.client()
	call(t, watcher, wire.MethodWatch, wire.WatchParams{}, nil)
	vite := []wire.Port{{Port: 5173, Host: "127.0.0.1"}}
	sessionUpdate(t, events, "only the page", sid, func(s wire.Session) bool { return slices.Equal(s.Ports, vite) })
	fp.waitRounds(t, 3)
	if n, m := pages.count(5173), pages.count(57058); n != 1 || m != 1 {
		t.Fatalf("checked 5173 %d and 57058 %d times while listed, want once each", n, m)
	}

	fp.set(10, []wire.Port{{Port: 57058, Host: "127.0.0.1"}})
	sessionUpdate(t, events, "vite stopped", sid, func(s wire.Session) bool { return len(s.Ports) == 0 })
	fp.set(10, both)
	sessionUpdate(t, events, "vite again", sid, func(s wire.Session) bool { return slices.Equal(s.Ports, vite) })
	if n, m := pages.count(5173), pages.count(57058); n != 2 || m != 1 {
		t.Fatalf("checked 5173 %d and 57058 %d times, want 2 (it came back) and 1", n, m)
	}
}

// A port that served no page is checked again once PageRecheck has passed:
// a server still starting.
func TestSessionPortsRecheck(t *testing.T) {
	fp := &fakePorts{listening: map[int][]wire.Port{}}
	pages := newFakePages()
	e := startDaemon(t, fastConfig(), Options{
		PortProbe: fp.of, PageCheck: pages.check, PageRecheck: 500 * time.Millisecond, PortInterval: 20 * time.Millisecond,
	})
	h, _ := e.client()
	call(t, h, wire.MethodHolderRegister, testSession(sid), nil)
	fp.set(10, []wire.Port{{Port: 5173, Host: "127.0.0.1"}})

	watcher, events := e.client()
	call(t, watcher, wire.MethodWatch, wire.WatchParams{}, nil)
	fp.waitRounds(t, 3)
	if n := pages.count(5173); n != 1 {
		t.Fatalf("checked %d times before PageRecheck passed, want once", n)
	}
	pages.set(5173, true)
	sessionUpdate(t, events, "vite ready", sid, func(s wire.Session) bool {
		return slices.Equal(s.Ports, []wire.Port{{Port: 5173, Host: "127.0.0.1"}})
	})
	if n := pages.count(5173); n != 2 {
		t.Fatalf("checked %d times, want 2", n)
	}
}
