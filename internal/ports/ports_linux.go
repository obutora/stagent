package ports

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// listening reads the listening sockets of the network namespace from
// /proc/net/tcp{,6} and gives each to the processes of pids that hold it
// open (/proc/<pid>/fd links "socket:[inode]").
func listening(pids []int) (map[int][]listener, error) {
	byInode := map[uint64]listener{}
	for _, name := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		b, err := os.ReadFile(name)
		if err != nil {
			if name == "/proc/net/tcp6" && os.IsNotExist(err) {
				continue // IPv6 disabled
			}
			return nil, err
		}
		parseProcNetTCP(string(b), byInode)
	}
	out := map[int][]listener{}
	if len(byInode) == 0 {
		return out, nil
	}
	for _, pid := range pids {
		dir := filepath.Join("/proc", strconv.Itoa(pid), "fd")
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue // gone, or not ours
		}
		for _, e := range ents {
			link, err := os.Readlink(filepath.Join(dir, e.Name()))
			if err != nil || !strings.HasPrefix(link, "socket:[") {
				continue
			}
			ino, err := strconv.ParseUint(strings.TrimSuffix(link[len("socket:["):], "]"), 10, 64)
			if err != nil {
				continue
			}
			if l, ok := byInode[ino]; ok {
				out[pid] = append(out[pid], l)
			}
		}
	}
	return out, nil
}
