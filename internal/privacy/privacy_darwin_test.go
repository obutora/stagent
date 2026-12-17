package privacy

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/obutora/stagent/internal/wire"
)

// The probe reports TCC.db opening as Full Disk Access, the preflight's
// answer as Screen Recording, and its own executable with symlinks
// resolved (bin/stagent links into the bundle).
func TestProbe(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root opens any file")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(root, "SSH Term Agent.app", "Contents", "MacOS", "stagent")
	link := filepath.Join(root, "bin", "stagent")
	for _, d := range []string{filepath.Dir(exe), filepath.Dir(link)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(exe, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(exe, link); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	db := filepath.Join(home, tccDB)
	if err := os.MkdirAll(filepath.Dir(db), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(db, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	exeOf := func() (string, error) { return link, nil }
	homeOf := func() (string, error) { return home, nil }
	status := func(r wire.PrivacyStatusResult) []string {
		var s []string
		for _, x := range r.Services {
			s = append(s, x.Status)
		}
		return s
	}

	got := probe(exeOf, homeOf, root, func() (bool, error) { return true, nil })
	if got.Executable != exe || got.AppPath != filepath.Join(root, "SSH Term Agent.app") {
		t.Errorf("executable %q app_path %q, want %q in its bundle", got.Executable, got.AppPath, exe)
	}
	if s := status(got); !reflect.DeepEqual(s, []string{wire.PrivacyGranted, wire.PrivacyGranted}) {
		t.Errorf("readable TCC.db, preflight true: %v", s)
	}

	if err := os.Chmod(db, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(db, 0o600) })
	got = probe(exeOf, homeOf, root, func() (bool, error) { return false, nil })
	if s := status(got); !reflect.DeepEqual(s, []string{wire.PrivacyDenied, wire.PrivacyDenied}) {
		t.Errorf("refused TCC.db, preflight false: %v", s)
	}

	// No TCC.db, no CoreGraphics, no executable: nothing is known.
	noHome := func() (string, error) { return filepath.Join(root, "nobody"), nil }
	got = probe(func() (string, error) { return "", errors.New("no exe") }, noHome, filepath.Join(root, "nobody"), func() (bool, error) { return false, errors.New("no CoreGraphics") })
	if s := status(got); !reflect.DeepEqual(s, []string{wire.PrivacyUnknown, wire.PrivacyUnknown}) || got.Executable != "" || got.AppPath != "" {
		t.Errorf("unknown environment: %+v", got)
	}

	// A user without TCC.db: the system's tells.
	sys := filepath.Join(root, "sys")
	if err := os.MkdirAll(filepath.Dir(filepath.Join(sys, tccDB)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sys, tccDB), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := fullDiskAccess(noHome, sys); got != wire.PrivacyGranted {
		t.Errorf("no user TCC.db, readable system TCC.db: %q, want granted", got)
	}
	if got := fullDiskAccess(homeOf, sys); got != wire.PrivacyDenied {
		t.Errorf("refused user TCC.db: %q, want denied whatever the system's", got)
	}
}
