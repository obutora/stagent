package privacy

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ebitengine/purego"

	"github.com/obutora/stagent/internal/proc"
	"github.com/obutora/stagent/internal/wire"
)

// Status answers privacy.status for exe, the stagent the holders are
// started with, probing from a launchd job in the GUI login session; dir
// (private to the user) takes the job's plist and the answer, logPath the
// probe's stderr. setupErr is why exe or dir cannot be used (exe stays in
// the answer when it is known). Without a GUI login, when the probe does
// not answer within probeWait or ctx ends, every service is unknown and
// err tells why.
func Status(ctx context.Context, exe string, setupErr error, dir, logPath string) (wire.PrivacyStatusResult, error) {
	fallback := result(resolved(exe, nil))
	if setupErr != nil {
		return fallback, setupErr
	}
	sweep(dir, time.Now().Add(-2*probeWait))
	name, err := newName()
	if err != nil {
		return fallback, err
	}
	out := filepath.Join(dir, name+".json")
	return collect(ctx, out, probeWait,
		func() error { return proc.BootstrapGUIJob(name, exe, []string{"privacy-probe", out}, dir, logPath) },
		func() { proc.BootoutGUIJob(name) },
		fallback)
}

// ProbeMain is `stagent privacy-probe <out.json>`, run by the job of
// Status: it writes what it finds to out, then removes its job (launchd
// stops this process there).
func ProbeMain(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: stagent privacy-probe <out.json>")
		return 2
	}
	out := args[0]
	defer proc.BootoutGUIJob(strings.TrimSuffix(filepath.Base(out), ".json"))
	if err := writeResult(out, probe(os.Executable, os.UserHomeDir, "/", screenCaptureAccess)); err != nil {
		fmt.Fprintln(os.Stderr, "stagent privacy-probe:", err)
		return 1
	}
	return 0
}

// tccDB is a TCC database: the user's under their home, the system's
// under /. Only a process with Full Disk Access may open them.
const tccDB = "Library/Application Support/com.apple.TCC/TCC.db"

// probe finds the permissions of this process, root being / (the system's
// TCC database is under it). Nothing it does makes macOS ask the user.
func probe(exe func() (string, error), home func() (string, error), root string, screen func() (bool, error)) wire.PrivacyStatusResult {
	return result(resolved(exe()), fullDiskAccess(home, root), callStatus(screen()))
}

// fullDiskAccess opens the user's TCC database, then, when that tells
// nothing (some Macs on macOS 27 have none), the system's under root.
func fullDiskAccess(home func() (string, error), root string) string {
	if h, err := home(); err == nil && h != "" {
		if st := openStatus(openClose(filepath.Join(h, tccDB))); st != wire.PrivacyUnknown {
			return st
		}
	}
	return openStatus(openClose(filepath.Join(root, tccDB)))
}

// openClose opens path for reading and closes it at once.
func openClose(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	return f.Close()
}

const coreGraphics = "/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics"

// screenCaptureAccess is CGPreflightScreenCaptureAccess: whether this
// process may record the screen. Unlike CGRequestScreenCaptureAccess it
// never asks the user.
func screenCaptureAccess() (ok bool, err error) {
	// purego panics on a malformed registration; never take the probe down.
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("%v", p)
		}
	}()
	lib, err := purego.Dlopen(coreGraphics, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return false, fmt.Errorf("dlopen %s: %w", coreGraphics, err)
	}
	sym, err := purego.Dlsym(lib, "CGPreflightScreenCaptureAccess")
	if err != nil {
		return false, fmt.Errorf("dlsym CGPreflightScreenCaptureAccess: %w", err)
	}
	var preflight func() bool
	purego.RegisterFunc(&preflight, sym)
	return preflight(), nil
}
