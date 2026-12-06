package daemon

import (
	"github.com/obutora/stagent/internal/limitstop"
	"github.com/obutora/stagent/internal/usage"
)

// ompDaemon: omp's hooks bring no approvals to watch for, and it tells
// nothing about how it was started. Its Stop may end a turn on a limit
// window of the provider it ran (resume.go).
var ompDaemon = daemonHarness{
	limitStop: &limitStopReader{
		onHook:  func(event string, _ hookPayload) bool { return event == hookStop },
		read:    limitstop.Omp,
		account: usage.OmpHarness,
	},
}
