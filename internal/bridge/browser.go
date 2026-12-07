package bridge

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/obutora/stagent/internal/daemonclient"
	"github.com/obutora/stagent/internal/fsutil"
	"github.com/obutora/stagent/internal/loginenv"
	"github.com/obutora/stagent/internal/task"
)

// shellBrowser points BROWSER of a kept shell's environment at `stagent
// open`, so a page a program there opens — a dev server, a login — opens
// in the app's machine's browser. A BROWSER the user set stays, and
// config.json's disable_shell_browser leaves it alone.
//
// BROWSER names one program: tools split it into words in different ways
// or not at all (vite takes it whole), so it is a launcher next to the
// binary rather than "stagent open".
func (b *Bridge) shellBrowser(env []string) []string {
	if loginenv.Get(env, "BROWSER") != "" || task.SavedConfig(b.l.Config).DisableShellBrowser {
		return env
	}
	exe, err := daemonclient.Exe()
	if err != nil {
		return env
	}
	launcher, err := writeOpenLauncher(b.l.BinDir, exe)
	if err != nil {
		fmt.Fprintln(os.Stderr, "stagent bridge: BROWSER launcher:", err)
		return env
	}
	return append(env, "BROWSER="+launcher)
}

// writeOpenLauncher writes the program that runs `exe open` with its
// arguments into dir, unless it is already there as it should be, and
// returns its path.
func writeOpenLauncher(dir, exe string) (string, error) {
	path := filepath.Join(dir, "stagent-open")
	var content string
	if runtime.GOOS == "windows" {
		path += ".cmd"
		content = "@\"" + exe + "\" open %*\r\n"
	} else {
		content = "#!/bin/sh\n# BROWSER of stagent's kept shells\nexec '" +
			strings.ReplaceAll(exe, "'", `'\''`) + "' open \"$@\"\n"
	}
	if b, err := os.ReadFile(path); err == nil && bytes.Equal(b, []byte(content)) {
		return path, nil
	}
	if err := fsutil.WriteFileAtomicMode(path, []byte(content), 0o755); err != nil {
		return "", err
	}
	return path, nil
}
