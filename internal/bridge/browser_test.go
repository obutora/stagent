//go:build unix

package bridge

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/obutora/stagent/internal/daemonclient"
	"github.com/obutora/stagent/internal/loginenv"
	"github.com/obutora/stagent/internal/paths"
	"github.com/obutora/stagent/internal/wire"
)

// spawnEnv starts a bridge, has it spawn p and returns the environment
// the holder would have started with.
func spawnEnv(t *testing.T, p wire.SpawnParams, prepare func(l *paths.Layout)) []string {
	t.Helper()
	var env []string
	l, a := startBridge(t, func(b *Bridge) {
		b.spawnProc = func(_ string, _ []string, _ string, e []string, _ string) (int, error) {
			env = e
			return 0, errors.New("not started in tests")
		}
	})
	if prepare != nil {
		prepare(l)
	}
	p.Cols, p.Rows = 80, 24
	a.call(t, wire.MethodSessionSpawn, p, nil)
	if env == nil {
		t.Fatal("no holder was started")
	}
	return env
}

// A kept shell's BROWSER runs `stagent open`, so what a program opens
// there opens in the app; a BROWSER the user has stays, and
// disable_shell_browser leaves it unset, as it does for any other program.
func TestKeptShellBrowser(t *testing.T) {
	// STAGENT_EXE stands for the stagent binary: it prints its arguments.
	fake := filepath.Join(t.TempDir(), "stagent")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(daemonclient.EnvExe, fake)
	t.Setenv("BROWSER", "")
	os.Unsetenv("BROWSER")

	browser := loginenv.Get(spawnEnv(t, wire.SpawnParams{Shell: true}, nil), "BROWSER")
	if browser == "" {
		t.Fatal("kept shell without BROWSER")
	}
	out, err := exec.Command(browser, "http://localhost:5173/?a=b c").Output()
	if err != nil || string(out) != "open http://localhost:5173/?a=b c\n" {
		t.Fatalf("BROWSER %s ran %q, %v; want stagent open with the URL", browser, out, err)
	}

	if got := loginenv.Get(spawnEnv(t, wire.SpawnParams{Command: []string{"vim"}}, nil), "BROWSER"); got != "" {
		t.Errorf("a program that is not a kept shell got BROWSER=%s", got)
	}
	disabled := func(l *paths.Layout) {
		if err := os.WriteFile(l.Config, []byte(`{"disable_shell_browser":true}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := loginenv.Get(spawnEnv(t, wire.SpawnParams{Shell: true}, disabled), "BROWSER"); got != "" {
		t.Errorf("disable_shell_browser: BROWSER=%s", got)
	}

	t.Setenv("BROWSER", "firefox")
	if got := loginenv.Get(spawnEnv(t, wire.SpawnParams{Shell: true}, nil), "BROWSER"); got != "firefox" {
		t.Errorf("the user's BROWSER became %s", got)
	}
}
