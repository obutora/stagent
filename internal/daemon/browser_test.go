package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/obutora/stagent/internal/wire"
)

// `stagent open` (browser.open) sends the URL to the apps that watch: to
// the one in the foreground when there is one, else to every one, and
// tells how many it reached.
func TestBrowserOpenGoesToTheApps(t *testing.T) {
	e := startDaemon(t, fastConfig(), Options{})
	cli, _ := e.client()
	open := func(url string) wire.BrowserOpenResult {
		t.Helper()
		var res wire.BrowserOpenResult
		call(t, cli, wire.MethodBrowserOpen, wire.BrowserOpenParams{URL: url, SessionID: sid}, &res)
		return res
	}
	if res := open("http://localhost:5173/"); res.Apps != 0 {
		t.Fatalf("no app watches: reached %d", res.Apps)
	}

	phone, phoneEvents := e.client()
	call(t, phone, wire.MethodWatch, wire.WatchParams{}, nil)
	desktop, desktopEvents := e.client()
	call(t, desktop, wire.MethodWatch, wire.WatchParams{}, nil)
	call(t, desktop, wire.MethodPresenceSet, wire.PresenceSetParams{Foreground: true}, nil)
	opened := func(url string) func(*wire.Msg) bool {
		return func(m *wire.Msg) bool {
			var p wire.BrowserOpenParams
			return m.Method == wire.NotifyOpenURL && json.Unmarshal(m.Params, &p) == nil && p.URL == url && p.SessionID == sid
		}
	}

	if res := open("http://localhost:5173/"); res.Apps != 1 {
		t.Fatalf("one app in the foreground: reached %d", res.Apps)
	}
	await(t, desktopEvents, "open_url on the foreground app", opened("http://localhost:5173/"))

	call(t, desktop, wire.MethodPresenceSet, wire.PresenceSetParams{Foreground: false}, nil)
	if res := open("https://github.com/login/device"); res.Apps != 2 {
		t.Fatalf("none in the foreground: reached %d", res.Apps)
	}
	await(t, phoneEvents, "open_url on the phone", opened("https://github.com/login/device"))
	await(t, desktopEvents, "open_url on the desktop", opened("https://github.com/login/device"))

	for _, bad := range []string{"", "file:///etc/passwd", "javascript:alert(1)", "localhost:5173"} {
		var we *wire.Error
		err := cli.Call(context.Background(), wire.MethodBrowserOpen, wire.BrowserOpenParams{URL: bad}, nil)
		if !errors.As(err, &we) || we.Code != wire.ErrBadRequest {
			t.Errorf("open %q: %v, want bad_request", bad, err)
		}
	}
}
