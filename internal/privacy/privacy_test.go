package privacy

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/wire"
)

// Opening TCC.db tells Full Disk Access only when it opens or is refused;
// a missing file (another macOS, no TCC) tells nothing.
func TestOpenStatus(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{nil, wire.PrivacyGranted},
		{&fs.PathError{Op: "open", Path: "TCC.db", Err: syscall.EPERM}, wire.PrivacyDenied},
		{&fs.PathError{Op: "open", Path: "TCC.db", Err: syscall.EACCES}, wire.PrivacyDenied},
		{&fs.PathError{Op: "open", Path: "TCC.db", Err: syscall.ENOENT}, wire.PrivacyUnknown},
		{errors.New("other"), wire.PrivacyUnknown},
	} {
		if got := openStatus(c.err); got != c.want {
			t.Errorf("openStatus(%v) = %q, want %q", c.err, got, c.want)
		}
	}
	if got := callStatus(true, errors.New("no CoreGraphics")); got != wire.PrivacyUnknown {
		t.Errorf("callStatus of a failed call = %q, want unknown", got)
	}
	if got := callStatus(false, nil); got != wire.PrivacyDenied {
		t.Errorf("callStatus(false) = %q, want denied", got)
	}
}

func TestAppBundle(t *testing.T) {
	for exe, want := range map[string]string{
		"/Users/u/.ssh-term/agent/SSH Term Agent.app/Contents/MacOS/stagent":                            "/Users/u/.ssh-term/agent/SSH Term Agent.app",
		"/Applications/SSH Term Desktop.app/Contents/Helpers/SSH Term Agent.app/Contents/MacOS/stagent": "/Applications/SSH Term Desktop.app/Contents/Helpers/SSH Term Agent.app",
		"/Users/u/.ssh-term/agent/bin/stagent":                                                          "",
		"/Applications/SSH Term Desktop.app/Contents/MacOS/x":                                           "/Applications/SSH Term Desktop.app",
		"/opt/x/Contents/MacOS/stagent":                                                                 "",
		"/opt/x.app/MacOS/stagent":                                                                      "",
		"/opt/x.app/Contents/Resources/stagent":                                                         "",
		"/.app/Contents/MacOS/stagent":                                                                  "",
		"":                                                                                              "",
	} {
		if got := appBundle(exe); got != want {
			t.Errorf("appBundle(%q) = %q, want %q", exe, got, want)
		}
	}
}

// What a probe writes reaches the app as privacy.status promises it: the
// known services in order, an unknown status or a missing service read as
// unknown, a service it does not know dropped, app_path its own.
func TestNormalize(t *testing.T) {
	got := normalize(wire.PrivacyStatusResult{
		Services: []wire.PrivacyService{
			{Service: wire.PrivacyScreenRecording, Status: "restricted"},
			{Service: "camera", Status: wire.PrivacyGranted},
		},
		Executable: "/a/B.app/Contents/MacOS/stagent",
		AppPath:    "/elsewhere",
	})
	want := wire.PrivacyStatusResult{
		Services: []wire.PrivacyService{
			{Service: wire.PrivacyFullDiskAccess, Status: wire.PrivacyUnknown},
			{Service: wire.PrivacyScreenRecording, Status: wire.PrivacyUnknown},
		},
		Executable: "/a/B.app/Contents/MacOS/stagent",
		AppPath:    "/a/B.app",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("normalize = %+v, want %+v", got, want)
	}
}

func TestCollectReadsTheAnswer(t *testing.T) {
	out := filepath.Join(t.TempDir(), "privacy-x.json")
	answer := result("/a/B.app/Contents/MacOS/stagent", wire.PrivacyGranted, wire.PrivacyDenied)
	stopped := false
	got, err := collect(context.Background(), out, 5*time.Second,
		func() error {
			go func() {
				time.Sleep(2 * pollEvery)
				writeResult(out, answer)
			}()
			return nil
		},
		func() { stopped = true },
		result(""))
	if err != nil || !reflect.DeepEqual(got, answer) {
		t.Fatalf("collect = %+v, %v; want %+v", got, err, answer)
	}
	if stopped {
		t.Error("stop was called after an answer")
	}
	if _, err := os.Stat(out); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the answer file is left: %v", err)
	}
}

// No GUI login (the job refused), a probe that never answers or a bridge
// going away: every service unknown, never an error to the app.
func TestCollectFallsBackToUnknown(t *testing.T) {
	fallback := result("/x/stagent")
	refused := errors.New("launchctl bootstrap gui/501: Bootstrap failed: 125")
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for name, c := range map[string]struct {
		ctx      context.Context
		start    func() error
		wantStop bool
	}{
		"refused": {context.Background(), func() error { return refused }, false},
		"silent":  {context.Background(), func() error { return nil }, true},
		"ended":   {cancelled, func() error { return nil }, true},
	} {
		out := filepath.Join(t.TempDir(), "privacy-x.json")
		stopped := false
		got, err := collect(c.ctx, out, 3*pollEvery, c.start, func() { stopped = true }, fallback)
		if err == nil || !reflect.DeepEqual(got, fallback) {
			t.Errorf("%s: collect = %+v, %v; want the fallback and why", name, got, err)
		}
		if stopped != c.wantStop {
			t.Errorf("%s: stopped = %v, want %v", name, stopped, c.wantStop)
		}
	}
	for _, s := range fallback.Services {
		if s.Status != wire.PrivacyUnknown {
			t.Errorf("fallback %s = %q, want unknown", s.Service, s.Status)
		}
	}
}

// An answer that does not decode is no answer.
func TestCollectBadAnswer(t *testing.T) {
	out := filepath.Join(t.TempDir(), "privacy-x.json")
	fallback := result("")
	got, err := collect(context.Background(), out, time.Second,
		func() error { return os.WriteFile(out, []byte("{"), 0o600) },
		func() {}, fallback)
	if err == nil || !reflect.DeepEqual(got, fallback) {
		t.Errorf("collect = %+v, %v; want the fallback and why", got, err)
	}
}

// A probe that answered after its Status gave up leaves its answer behind:
// the next Status removes it, but not an answer another bridge may still
// be waiting for.
func TestSweepRemovesOnlyStaleAnswers(t *testing.T) {
	dir := t.TempDir()
	stale := filepath.Join(dir, "privacy-aaaaaaaaaaaa.json")
	staleTmp := filepath.Join(dir, "privacy-bbbbbbbbbbbb.json.tmp")
	fresh := filepath.Join(dir, "privacy-cccccccccccc.json")
	other := filepath.Join(dir, "daemon.pid")
	old := time.Now().Add(-time.Hour)
	for _, p := range []string{stale, staleTmp, fresh, other} {
		if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{stale, staleTmp, other} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	sweep(dir, time.Now().Add(-time.Minute))
	for p, want := range map[string]bool{stale: false, staleTmp: false, fresh: true, other: true} {
		_, err := os.Stat(p)
		if got := err == nil; got != want {
			t.Errorf("%s exists = %v, want %v", filepath.Base(p), got, want)
		}
	}
}
