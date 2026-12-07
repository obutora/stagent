package daemon

import (
	"net/url"

	"github.com/obutora/stagent/internal/wire"
)

// browserOpen sends p's URL to the apps that watch (`stagent open`, the
// BROWSER of kept shells): to those in the foreground when any is, where
// the user is, else to every one. The app opens it on its own machine,
// forwarding a localhost URL's port first.
func (d *Daemon) browserOpen(p wire.BrowserOpenParams) (wire.BrowserOpenResult, error) {
	u, err := url.Parse(p.URL)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return wire.BrowserOpenResult{}, wire.Errorf(wire.ErrBadRequest, "browser.open: %q is not an http or https URL", p.URL)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var to []*connState
	for cs := range d.watchers {
		if cs.foreground {
			to = append(to, cs)
		}
	}
	if len(to) == 0 {
		for cs := range d.watchers {
			to = append(to, cs)
		}
	}
	m := notification(wire.NotifyOpenURL, p)
	for _, cs := range to {
		cs.out.push(m)
	}
	return wire.BrowserOpenResult{Apps: len(to)}, nil
}
