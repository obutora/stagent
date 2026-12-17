// Package privacy tells which macOS privacy permissions (TCC) stagent has:
// the bridge's privacy.status (PROTOCOL.md).
//
// The shells and agents of the app's own Mac run under holders started
// from a launchd job in the GUI login session (proc.StartHolder), and TCC
// holds the stagent executable responsible for them, not the app. A
// permission therefore reads right only in a process started the same way:
// the bridge, a child of the app, would read the app's. Status starts
// `stagent privacy-probe <out>` from such a job and reads what it writes.
package privacy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/obutora/stagent/internal/wire"
)

// probeWait bounds one probe, from starting its job to reading its answer.
const probeWait = 10 * time.Second

// pollEvery is how often the answer of the probe is looked for.
const pollEvery = 50 * time.Millisecond

// services are the permissions privacy.status reports on macOS, in order.
var services = []string{wire.PrivacyFullDiskAccess, wire.PrivacyScreenRecording}

// openStatus is the status a permission has when opening the file it
// guards ended with err: opened is granted, refused (EPERM, EACCES) is
// denied, anything else (the file missing, ...) tells nothing.
func openStatus(err error) string {
	switch {
	case err == nil:
		return wire.PrivacyGranted
	case errors.Is(err, fs.ErrPermission):
		return wire.PrivacyDenied
	}
	return wire.PrivacyUnknown
}

// callStatus is the status a permission has when the call asking whether
// it is granted answered ok, or could not be made (err).
func callStatus(ok bool, err error) string {
	switch {
	case err != nil:
		return wire.PrivacyUnknown
	case ok:
		return wire.PrivacyGranted
	}
	return wire.PrivacyDenied
}

// appBundle is the .app bundle exe is the executable of
// (<bundle>.app/Contents/MacOS/<exe>), or "" when it is in none.
func appBundle(exe string) string {
	macOS := filepath.Dir(exe)
	if filepath.Base(macOS) != "MacOS" {
		return ""
	}
	contents := filepath.Dir(macOS)
	if filepath.Base(contents) != "Contents" {
		return ""
	}
	app := filepath.Dir(contents)
	if filepath.Ext(app) != ".app" || filepath.Base(app) == ".app" {
		return ""
	}
	return app
}

// resolved is exe with its symlinks resolved, or "" when that fails.
func resolved(exe string, err error) string {
	if err != nil || exe == "" {
		return ""
	}
	p, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return ""
	}
	return p
}

// result is the answer for executable (resolved; "" when unknown) and the
// status of each service, in the order of services.
func result(executable string, statuses ...string) wire.PrivacyStatusResult {
	res := wire.PrivacyStatusResult{Executable: executable, AppPath: appBundle(executable)}
	for i, s := range services {
		st := wire.PrivacyUnknown
		if i < len(statuses) {
			st = statuses[i]
		}
		res.Services = append(res.Services, wire.PrivacyService{Service: s, Status: st})
	}
	return res
}

// normalize keeps the answer of a probe to what privacy.status promises:
// every service of services once, in order, a status outside the three
// read as unknown (a service the probe did not report included), and
// app_path derived from executable.
func normalize(got wire.PrivacyStatusResult) wire.PrivacyStatusResult {
	statuses := make([]string, len(services))
	for i, s := range services {
		statuses[i] = wire.PrivacyUnknown
		for _, g := range got.Services {
			if g.Service != s {
				continue
			}
			switch g.Status {
			case wire.PrivacyGranted, wire.PrivacyDenied:
				statuses[i] = g.Status
			}
		}
	}
	return result(got.Executable, statuses...)
}

// writeResult writes res to path, readable by its owner only, as a whole:
// collect never reads it half-written.
func writeResult(path string, res wire.PrivacyStatusResult) error {
	b, err := json.Marshal(res)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// collect has start arrange for the probe to write its answer to out and
// waits up to wait for it. When start fails, ctx ends or the wait runs out,
// stop is called and fallback answers; err tells why. out is removed
// either way.
func collect(ctx context.Context, out string, wait time.Duration, start func() error, stop func(), fallback wire.PrivacyStatusResult) (wire.PrivacyStatusResult, error) {
	if err := start(); err != nil {
		return fallback, err
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	for {
		b, err := os.ReadFile(out)
		if err == nil {
			os.Remove(out)
			var got wire.PrivacyStatusResult
			if err := json.Unmarshal(b, &got); err != nil {
				return fallback, fmt.Errorf("the probe's answer: %w", err)
			}
			return normalize(got), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			stop()
			os.Remove(out)
			return fallback, err
		}
		select {
		case <-tick.C:
			continue
		case <-ctx.Done():
			err = context.Cause(ctx)
		case <-timer.C:
			err = fmt.Errorf("the probe did not answer in %v", wait)
		}
		stop()
		os.Remove(out)
		os.Remove(out + ".tmp")
		return fallback, err
	}
}

// sweep removes the answers in dir older than before: a probe that wrote
// after its Status gave up leaves one behind. Younger ones may be another
// bridge's probe still being waited for.
func sweep(dir string, before time.Time) {
	for _, pattern := range []string{"privacy-*.json", "privacy-*.json.tmp"} {
		matches, _ := filepath.Glob(filepath.Join(dir, pattern))
		for _, m := range matches {
			if fi, err := os.Lstat(m); err == nil && fi.Mode().IsRegular() && fi.ModTime().Before(before) {
				os.Remove(m)
			}
		}
	}
}

// newName returns a fresh "privacy-<12 hex>" name for the probe's job and
// its answer file.
func newName() (string, error) {
	var rb [6]byte
	if _, err := rand.Read(rb[:]); err != nil {
		return "", err
	}
	return "privacy-" + hex.EncodeToString(rb[:]), nil
}
