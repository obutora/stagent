package ports

import (
	"encoding/binary"
	"encoding/hex"
	"net/netip"
	"strconv"
	"strings"
)

// The parsers have no build tag so every platform tests them.

// tcpListen is the state of a listening socket in /proc/net/tcp.
const tcpListen = "0A"

// parseProcNetTCP adds the listening sockets of a /proc/net/tcp or
// /proc/net/tcp6 table to byInode. Addresses are hex in the kernel's byte
// order: each 32-bit word little-endian (every Linux target Go supports
// but s390x and big-endian MIPS, where stagent is not built).
func parseProcNetTCP(table string, byInode map[uint64]listener) {
	for _, line := range strings.Split(table, "\n")[1:] {
		f := strings.Fields(line)
		if len(f) < 10 || f[3] != tcpListen {
			continue
		}
		addrHex, portHex, ok := strings.Cut(f[1], ":")
		if !ok {
			continue
		}
		port, err := strconv.ParseUint(portHex, 16, 16)
		if err != nil || port == 0 {
			continue
		}
		raw, err := hex.DecodeString(addrHex)
		if err != nil || len(raw) != 4 && len(raw) != 16 {
			continue
		}
		for w := 0; w < len(raw); w += 4 {
			raw[w], raw[w+1], raw[w+2], raw[w+3] = raw[w+3], raw[w+2], raw[w+1], raw[w]
		}
		addr, _ := netip.AddrFromSlice(raw)
		ino, err := strconv.ParseUint(f[9], 10, 64)
		if err != nil || ino == 0 {
			continue
		}
		byInode[ino] = listener{addr: addr, port: int(port)}
	}
}

// parseLsof reads `lsof -F pn` output: a "p<pid>" line starts each
// process, an "n<addr>:<port>" line names one of its sockets (other
// field lines, such as "f<fd>", are skipped).
func parseLsof(out string) map[int][]listener {
	res := map[int][]listener{}
	pid := 0
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		switch line[0] {
		case 'p':
			pid, _ = strconv.Atoi(line[1:])
		case 'n':
			if l, ok := parseHostPort(line[1:]); ok && pid > 0 {
				res[pid] = append(res[pid], l)
			}
		}
	}
	return res
}

// parseHostPort reads "addr:port" as listening tools print it: "*" for
// every address, IPv6 in brackets ("[::1]:5173", "[::]:80").
func parseHostPort(s string) (listener, bool) {
	i := strings.LastIndexByte(s, ':')
	if i < 0 {
		return listener{}, false
	}
	port, err := strconv.Atoi(s[i+1:])
	if err != nil || port <= 0 || port > 65535 {
		return listener{}, false
	}
	h := strings.TrimSuffix(strings.TrimPrefix(s[:i], "["), "]")
	if h == "*" {
		return listener{addr: netip.IPv4Unspecified(), port: port}, true
	}
	if z := strings.IndexByte(h, '%'); z >= 0 {
		h = h[:z]
	}
	a, err := netip.ParseAddr(h)
	if err != nil {
		return listener{}, false
	}
	return listener{addr: a, port: port}, true
}

// parseTCPTable adds the rows of a Windows MIB_TCPTABLE_OWNER_PID (v6:
// MIB_TCP6TABLE_OWNER_PID) owned by the pids in want to out. Addresses and
// ports are in network byte order, the count and pids native
// (little-endian).
func parseTCPTable(b []byte, v6 bool, want map[int]bool, out map[int][]listener) {
	if len(b) < 4 {
		return
	}
	n := int(binary.LittleEndian.Uint32(b))
	// MIB_TCPROW_OWNER_PID: state, local addr, local port, remote addr,
	// remote port, pid. MIB_TCP6ROW_OWNER_PID: local addr[16], scope,
	// local port, remote addr[16], scope, remote port, state, pid.
	rowSize, addrAt, addrLen, portAt, pidAt := 24, 4, 4, 8, 20
	if v6 {
		rowSize, addrAt, addrLen, portAt, pidAt = 56, 0, 16, 20, 52
	}
	rows := b[4:]
	for i := range n {
		if len(rows) < (i+1)*rowSize {
			return
		}
		r := rows[i*rowSize : (i+1)*rowSize]
		pid := int(binary.LittleEndian.Uint32(r[pidAt:]))
		if !want[pid] {
			continue
		}
		addr, _ := netip.AddrFromSlice(r[addrAt : addrAt+addrLen])
		port := int(binary.BigEndian.Uint16(r[portAt:]))
		out[pid] = append(out[pid], listener{addr: addr, port: port})
	}
}
