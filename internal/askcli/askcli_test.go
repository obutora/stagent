package askcli

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/daemon"
	"github.com/obutora/stagent/internal/daemonclient"
	"github.com/obutora/stagent/internal/harness"
	"github.com/obutora/stagent/internal/ipc"
	"github.com/obutora/stagent/internal/paths"
	"github.com/obutora/stagent/internal/pathstest"
	"github.com/obutora/stagent/internal/ptable"
	"github.com/obutora/stagent/internal/rpc"
	"github.com/obutora/stagent/internal/wire"
)

func skipWithoutAsks(t *testing.T) {
	t.Helper()
	if !wire.AsksServedOn(runtime.GOOS) {
		t.Skip("host questions are asked from Linux and macOS only")
	}
}

// layout isolates a stagent installation whose run directory is in the
// shared temporary directory, as a real one on Linux is: the home is too
// long for socket paths under it.
func layout(t *testing.T) *paths.Layout {
	t.Helper()
	home := filepath.Join(t.TempDir(), strings.Repeat("h", 100))
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	l := pathstest.SetHome(t, home)
	if !strings.HasPrefix(l.RunDir, os.TempDir()) {
		t.Fatalf("run directory %s is not in the shared temporary directory", l.RunDir)
	}
	return l
}

// startDaemon serves a daemon of l in-process; guard nil refuses nothing.
func startDaemon(t *testing.T, l *paths.Layout, cfg wire.Config, guard *harness.Guard) {
	t.Helper()
	if err := l.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(cfg)
	if err := os.WriteFile(l.Config, b, 0o600); err != nil {
		t.Fatal(err)
	}
	ln, err := ipc.Listen(l.DaemonAddr)
	if err != nil {
		t.Fatal(err)
	}
	d, err := daemon.New(daemon.Options{Layout: l, Logf: t.Logf, Guard: guard})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- d.Serve(ln) }()
	t.Cleanup(func() {
		d.Shutdown()
		<-done
	})
}

// app watches l's daemon for questions as SSH Term in the foreground does
// over the bridge.
func app(t *testing.T, l *paths.Layout) (*rpc.Client, chan *wire.Msg) {
	t.Helper()
	conn, err := daemonclient.Dial(l, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	msgs := make(chan *wire.Msg, 64)
	c := rpc.NewClient(conn, func(m *wire.Msg) { msgs <- m })
	t.Cleanup(func() { c.Close() })
	for _, m := range []struct {
		method string
		params any
	}{
		{wire.MethodWatch, wire.WatchParams{Ask: true}},
		{wire.MethodPresenceSet, wire.PresenceSetParams{Foreground: true}},
	} {
		if err := c.Call(context.Background(), m.method, m.params, nil); err != nil {
			t.Fatal(err)
		}
	}
	return c, msgs
}

func opened(t *testing.T, msgs chan *wire.Msg) wire.HostAsk {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case m := <-msgs:
			if m.Method == wire.NotifyAskOpened {
				var a wire.HostAsk
				json.Unmarshal(m.Params, &a)
				return a
			}
		case <-deadline:
			t.Fatal("no question reached the app")
		}
	}
}

// result is how one `stagent ask` ended.
type result struct {
	code           int
	stdout, stderr string
}

// ask runs `stagent ask args…` against l in the background.
func ask(l *paths.Layout, dial func(*paths.Layout) (net.Conn, error), args ...string) <-chan result {
	if dial == nil {
		dial = func(l *paths.Layout) (net.Conn, error) { return daemonclient.Dial(l, time.Second) }
	}
	out := make(chan result, 1)
	go func() {
		var stdout, stderr bytes.Buffer
		code := run(args, &stdout, &stderr, env{
			layout: l,
			dial:   dial,
			from:   func() wire.AskFrom { return wire.AskFrom{Command: "sh ./deploy.sh", Cwd: "/srv/app"} },
			goos:   runtime.GOOS,
		})
		out <- result{code, stdout.String(), stderr.String()}
	}()
	return out
}

