package install

import (
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/obutora/stagent/internal/harness"
	"github.com/obutora/stagent/internal/rewind"
)

// leavingItem is one item of testdata/leaving.json: what the apps' screens
// say stays or goes, and where it is on the host.
type leavingItem struct {
	ID    string   `json:"id"`
	Paths []string `json:"paths"`
}

func readLeaving(t *testing.T) (stays, goes []leavingItem) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "leaving.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f struct{ Stays, Goes []leavingItem }
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	return f.Stays, f.Goes
}

// homeTree is every file (with its content) and directory under home.
func homeTree(t *testing.T, home string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(home, p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			tree[filepath.ToSlash(rel)+"/"] = ""
			return nil
		}
		b, err := os.ReadFile(p)
		tree[filepath.ToSlash(rel)] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// What the apps' "Leave SSH Term" screens say stays and goes
// (testdata/leaving.json) is what a purge leaves and takes, on a host with
// every harness, shell and the login service integrated: each item that
// stays keeps its content, each that goes was there before, and the whole
// home is back byte for byte.
func TestPurgeLeavesWhatTheAppsSayStays(t *testing.T) {
	stays, goes := readLeaving(t)
	te := newTestEnv(t, "linux")
	te.vars["SHELL"] = "/bin/bash"
	te.bins["systemctl"] = "/usr/bin/systemctl"
	te.run.respond = func(_ string, args []string) (string, error) {
		if slices.Equal(args, []string{"features", "list"}) {
			return "hooks  stable  true\n", nil
		}
		return "", nil
	}
	all := harness.IDs()
	for _, h := range harness.All {
		te.bins[h.Command] = "/usr/bin/" + h.Command
	}

	// The user's own files, in the formatting only an exact copy brings back.
	for path, content := range map[string]string{
		".bashrc":                  "# my rc\nalias ll='ls -l'\n",
		".bash_profile":            "export PATH=$HOME/bin:$PATH\n",
		".zshrc":                   "setopt autocd",
		".config/fish/config.fish": "set -g fish_greeting\n",
		".claude/settings.json":    statusLineSettings,
		".claude.json":             "{\n  \"numStartups\": 3\n}\n",
		".codex/config.toml":       "model = \"gpt-5\"\n\n[mcp_servers.mine]\ncommand = \"x\"\n",
	} {
		writeFile(t, te.home(filepath.FromSlash(path)), content)
	}
	for _, item := range stays {
		for _, p := range item.Paths {
			writeFile(t, te.home(filepath.FromSlash(p)), "the user's "+p)
		}
	}
	site := newWork(t, te.home("src", "site"))
	before := homeTree(t, te.l.Home)

	if _, err := te.install(); err != nil {
		t.Fatal(err)
	}
	writeFile(t, te.l.Bin, "binary")
	te.integrate(t, integrateOpts{apply: true, harness: all, shellWrapper: true, service: true, statusLine: true})
	for _, item := range goes {
		if item.ID != "records" {
			continue
		}
		for _, p := range item.Paths {
			writeFile(t, te.home(filepath.FromSlash(p)), "record")
		}
	}
	// A real state adds objects, which git
	// collects, so this one names a commit that was there.
	site.git("update-ref", rewind.TurnRef("00000000000000a1", 1), "HEAD")
	site.note(te, "00000000000000a1")
	during := homeTree(t, te.l.Home)
	for _, item := range goes {
		for _, p := range item.Paths {
			if got, there := during[p]; !there || got == before[p] {
				t.Errorf("%s: stagent did not write %s", item.ID, p)
			}
		}
	}

	te.reload()
	r := te.uninstall("purge", false, false)
	if len(r.Failed) != 0 || len(r.Remaining) != 0 {
		t.Fatalf("failed %+v, remaining %+v", r.Failed, r.Remaining)
	}
	after := homeTree(t, te.l.Home)
	for _, item := range stays {
		for _, p := range item.Paths {
			if after[p] != "the user's "+p {
				t.Errorf("%s: %s did not stay: %q", item.ID, p, after[p])
			}
		}
	}
	for _, p := range slices.Sorted(maps.Keys(before)) {
		if got, there := after[p]; !there || got != before[p] {
			t.Errorf("%s was not put back (there: %v):\n%s", p, there, got)
		}
	}
	for _, p := range slices.Sorted(maps.Keys(after)) {
		if _, there := before[p]; !there {
			t.Errorf("%s was left behind", p)
		}
	}
	if exists(te.l.RunDir) {
		t.Errorf("run directory %s was left behind", te.l.RunDir)
	}
}
