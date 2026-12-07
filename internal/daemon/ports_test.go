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

// While an app watches, a session lists the ports its program's tree
// listens on, and each change goes out as session.updated; with no app
// watching nothing is looked up.
func TestSessionPortsWhileWatched(t *testing.T) {
	fp := &fakePorts{listening: map[int][]wire.Port{}}
	e := startDaemon(t, fastConfig(), Options{PortProbe: fp.of, PortInterval: 20 * time.Millisecond})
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
