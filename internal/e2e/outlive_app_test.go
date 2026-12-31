//go:build linux

package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/obutora/stagent/internal/daemonclient"
	"github.com/obutora/stagent/internal/paths"
	"github.com/obutora/stagent/internal/proc"
	"github.com/obutora/stagent/internal/wire"
)

// lastingClaude is a stand-in for Claude Code that prints more than a
// screen, then answers each line with its pid, so an answer tells which
// process gave it.
const lastingClaude = `#!/bin/sh
stty -echo
i=1; while [ $i -le 100 ]; do echo "history-$i."; i=$((i+1)); done
echo READY
while read l; do echo "<$l from $$>"; done
`

// Deleting the app leaves its agents running (#2495): the app only holds a
// `stagent bridge`, on this machine or at the end of an SSH connection.
// With the app gone and its folder deleted, the same agent process is
// listed by `stagent ls`, takes input through `stagent attach` and has kept
// its output.
func TestAgentOutlivesTheDeletedApp(t *testing.T) {
	built := buildStagent(t)
	for _, tc := range []struct {
		name string
		end  func(*app)
	}{
		{"quit", func(a *app) { a.hangUp() }},
		{"killed", func(a *app) { a.kill() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, home := persistHome(t)
			t.Setenv(daemonclient.EnvExe, l.Bin)
			// As the Linux app does: it carries a stagent in its folder,
			// copies it to the home and runs the bridge from there.
			appDir := filepath.Join(t.TempDir(), "sshterm-desktop")
			copyExecutable(t, built, filepath.Join(appDir, "stagent"))
			copyExecutable(t, filepath.Join(appDir, "stagent"), l.Bin)
			claude := filepath.Join(t.TempDir(), "claude")
			if err := os.WriteFile(claude, []byte(lastingClaude), 0o755); err != nil {
				t.Fatal(err)
			}

			a := startBridgeFor(t, l.Bin, home, appDir)
			var sp wire.SpawnResult
			a.call(t, wire.MethodSessionSpawn, wire.SpawnParams{Command: []string{claude}, Cols: 80, Rows: 24}, &sp)
			id, pid := sp.Session.ID, sp.Session.PID
			t.Cleanup(func() { syscall.Kill(sp.Session.HolderPID, syscall.SIGKILL) })
			waitScrollback(t, a, id, "READY")
			a.call(t, wire.MethodSessionInput, wire.InputParams{ID: id, Text: "before", Submit: true}, nil)
			before := fmt.Sprintf("<before from %d>", pid)
			waitScrollback(t, a, id, before)

			tc.end(a)
			if err := os.RemoveAll(appDir); err != nil {
				t.Fatal(err)
			}
			// Longer than the holder and the daemon take to notice.
			time.Sleep(time.Second)

			if !proc.Alive(pid) {
				t.Fatalf("the agent (pid %d) ended with the app", pid)
			}
			if s := listed(t, l, id); s.PID != pid || s.Harness != wire.HarnessClaude || s.ExitCode != nil {
				t.Fatalf("stagent ls lists the session as %+v, want claude running as pid %d", s, pid)
			}
			attachAndType(t, l, id, before, "after", fmt.Sprintf("<after from %d>", pid))
			if s := listed(t, l, id); s.ExitCode != nil {
				t.Fatalf("the session ended with the detach: %+v", s)
			}

			// The app installed again finds all of the output, also what
			// had scrolled off the screen.
			again := startBridgeFor(t, l.Bin, home, home)
			for _, want := range []string{"history-1.", before, fmt.Sprintf("<after from %d>", pid)} {
				waitScrollback(t, again, id, want)
			}
		})
	}
}

// listed is session id as `stagent ls --json` prints it.
func listed(t *testing.T, l *paths.Layout, id string) wire.Session {
	t.Helper()
	out, err := exec.Command(l.Bin, "ls", "--json").Output()
	if err != nil {
		t.Fatalf("stagent ls: %v", err)
	}
	var list wire.SessionsListResult
	if err := json.Unmarshal(out, &list); err != nil {
		t.Fatalf("stagent ls printed %s: %v", out, err)
	}
	i := slices.IndexFunc(list.Sessions, func(s wire.Session) bool { return s.ID == id })
	if i < 0 {
		t.Fatalf("stagent ls does not list %s: %s", id, out)
	}
	return list.Sessions[i]
}

// attachAndType runs `stagent attach id` in a terminal, waits until it
// shows the text shown, types line, waits for answer and detaches.
func attachAndType(t *testing.T, l *paths.Layout, id, shown, line, answer string) {
	t.Helper()
	cmd := exec.Command(l.Bin, "attach", id)
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer ptmx.Close()
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	defer cmd.Process.Kill()
	has := func(want string) func([]byte) bool {
		return func(b []byte) bool { return bytes.Contains(b, []byte(want)) }
	}
	var got []byte
	readLocal(t, ptmx, &got, "showed the output from before", has(shown))
	if strings.Contains(string(got), answer) {
		t.Fatalf("%q before it was asked for", answer)
	}
	ptmx.WriteString(line + "\r")
	readLocal(t, ptmx, &got, "showed the agent's answer", has(answer))
	ptmx.WriteString("\x1d") // Ctrl-]
	readLocal(t, ptmx, &got, "detached", has("[detached]"))
	select {
	case err := <-exited:
		if err != nil {
			t.Fatalf("stagent attach: %v", err)
		}
	case <-time.After(waitLong):
		t.Fatal("stagent attach did not exit after the detach key")
	}
}

func copyExecutable(t *testing.T, from, to string) {
	t.Helper()
	b, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, b, 0o755); err != nil {
		t.Fatal(err)
	}
}
