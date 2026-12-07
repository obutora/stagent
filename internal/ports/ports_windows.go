package ports

import (
	"errors"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	afInet6 = 23
	// tcpTableOwnerPIDListener is TCP_TABLE_OWNER_PID_LISTENER: the
	// listening sockets with the pid of each.
	tcpTableOwnerPIDListener = 3
)

var procGetExtendedTcpTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

// listening reads the host's listening TCP sockets with their owners
// (GetExtendedTcpTable) and keeps those of pids.
func listening(pids []int) (map[int][]listener, error) {
	want := make(map[int]bool, len(pids))
	for _, p := range pids {
		want[p] = true
	}
	out := map[int][]listener{}
	for _, af := range []uint32{windows.AF_INET, afInet6} {
		b, err := tcpTable(af)
		if err != nil {
			return nil, err
		}
		parseTCPTable(b, af == afInet6, want, out)
	}
	return out, nil
}

func tcpTable(af uint32) ([]byte, error) {
	size := uint32(16 << 10)
	for {
		b := make([]byte, size)
		r, _, _ := procGetExtendedTcpTable.Call(uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(&size)),
			0, uintptr(af), tcpTableOwnerPIDListener, 0)
		switch syscall.Errno(r) {
		case 0:
			return b[:size], nil
		case windows.ERROR_INSUFFICIENT_BUFFER:
			continue // size holds what it needs now
		}
		return nil, errors.New("GetExtendedTcpTable: " + syscall.Errno(r).Error())
	}
}