func ended(t *testing.T, r <-chan result) result {
	t.Helper()
	select {
	case res := <-r:
		return res
	case <-time.After(10 * time.Second):
		t.Fatal("stagent ask did not end")
	}
	return result{}
}

var deploy = []string{"本番に deploy する？", "--choice", "yes", "--choice", "no"}

// Exit 0 prints the choice picked, 1 is a question closed without one,
// 2 one nobody answered in time, 3 one nobody can answer, 4 one refused.
func TestExitStatuses(t *testing.T) {
	skipWithoutAsks(t)
	t.Run("chosen", func(t *testing.T) {
		l := layout(t)
		startDaemon(t, l, wire.Config{}, nil)
		c, msgs := app(t, l)
		r := ask(l, nil, deploy...)
		a := opened(t, msgs)
		if a.Prompt != "本番に deploy する？" || strings.Join(a.Choices, ",") != "yes,no" || a.From.Command != "sh ./deploy.sh" {
			t.Fatalf("the app got %+v", a)
		}
		if err := c.Call(context.Background(), wire.MethodAskAnswer, wire.AskAnswerParams{ID: a.ID, Choice: "yes"}, nil); err != nil {
			t.Fatal(err)
		}
		if res := ended(t, r); res.code != ExitChosen || res.stdout != "yes\n" {
			t.Fatalf("got %+v, want exit 0 printing yes", res)
		}
	})
	t.Run("dismissed", func(t *testing.T) {
		l := layout(t)
		startDaemon(t, l, wire.Config{}, nil)
		c, msgs := app(t, l)
		r := ask(l, nil, deploy...)
		a := opened(t, msgs)
		if err := c.Call(context.Background(), wire.MethodAskAnswer, wire.AskAnswerParams{ID: a.ID, Dismissed: true}, nil); err != nil {
			t.Fatal(err)
		}
		if res := ended(t, r); res.code != ExitDismissed || res.stdout != "" {
			t.Fatalf("got %+v, want exit 1", res)
		}
	})
	t.Run("timed out", func(t *testing.T) {
		l := layout(t)
		startDaemon(t, l, wire.Config{}, nil)
		_, msgs := app(t, l)
		r := ask(l, nil, append(deploy, "--timeout", "1")...)
		opened(t, msgs)
		if res := ended(t, r); res.code != ExitTimedOut || res.stdout != "" {
			t.Fatalf("got %+v, want exit 2", res)
		}
	})
	t.Run("no answerer", func(t *testing.T) {
		l := layout(t)
		startDaemon(t, l, wire.Config{}, nil)
		if res := ended(t, ask(l, nil, deploy...)); res.code != ExitNoAnswerer {
			t.Fatalf("got %+v, want exit 3", res)
		}
	})
	t.Run("agent refused", func(t *testing.T) {
		l := layout(t)
		startDaemon(t, l, wire.Config{}, &harness.Guard{Lineage: harness.Lineage{
			PeerPID: func(net.Conn) (int, error) { return 42, nil },
			Table: harness.Table{
				Process: func(pid int) (ptable.Proc, bool) {
					return ptable.Proc{PID: 42, PPID: 1, Name: "claude"}, pid == 42
				},
				Argv: func(int) ([]string, error) { return nil, os.ErrPermission },
			},
		}})
		res := ended(t, ask(l, nil, deploy...))
		if res.code != ExitRefused || !strings.Contains(res.stderr, wire.ErrAgentRefused) {
			t.Fatalf("got %+v, want exit 4 agent_refused", res)
		}
	})
	t.Run("past the limits", func(t *testing.T) {
		l := layout(t)
		startDaemon(t, l, wire.Config{}, nil)
		app(t, l)
		res := ended(t, ask(l, nil, "deploy?", "--choice", "yes"))
		if res.code != ExitRefused || !strings.Contains(res.stderr, wire.ErrBadRequest) {
			t.Fatalf("one choice: got %+v, want exit 4 bad_request", res)
		}
	})
	t.Run("turned off for this host", func(t *testing.T) {
		l := layout(t)
		startDaemon(t, l, wire.Config{AskBlocked: true}, nil)
		app(t, l)
		if res := ended(t, ask(l, nil, deploy...)); res.code != ExitRefused {
			t.Fatalf("got %+v, want exit 4", res)
		}
	})
	t.Run("bad arguments", func(t *testing.T) {
		l := layout(t)
		dialed := false
		dial := func(*paths.Layout) (net.Conn, error) { dialed = true; return nil, os.ErrNotExist }
		for _, args := range [][]string{
			{"--choice", "yes", "--choice", "no"},
			{"a", "b", "--choice", "yes", "--choice", "no"},
			append(deploy, "--timeout", "0"),
			append(deploy, "--color"),
		} {
			if res := ended(t, ask(l, dial, args...)); res.code != ExitRefused {
				t.Errorf("%q: got %+v, want exit 4", args, res)
			}
		}
		if dialed {
			t.Error("the daemon was dialed for bad arguments")
		}
	})
}

