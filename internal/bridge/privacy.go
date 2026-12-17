package bridge

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/obutora/stagent/internal/daemonclient"
	"github.com/obutora/stagent/internal/privacy"
	"github.com/obutora/stagent/internal/wire"
)

// targetPrivacy serves privacy.status: a probe takes up to 10 s, which
// must not delay the other queues.
const targetPrivacy = "privacy"

// privacyStatus answers privacy.status: the macOS privacy permissions of
// the stagent the holders are started with, read the way they are started
// (privacy.Status). It never fails: what cannot be read is unknown, and
// why goes to stderr.
func (b *Bridge) privacyStatus(m *wire.Msg) {
	exe, err := daemonclient.Exe()
	if err == nil {
		err = b.l.EnsureDirs()
	}
	res, err := privacy.Status(b.ctx, exe, err, b.l.RunDir, filepath.Join(b.l.LogDir, "privacy.log"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "stagent bridge: privacy.status:", err)
	}
	b.replyResult(m.ID, res, nil)
}
