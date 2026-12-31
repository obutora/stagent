//go:build !windows

package install

import (
	"path/filepath"
	"strings"

	"github.com/obutora/stagent/internal/paths"
)

// holderAddrs maps session ids to the holder sockets in the run directory
// of l and in recordedRunDir (another TMPDIR's).
func holderAddrs(l *paths.Layout, recordedRunDir string) map[string]string {
	out := map[string]string{}
	for _, run := range []string{recordedRunDir, l.RunDir} {
		if run == "" {
			continue
		}
		socks, _ := filepath.Glob(filepath.Join(run, "s", "*.sock"))
		for _, s := range socks {
			out[strings.TrimSuffix(filepath.Base(s), ".sock")] = s
		}
	}
	return out
}
