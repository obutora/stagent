package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/usage"
	"github.com/obutora/stagent/internal/wire"
)

// fakeInternet answers every HTTP request the process sends to a host
// other than this machine, and tells the hosts asked for.
type fakeInternet struct {
	real http.RoundTripper
	srv  *url.URL
	seen chan string
}

func (f *fakeInternet) RoundTrip(r *http.Request) (*http.Response, error) {
	f.seen <- r.URL.Host
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = f.srv.Scheme, f.srv.Host
	return f.real.RoundTrip(r)
}

// catchInternet puts a fake server in the place of the internet until the
// test ends.
func catchInternet(t *testing.T) *fakeInternet {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("{}")) }))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeInternet{real: http.DefaultTransport, srv: u, seen: make(chan string, 64)}
	http.DefaultTransport = f
	t.Cleanup(func() { http.DefaultTransport = f.real })
	return f
}

// The ledger of the network (the app's network-ledger.json) has no
// automatic entry of stagent's: with no config of the user's, an agent
// that finishes, asks and fails, and the app in front with its usage
// screen open, send nothing. The same run sends to the listed hosts once
// they are turned on, so the fake does catch what would go out.
func TestNothingLeavesTheHostByDefault(t *testing.T) {
	internet := catchInternet(t)
	e := startDaemon(t, wire.Config{}, Options{
		PrivateAPITick: 5 * time.Millisecond,
		// The hosts are the real ones; the logins are the test home's.
		PrivateAPI: usage.PrivateAPI{},
	})
	for path, login := range map[string]string{
		".claude/.credentials.json": `{"claudeAiOauth":{"accessToken":"test","expiresAt":4102444800000}}`,
		".codex/auth.json":          `{"tokens":{"access_token":"test","account_id":"acct-1"}}`,
	} {
		path = filepath.Join(e.layout.Home, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(login), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	watcher, events := e.client()
	call(t, watcher, wire.MethodWatch, wire.WatchParams{}, nil)

	// The app away (pushes are held back while it is in front), then in
	// front with the usage screen open.
	use := func(id string) {
		t.Helper()
		call(t, watcher, wire.MethodPresenceSet, wire.PresenceSetParams{Foreground: false}, nil)
		h := e.register(testSession(id))
		e.hook(stop(id))
		await(t, events, "the turn's end in-app", notificationWith(reasonTurnComplete))
		h.Notify(wire.MethodHolderEnded, wire.ClosedParams{ID: id, ExitCode: 2})
		await(t, events, "the exit in-app", notificationWith(reasonExited))
		time.Sleep(200 * time.Millisecond) // past the debounce and the digest window
		call(t, watcher, wire.MethodPresenceSet, wire.PresenceSetParams{Foreground: true}, nil)
		call(t, watcher, wire.MethodUsageGet, wire.UsageGetParams{RefreshLimits: true}, &wire.UsageGetResult{})
		time.Sleep(100 * time.Millisecond)
	}
	call(t, watcher, wire.MethodConfigSet, wire.ConfigSetParams{Config: json.RawMessage(`{"notify": {"debounce_ms": 30, "digest_window_ms": 30}}`)}, nil)
	use("00000000000000c1")
	select {
	case host := <-internet.seen:
		t.Fatalf("a request went to %s with the default config", host)
	default:
	}

	call(t, watcher, wire.MethodConfigSet, wire.ConfigSetParams{Config: json.RawMessage(
		`{"notify": {"ntfy": {"enabled": true, "topic": "t"}}, "usage": {"private_api": {"claude": true, "codex": true}}}`)}, nil)
	use("00000000000000c2")
	want := map[string]bool{"ntfy.sh": true, "api.anthropic.com": true, "chatgpt.com": true}
	for deadline := time.After(5 * time.Second); len(want) > 0; {
		select {
		case host := <-internet.seen:
			delete(want, host)
		case <-deadline:
			t.Fatalf("nothing went to %v once turned on", want)
		}
	}
}
