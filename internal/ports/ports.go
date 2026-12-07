// Package ports finds the TCP ports process trees listen on: a dev server
// started in a session (vite, `pnpm dev`) for the app to forward and open.
package ports

import (
	"net/netip"
	"slices"

	"github.com/obutora/stagent/internal/ptable"
	"github.com/obutora/stagent/internal/wire"
)

// listener is one listening TCP socket.
type listener struct {
	addr netip.Addr
	port int
}

// Of returns, for each root pid, the ports that process and its
// descendants listen on, sorted by port. A root that is gone has none.
func Of(roots []int) ([][]wire.Port, error) {
	snap, err := ptable.Take()
	if err != nil {
		return nil, err
	}
	trees := make([][]int, len(roots))
	var all []int
	for i, r := range roots {
		if snap.Get(r) == nil {
			continue
		}
		trees[i] = descendants(snap, r)
		all = append(all, trees[i]...)
	}
	out := make([][]wire.Port, len(roots))
	if len(all) == 0 {
		return out, nil
	}
	byPID, err := listening(all)
	if err != nil {
		return nil, err
	}
	for i, tree := range trees {
		var ls []listener
		for _, pid := range tree {
			ls = append(ls, byPID[pid]...)
		}
		out[i] = reachable(ls)
	}
	return out, nil
}

// descendants returns root and every process below it.
func descendants(snap *ptable.Snapshot, root int) []int {
	out := []int{root}
	for i := 0; i < len(out); i++ {
		out = append(out, snap.Children(out[i])...)
	}
	return out
}

// reachable turns listeners into one Port per port, sorted, with the
// address an SSH direct-tcpip channel reaches it at (see wire.Port).
func reachable(ls []listener) []wire.Port {
	best := map[int]netip.Addr{}
	for _, l := range ls {
		if cur, ok := best[l.port]; !ok || rank(l.addr) < rank(cur) {
			best[l.port] = l.addr
		}
	}
	out := make([]wire.Port, 0, len(best))
	for port, addr := range best {
		out = append(out, wire.Port{Port: port, Host: host(addr)})
	}
	slices.SortFunc(out, func(a, b wire.Port) int { return a.Port - b.Port })
	return out
}

// rank orders the addresses of one port by how the port is best reached:
// IPv4 loopback or any, then IPv6, then a specific address.
func rank(a netip.Addr) int {
	a = a.Unmap()
	switch {
	case a.Is4() && (a.IsLoopback() || a.IsUnspecified()):
		return 0
	case a.Is6() && (a.IsLoopback() || a.IsUnspecified()):
		return 1
	}
	return 2
}

func host(a netip.Addr) string {
	switch rank(a) {
	case 0:
		return "127.0.0.1"
	case 1:
		return "::1"
	}
	return a.Unmap().String()
}
