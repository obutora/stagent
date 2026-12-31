//go:build !windows

package e2e

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/daemonclient"
	"github.com/obutora/stagent/internal/ipc"
	"github.com/obutora/stagent/internal/paths"
	"github.com/obutora/stagent/internal/pathstest"
	"github.com/obutora/stagent/internal/proc"
	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/wire"
)

// uninstallReport is what these tests read of `stagent uninstall --json`.
type uninstallReport struct {
	Steps   []json.RawMessage `json:"steps"`
	Failed  []json.RawMessage `json:"failed"`
	Running []struct {
		ID  string `json:"id"`
		Cwd string `json:"cwd"`
	} `json:"running"`
}

// startUninstallable installs stagent in a home of its own and starts a
// session there that ends on a hangup only. It returns the home's layout,
// `stagent uninstall --json <args>` on it, and the session.
func startUninstallable(t *testing.T) (l *paths.Layout, uninstall func(args ...string) uninstallReport, s wire.Session) {
	t.Helper()
	built := compileStagent(t)
	home := t.TempDir()
	l = pathstest.SetHome(t, home)
	t.Setenv("HOME", home)
	t.Setenv(daemonclient.EnvExe, l.Bin)
	if err := os.MkdirAll(l.BinDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(built, l.Bin); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(l.Bin, "install", "--json").CombinedOutput(); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	uninstall = func(args ...string) uninstallReport {
		t.Helper()
		out, err := exec.Command(l.Bin, append([]string{"uninstall", "--json"}, args...)...).Output()
		if err != nil {
			t.Fatalf("uninstall %v: %v\n%s", args, err, out)
		}
		var r uninstallReport
		if err := json.Unmarshal(out, &r); err != nil {
			t.Fatalf("uninstall %v: %v\n%s", args, err, out)
		}
		return r
	}

	const id = "00000000000000e1"
	holder := exec.Command(l.Bin, "run", "--detached", "--id", id, "--", "sleep", "120")
	holder.Dir = home
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() {
		holder.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		holder.Process.Kill()
		<-exited
		if p, err := os.FindProcess(s.PID); err == nil && s.PID > 0 && proc.Alive(s.PID) {
			p.Kill()
		}
		shutdownDaemon(l)
	})
	deadline := time.Now().Add(waitLong)
	for askHolder(l, id, wire.MethodSessionInfo, wire.SessionRef{ID: id}, &s) != nil || s.PID == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the holder never answered")
		}
		time.Sleep(50 * time.Millisecond)
	}
	return l, uninstall, s
}

func askHolder(l *paths.Layout, id, method string, params, result any) error {
	conn, err := ipc.Dial(l.HolderAddr(id), time.Second)
	if err != nil {
		return err
	}
	c := rpc.NewClient(conn, nil)
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return c.Call(ctx, method, params, result)
}

// `uninstall --level purge --unless-running` leaves a running session and
// everything it needs alone, also right after the daemon was stopped, when
// only the holder knows of it. Once the session was hung up it uninstalls.
func TestPurgeUnlessRunningWaitsForTheSession(t *testing.T) {
	l, uninstall, s := startUninstallable(t)
	uninstall("--level", "stop")

	r := uninstall("--level", "purge", "--unless-running")
	if len(r.Running) != 1 || r.Running[0].ID != s.ID || r.Running[0].Cwd != s.Cwd || len(r.Steps) != 0 {
		t.Fatalf("report %+v, want session %s running and no steps", r, s.ID)
	}
	if !proc.Alive(s.PID) {
		t.Fatal("the session's program was ended")
	}
	if err := askHolder(l, s.ID, wire.MethodSessionInfo, wire.SessionRef{ID: s.ID}, nil); err != nil {
		t.Fatalf("the session cannot be reached any more: %v", err)
	}
	if _, err := os.Stat(l.Bin); err != nil {
		t.Fatal(err)
	}

	if err := askHolder(l, s.ID, wire.MethodSessionSignal, wire.SignalParams{ID: s.ID, Signal: wire.SignalHangup}, nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(waitLong)
	for {
		r = uninstall("--level", "purge", "--unless-running")
		if len(r.Running) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("still running after the hangup: %+v", r.Running)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Dir(l.Root)); !os.IsNotExist(err) || len(r.Failed) != 0 {
		t.Fatalf("not uninstalled: %v, failed %s", err, r.Failed)
	}
}

// Without the flag a purge ends no session, but nobody can reach it any
// more: its holder's socket is deleted, and `failed` does not say so. That
// is why the apps pass `--unless-running`.
func TestPurgeLeavesARunningSessionOutOfReach(t *testing.T) {
	l, uninstall, s := startUninstallable(t)
	if r := uninstall("--level", "purge"); len(r.Failed) != 0 {
		t.Fatalf("failed %s", r.Failed)
	}
	if !proc.Alive(s.PID) || !proc.Alive(s.HolderPID) {
		t.Fatal("the purge ended the session")
	}
	if err := askHolder(l, s.ID, wire.MethodSessionInfo, wire.SessionRef{ID: s.ID}, nil); err == nil {
		t.Fatal("the session still answers")
	}
}
