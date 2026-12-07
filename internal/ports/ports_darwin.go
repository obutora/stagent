package ports

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// lsofTimeout bounds one lsof run; it takes tens of milliseconds.
const lsofTimeout = 5 * time.Second

// listening asks lsof for the listening TCP sockets of pids: macOS tells a
// process's sockets only through proc_pidinfo, which Go reaches without
// cgo only through it.
func listening(pids []int) (map[int][]listener, error) {
	list := make([]string, len(pids))
	for i, p := range pids {
		list[i] = strconv.Itoa(p)
	}
	ctx, cancel := context.WithTimeout(context.Background(), lsofTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/lsof", "-nP", "-w", "-a", "-iTCP", "-sTCP:LISTEN",
		"-p", strings.Join(list, ","), "-F", "pn").Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) == 0 {
		// lsof exits 1 when none of the processes has such a socket.
		err = nil
	}
	if err != nil {
		return nil, err
	}
	return parseLsof(string(out)), nil
}
