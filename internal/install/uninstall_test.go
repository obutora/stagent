package install

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/obutora/stagent/internal/wire"
)

// installed sets up a full installation: binary, manifest, Claude hooks,
// bash wrapper and the systemd service, with a daemon running.
func installed(t *testing.T) (*testEnv, string) {
	t.Helper()
	te := newTestEnv(t, "linux")
	te.bins["systemctl"] = "/usr/bin/systemctl"
	te.vars["SHELL"] = "/bin/bash"
	const settings = "{\n  \"model\": \"opus\"\n}\n"
	writeFile(t, te.claudeSettings(), settings)
	writeFile(t, te.home(".bashrc"), "# my rc\n")
	if _, err := te.install(); err != nil {
		t.Fatal(err)
	}
	writeFile(t, te.l.Bin, "binary")
	te.integrate(t, integrateOpts{apply: true, harness: []string{wire.HarnessClaude}, shellWrapper: true, service: true})
	if !exists(te.systemdUnitPath()) || !te.run.ran("systemctl --user enable stagent.service") {
		t.Fatalf("service not installed; calls %v", te.run.calls)
	}
	te.daemon.running, te.daemon.pid, te.daemon.exitOnShutdown = true, 4242, true
	te.run.calls = nil
	// systemctl is-active reports the service running until it is stopped.
	active := true
	te.run.respond = func(name string, args []string) (string, error) {
		switch strings.Join(args, " ") {
		case "--user is-active stagent.service":
			if active {
				return "active\n", nil
			}
			return "inactive\n", errString("exit status 3")
		case "--user stop stagent.service", "--user disable --now stagent.service":
			active = false
		}
		return "", nil
	}
	return te, settings
}

func stepActions(r *UninstallReport) string {
	var s []string
	for _, st := range r.Steps {
		if !st.OK {
			s = append(s, st.Action+"!"+st.Error)
			continue
		}
		s = append(s, st.Action)
	}
	return strings.Join(s, ",")
}

func TestUninstallStopKeepsIntegrations(t *testing.T) {
	te, _ := installed(t)
	te.reload()
	r := te.uninstall("stop", false, false)
	if got := stepActions(r); got != "stop-service,stop-daemon" {
		t.Fatalf("steps = %s", got)
	}
	if te.daemon.shutdowns != 1 || te.daemon.running {
		t.Fatal("daemon not shut down over IPC")
	}
	if len(r.Remaining) != 0 {
		t.Fatalf("remaining after stop = %+v", r.Remaining)
	}
	if !strings.Contains(readFile(t, te.claudeSettings()), "hook claude") || !exists(te.systemdUnitPath()) {
		t.Fatal("stop removed integrations")
	}
}

func TestUninstallStopKillsUnresponsiveDaemon(t *testing.T) {
	te := newTestEnv(t, "linux")
	te.daemon.running, te.daemon.pid = true, 777 // ignores shutdown
	r := te.uninstall("stop", false, false)
	if got := stepActions(r); got != "kill-daemon" {
		t.Fatalf("steps = %s", got)
	}
	if len(te.killed) != 1 || te.killed[0] != 777 {
		t.Fatalf("killed = %v", te.killed)
	}
}

func TestUninstallUnhookRestoresConfigsAndRemovesService(t *testing.T) {
	te, settings := installed(t)
	te.reload()
	backups := append([]string(nil), te.m.Backups...)
	if len(backups) == 0 {
		t.Fatal("no backups taken")
	}
	r := te.uninstall("unhook", false, false)
	for _, want := range []string{"stop-service", "stop-daemon", "restore", "disable-service"} {
		if !strings.Contains(","+stepActions(r)+",", ","+want+",") {
			t.Errorf("missing step %s in %s", want, stepActions(r))
		}
	}
	if got := readFile(t, te.claudeSettings()); got != settings {
		t.Errorf("settings.json = %q", got)
	}
	if got := readFile(t, te.home(".bashrc")); got != "# my rc\n" {
		t.Errorf(".bashrc = %q", got)
	}
	if exists(te.systemdUnitPath()) || !te.run.ran("systemctl --user disable --now stagent.service") || !te.run.ran("systemctl --user daemon-reload") {
		t.Errorf("service not removed; calls %v", te.run.calls)
	}
	if len(r.Remaining) != 0 {
		t.Errorf("remaining = %+v", r.Remaining)
	}
	// The installation itself stays, with a manifest that no longer lists
	// integrations; the backups restored are deleted.
	te.reload()
	if !exists(te.l.Bin) || len(te.m.Configs) != 0 || len(te.m.Services) != 0 || len(te.m.Backups) != 0 {
		t.Fatalf("manifest after unhook: %+v", te.m)
	}
	for _, b := range backups {
		if exists(b) {
			t.Errorf("backup %s left after restoring it", b)
		}
	}
}

