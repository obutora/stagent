//go:build !windows

package pty

import (
	"testing"

	"golang.org/x/sys/unix"

	"github.com/obutora/stagent/internal/wire"
)

// The program sees the window size in pixels too (TIOCGWINSZ), as
// kitten icat reads it to size images.
func TestResizeSetsPixels(t *testing.T) {
	p, err := Start([]string{"sleep", "30"}, "", nil, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		p.Signal(wire.SignalKill)
		p.Wait()
		p.Close()
	})
	if err := p.Resize(100, 30, 1000, 600); err != nil {
		t.Fatal(err)
	}
	ws, err := unix.IoctlGetWinsize(p.(*unixPTY).fd, unix.TIOCGWINSZ)
	if err != nil {
		t.Fatal(err)
	}
	if want := (unix.Winsize{Row: 30, Col: 100, Xpixel: 1000, Ypixel: 600}); *ws != want {
		t.Fatalf("window size %+v, want %+v", *ws, want)
	}
}
