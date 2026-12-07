package ports

import (
	"net/netip"
	"reflect"
	"testing"
)

// Tables as Linux prints them (one listener per state and family; the
// connected socket is not listening).
const procNetTCP = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:1435 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 41001 1 0000000000000000 100 0 0 10 0
   1: 00000000:0016 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 41002 1 0000000000000000 100 0 0 10 0
   2: 0100007F:1435 0100007F:D2F0 01 00000000:00000000 00:00000000 00000000  1000        0 41003 1 0000000000000000 20 4 30 10 -1
`

const procNetTCP6 = `  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000000000000000000001000000:0BB8 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 42001 1 0000000000000000 100 0 0 10 0
   1: 00000000000000000000000000000000:1F90 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 42002 1 0000000000000000 100 0 0 10 0
`

func TestParseProcNetTCP(t *testing.T) {
	got := map[uint64]listener{}
	parseProcNetTCP(procNetTCP, got)
	parseProcNetTCP(procNetTCP6, got)
	want := map[uint64]listener{
		41001: {netip.MustParseAddr("127.0.0.1"), 5173},
		41002: {netip.MustParseAddr("0.0.0.0"), 22},
		42001: {netip.MustParseAddr("::1"), 3000},
		42002: {netip.MustParseAddr("::"), 8080},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
}

// What `lsof -nP -a -iTCP -sTCP:LISTEN -p … -F pn` prints on macOS.
const lsofOut = `p501
f22
n127.0.0.1:5173
f23
n[::1]:5173
p502
f5
n*:8080
f6
n[fe80::1%lo0]:9000
`

func TestParseLsof(t *testing.T) {
	got := parseLsof(lsofOut)
	want := map[int][]listener{
		501: {{netip.MustParseAddr("127.0.0.1"), 5173}, {netip.MustParseAddr("::1"), 5173}},
		502: {{netip.MustParseAddr("0.0.0.0"), 8080}, {netip.MustParseAddr("fe80::1"), 9000}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
	// One port listened on twice is reached on the IPv4 loopback.
	if got := reachable(want[501]); len(got) != 1 || got[0].Host != "127.0.0.1" || got[0].Port != 5173 {
		t.Errorf("reachable(501) = %v", got)
	}
}

func TestParseTCPTable(t *testing.T) {
	// Two IPv4 rows: 127.0.0.1:5173 of pid 700 and 0.0.0.0:445 of pid 4.
	v4 := []byte{
		2, 0, 0, 0,
		2, 0, 0, 0 /* LISTEN */, 127, 0, 0, 1, 0x14, 0x35, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0xbc, 0x02, 0, 0,
		2, 0, 0, 0, 0, 0, 0, 0, 0x01, 0xbd, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 4, 0, 0, 0,
	}
	// One IPv6 row: [::1]:3000 of pid 700.
	v6 := make([]byte, 4+56)
	v6[0] = 1
	v6[4+15] = 1                    // ::1
	v6[4+20], v6[4+21] = 0x0b, 0xb8 // port 3000
	v6[4+52], v6[4+53] = 0xbc, 0x02 // pid 700
	got := map[int][]listener{}
	want := map[int]bool{700: true}
	parseTCPTable(v4, false, want, got)
	parseTCPTable(v6, true, want, got)
	if exp := map[int][]listener{700: {{netip.MustParseAddr("127.0.0.1"), 5173}, {netip.MustParseAddr("::1"), 3000}}}; !reflect.DeepEqual(got, exp) {
		t.Errorf("got %v\nwant %v", got, exp)
	}
}
