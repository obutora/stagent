package daemon

import (
	"runtime"

	"github.com/obutora/stagent/internal/wire"
)

func (d *Daemon) currentLogin(h, dir string) string {
	switch h {
	case wire.HarnessClaude, wire.HarnessCodex:
		account := d.privateAPIAccount(h)
		if dir != account.Dir {
			account.Dir, account.ConfigEnv = dir, dir
		}
		return account.LoginKey(d.layout.Home, runtime.GOOS == "darwin" && !d.layout.Isolated)
	case wire.HarnessAntigravity:
		if dir == d.agyAccountDir() {
			return d.limits.AgyLogin()
		}
	}
	return ""
}

func (d *Daemon) identifyAccounts(result *wire.UsageGetResult) {
	for i := range result.Limits {
		a := &result.Limits[i]
		if a.AccountKey != "" && a.AccountKey != d.currentLogin(a.Harness, a.ConfigDir) {
			a.AccountKey = ""
		}
	}
	result.Limits = d.limits.WithOmpLogins(result.Limits, d.opts.Now())
}
