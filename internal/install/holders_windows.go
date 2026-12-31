package install

import (
	"strings"

	"golang.org/x/sys/windows"

	"github.com/obutora/stagent/internal/paths"
)

const pipeDir = `\\.\pipe\`

// holderAddrs maps session ids to the holders' named pipes: those called
// as l.HolderAddr names them.
func holderAddrs(l *paths.Layout, _ string) map[string]string {
	pattern, err := windows.UTF16PtrFromString(pipeDir + "*")
	if err != nil {
		return nil
	}
	var d windows.Win32finddata
	h, err := windows.FindFirstFile(pattern, &d)
	if err != nil {
		return nil
	}
	defer windows.FindClose(h)
	out := map[string]string{}
	for ; err == nil; err = windows.FindNextFile(h, &d) {
		name := windows.UTF16ToString(d.FileName[:])
		// A session id is 16 hex characters.
		if len(name) < 16 {
			continue
		}
		id := name[len(name)-16:]
		if addr := pipeDir + name; strings.EqualFold(addr, l.HolderAddr(id)) {
			out[id] = addr
		}
	}
	return out
}
