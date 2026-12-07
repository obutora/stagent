package openurl

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/obutora/stagent/internal/wire"
)

// daemon answers browser.open with apps, or fails with err.
type daemon struct {
	method string
	params wire.BrowserOpenParams
	apps   int
	err    error
}

func (d *daemon) call(method string, params, result any) error {
	d.method = method
	b, _ := json.Marshal(params)
	json.Unmarshal(b, &d.params)
	if d.err != nil {
		return d.err
	}
	b, _ = json.Marshal(wire.BrowserOpenResult{Apps: d.apps})
	return json.Unmarshal(b, result)
}

// `stagent open URL` hands the URL and the session it runs in to the
// apps; when none takes it, it fails and shows the URL to open by hand.
func TestOpen(t *testing.T) {
	d := &daemon{apps: 1}
	var errOut bytes.Buffer
	if code := run([]string{"http://localhost:5173/"}, "0123456789abcdef", &errOut, d.call); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if d.method != wire.MethodBrowserOpen || d.params != (wire.BrowserOpenParams{URL: "http://localhost:5173/", SessionID: "0123456789abcdef"}) {
		t.Fatalf("called %s %+v", d.method, d.params)
	}

	for name, d := range map[string]*daemon{
		"no app":          {apps: 0},
		"daemon not up":   {err: errNoDaemon},
		"daemon refusing": {err: wire.Errorf(wire.ErrAgentRefused, "refused")},
	} {
		errOut.Reset()
		if code := run([]string{"https://github.com/login/device"}, "", &errOut, d.call); code != 1 {
			t.Errorf("%s: exit %d", name, code)
		}
		if !strings.Contains(errOut.String(), "https://github.com/login/device") {
			t.Errorf("%s: stderr %q lacks the URL", name, errOut.String())
		}
	}

	if code := run(nil, "", &errOut, (&daemon{}).call); code != 2 {
		t.Errorf("no URL: exit %d", code)
	}
}