func TestUninstallPurgeRemovesEverything(t *testing.T) {
	te, _ := installed(t)
	writeFile(t, te.l.UploadsDir+"/photo.png", "x")
	// Edited after stagent: unhook only takes the block out, so the backup
	// is not restored and stays for purge.
	writeFile(t, te.home(".bashrc"), readFile(t, te.home(".bashrc"))+"alias ll='ls -l'\n")
	te.reload()
	backup := te.m.config("shell-bash", te.home(".bashrc")).Backup
	if backup == "" {
		t.Fatal("no backup of .bashrc")
	}
	r := te.uninstall("purge", true, false)
	if len(r.Failed) != 0 {
		t.Fatalf("failed = %+v", r.Failed)
	}
	for _, p := range []string{te.l.Root, te.l.UploadsDir, backup} {
		if exists(p) {
			t.Errorf("%s still exists", p)
		}
		found := false
		for _, rm := range r.Removed {
			if rm == p {
				found = true
			}
		}
		if !found {
			t.Errorf("%s not reported as removed: %v", p, r.Removed)
		}
	}
	if exists(te.home(".ssh-term")) {
		t.Error("empty ~/.ssh-term left behind")
	}
	if len(r.Remaining) != 0 {
		t.Errorf("remaining = %+v", r.Remaining)
	}
}

func TestUninstallRemovesWindowsTasks(t *testing.T) {
	te := newTestEnv(t, "windows")
	te.run.respond = func(name string, args []string) (string, error) {
		if name == "schtasks" && strings.Join(args, " ") == "/Query /FO CSV /NH" {
			return "\"\\Microsoft\\Other\",\"N/A\",\"Ready\"\r\n\"\\stagent\\daemon\",\"N/A\",\"Running\"\r\n\"\\stagent\\spawn-0a1b2c\",\"N/A\",\"Ready\"\r\n", nil
		}
		return "", nil
	}
	r := te.uninstall("unhook", false, false)
	for _, want := range []string{`schtasks /Delete /TN \stagent\daemon /F`, `schtasks /Delete /TN \stagent\spawn-0a1b2c /F`} {
		if !te.run.ran(want) {
			t.Errorf("did not run %q; calls %v", want, te.run.calls)
		}
	}
	if te.run.ran(`schtasks /Delete /TN \Microsoft\Other`) {
		t.Error("deleted a foreign task")
	}
	if !strings.Contains(stepActions(r), "delete-task") {
		t.Errorf("steps = %s", stepActions(r))
	}
}

// `uninstall --unless-running` changes nothing while a session runs — one
// the daemon lists, or one only its holder answers for (the daemon was
// stopped, or has just started and not heard from it yet) — and names it;
// with none left it uninstalls.
func TestUninstallUnlessRunning(t *testing.T) {
	agent := wire.Session{ID: "00000000000000a1", Harness: wire.HarnessClaude, Cwd: "/src/app", Title: "fix login", State: wire.StateWorking}
	exited := wire.Session{ID: "00000000000000a2", Harness: wire.HarnessClaude, State: wire.StateExited}
	for _, c := range []struct {
		name            string
		listed, holders []wire.Session
		want            []RunningSession
	}{
		{"listed by the daemon", []wire.Session{exited, agent}, nil, []RunningSession{{ID: agent.ID, Harness: wire.HarnessClaude, Cwd: "/src/app", Title: "fix login"}}},
		{"known to its holder only", nil, []wire.Session{agent}, []RunningSession{{ID: agent.ID, Harness: wire.HarnessClaude, Cwd: "/src/app", Title: "fix login"}}},
		{"both", []wire.Session{agent}, []wire.Session{agent}, []RunningSession{{ID: agent.ID, Harness: wire.HarnessClaude, Cwd: "/src/app", Title: "fix login"}}},
		{"none left", []wire.Session{exited}, nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			te, _ := installed(t)
			te.reload()
			te.daemon.sessions = c.listed
			te.holders = func() []wire.Session { return c.holders }
			before := homeTree(t, te.l.Home)
			var out bytes.Buffer
			if code := mainWith("uninstall", []string{"--json", "--level", "purge", "--unless-running"}, &out, &out, te.env); code != 0 {
				t.Fatalf("exit %d: %s", code, out.String())
			}
			var r UninstallReport
			if err := json.Unmarshal(out.Bytes(), &r); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(r.Running, c.want) {
				t.Fatalf("running = %+v, want %+v", r.Running, c.want)
			}
			if c.want == nil {
				if exists(te.l.Root) || te.daemon.running {
					t.Fatal("nothing runs, but it did not uninstall")
				}
				return
			}
			if len(r.Steps) != 0 || len(r.Removed) != 0 || !te.daemon.running || len(te.run.calls) != 0 {
				t.Errorf("it changed something: steps %+v, removed %v, daemon running %v, commands %v", r.Steps, r.Removed, te.daemon.running, te.run.calls)
			}
			if !maps.Equal(homeTree(t, te.l.Home), before) {
				t.Error("files changed")
			}
		})
	}
}
