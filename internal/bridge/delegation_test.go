//go:build !windows

package bridge

import (
	"slices"
	"testing"

	"github.com/obutora/stagent/internal/wire"
)

// delegation is announced on Linux and macOS only, where the daemon takes
// delegation requests.
func TestDelegationAnnounced(t *testing.T) {
	for _, goos := range []string{"linux", "darwin", "windows"} {
		_, a := startBridge(t, func(b *Bridge) { b.goos = goos })
		want := goos != "windows"
		if got := slices.Contains(helloCaps(t, a), wire.CapDelegation); got != want {
			t.Errorf("hello on %s announces %s: %v, want %v", goos, wire.CapDelegation, got, want)
		}
	}
}