// A question is never sent through a stagent location another user could
// reach: a run directory open to the group or others, or one that is a
// symlink (checked as stagent's own directories are, not repaired), or a
// daemon socket another user serves (foreign_owner, ipc.Dial's refusal).
func TestRefusesUnsafeLocation(t *testing.T) {
	skipWithoutAsks(t)
	dialed := func(t *testing.T) (func(*paths.Layout) (net.Conn, error), *bool) {
		called := false
		return func(*paths.Layout) (net.Conn, error) {
			called = true
			return nil, os.ErrNotExist
		}, &called
	}
	t.Run("group can enter the run directory", func(t *testing.T) {
		l := layout(t)
		if err := os.Mkdir(l.RunDir, 0o700); err != nil {
			t.Fatal(err)
		}
		os.Chmod(l.RunDir, 0o770)
		dial, called := dialed(t)
		res := ended(t, ask(l, dial, deploy...))
		if res.code != ExitRefused || !strings.Contains(res.stderr, "accessible by other users") || *called {
			t.Fatalf("got %+v (dialed %v), want exit 4 before dialing", res, *called)
		}
		if st, _ := os.Stat(l.RunDir); st.Mode().Perm() != 0o770 {
			t.Errorf("the run directory was changed to %v", st.Mode())
		}
	})
	t.Run("run directory is a symlink", func(t *testing.T) {
		l := layout(t)
		target := t.TempDir()
		os.Chmod(target, 0o700)
		if err := os.Symlink(target, l.RunDir); err != nil {
			t.Fatal(err)
		}
		dial, called := dialed(t)
		res := ended(t, ask(l, dial, deploy...))
		if res.code != ExitRefused || *called {
			t.Fatalf("got %+v (dialed %v), want exit 4 before dialing", res, *called)
		}
	})
	t.Run("another user serves the daemon socket", func(t *testing.T) {
		l := layout(t)
		res := ended(t, ask(l, func(l *paths.Layout) (net.Conn, error) {
			return nil, &paths.OwnerError{Path: l.DaemonAddr, Owner: "mallory"}
		}, deploy...))
		if res.code != ExitRefused || !strings.Contains(res.stderr, "owned by another user (mallory)") {
			t.Fatalf("got %+v, want exit 4 foreign owner", res)
		}
	})
}

// A daemon that cannot be reached is a failure, not a refusal.
func TestDaemonUnreachable(t *testing.T) {
	skipWithoutAsks(t)
	l := layout(t)
	res := ended(t, ask(l, func(*paths.Layout) (net.Conn, error) { return nil, os.ErrDeadlineExceeded }, deploy...))
	if res.code != ExitFailed {
		t.Fatalf("got %+v, want exit 5", res)
	}
}
