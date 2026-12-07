package resumerules

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const uuid = "015d3962-6f9e-45c3-92bc-c7cef5068215"

var home = abs("/home/u")

// abs is the absolute path p (written with /) of this OS: on drive C: on
// Windows.
func abs(p string) string {
	if runtime.GOOS == "windows" {
		return `C:` + filepath.FromSlash(p)
	}
	return p
}

// js is s as a JSON string.
func js(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// rules parses a config's resume.trust (JSON) with the built-in rules in
// force unless defaults is false.
func rules(t *testing.T, defaults *bool, trust string) *Rules {
	t.Helper()
	var m map[string]json.RawMessage
	if trust != "" {
		if err := json.Unmarshal([]byte(trust), &m); err != nil {
			t.Fatal(err)
		}
	}
	rs, warnings := Parse(defaults, m, home)
	if len(warnings) != 0 {
		t.Fatalf("warnings %v", warnings)
	}
	return rs
}

func off() *bool { b := false; return &b }

func reported(argv []string, launch []string, cwd string) Record {
	return Record{Argv: argv, Launch: launch, Cwd: cwd}
}

func trusted(t *testing.T, v Verdict, rule string, command ...string) {
	t.Helper()
	if !v.Trusted || v.Rule != rule || !slices.Equal(v.Command, command) || v.Reason != "" {
		t.Fatalf("verdict %+v, want trusted by %s running %q", v, rule, command)
	}
}

func untrusted(t *testing.T, v Verdict, reason string) {
	t.Helper()
	if v.Trusted || v.Reason != reason {
		t.Fatalf("verdict %+v, want untrusted for %s", v, reason)
	}
}

// The built-in claude rule brings back the flags that shape a session and
// drops the ones that pick a session or start a task, a prompt and, by
// default, --dangerously-skip-permissions.
func TestClaudeDropsSkipPermissionsByDefault(t *testing.T) {
	rs := rules(t, nil, "")
	v := rs.Evaluate(reported(
		[]string{"claude", "--resume", uuid},
		[]string{"claude", "--dangerously-skip-permissions", "--model", "opus", "-c", "fix the tests"},
		"/home/u/code/app"))
	trusted(t, v, "claude", "claude", "--resume", uuid, "--model", "opus")
	if !slices.Equal(v.Reported, []string{"claude", "--resume", uuid}) || v.Program != "claude" {
		t.Fatalf("verdict %+v", v)
	}
}

// npm's Claude Code runs as node with the script's path; the program's
// own arguments follow that path.
func TestClaudeUnderNode(t *testing.T) {
	v := rules(t, nil, "").Evaluate(reported(
		[]string{"claude", "--resume", uuid},
		[]string{"node", "/opt/homebrew/bin/claude", "--model=sonnet", "--add-dir", "/a", "/b", "--verbose"},
		"/home/u"))
	trusted(t, v, "claude", "claude", "--resume", uuid, "--model=sonnet", "--add-dir", "/a", "/b", "--verbose")
}

// A flag the rule does not list, or one set to refuse, keeps the program
// from coming back; keep brings a dropped one back.
func TestFlagsKeepDropRefuse(t *testing.T) {
	argv := []string{"claude", "--resume", uuid}
	untrusted(t, rules(t, nil, "").Evaluate(reported(argv, []string{"claude", "--print", "hi"}, home)), ReasonFlagNotListed)

	keep := rules(t, nil, `{"claude": {"flags": {"--dangerously-skip-permissions": "keep"}}}`)
	trusted(t, keep.Evaluate(reported(argv, []string{"claude", "--dangerously-skip-permissions"}, home)),
		"claude", "claude", "--resume", uuid, "--dangerously-skip-permissions")

	for _, refuse := range []string{`"refuse"`, `false`} {
		rs := rules(t, nil, `{"claude": {"flags": {"--dangerously-skip-permissions": `+refuse+`}}}`)
		untrusted(t, rs.Evaluate(reported(argv, []string{"claude", "--dangerously-skip-permissions"}, home)), ReasonFlagNotListed)
		// Without the flag it still comes back.
		trusted(t, rs.Evaluate(reported(argv, []string{"claude"}, home)), "claude", "claude", "--resume", uuid)
	}

	drop := rules(t, nil, `{"claude": {"flags": {"--model": "drop"}}}`)
	trusted(t, drop.Evaluate(reported(argv, []string{"claude", "--model", "opus", "--verbose"}, home)),
		"claude", "claude", "--resume", uuid, "--verbose")
}

// A flag's values must fit: one value is required, none may be given to a
// flag that takes none.
func TestFlagValues(t *testing.T) {
	argv := []string{"claude", "--resume", uuid}
	rs := rules(t, nil, "")
	untrusted(t, rs.Evaluate(reported(argv, []string{"claude", "--model"}, home)), ReasonFlagValue)
	untrusted(t, rs.Evaluate(reported(argv, []string{"claude", "--verbose=yes"}, home)), ReasonFlagValue)
	// After a bare -- nothing is read or brought back.
	trusted(t, rs.Evaluate(reported(argv, []string{"claude", "--verbose", "--", "--print"}, home)),
		"claude", "claude", "--resume", uuid, "--verbose")
	// The rule's own command at the start of the command line is skipped.
	trusted(t, rs.Evaluate(reported(argv, []string{"claude", "--resume", uuid, "--model", "opus"}, home)),
		"claude", "claude", "--resume", uuid, "--model", "opus")
}

// A rule with dir brings the program back only inside one of its
// directories (the directory itself included), compared by whole path
// components.
func TestDirAllowed(t *testing.T) {
	rs := rules(t, nil, `{"claude": {"dir": ["~/code", `+js(abs("/srv/work"))+`]}}`)
	argv, launch := []string{"claude", "--resume", uuid}, []string{"claude"}
	trusted(t, rs.Evaluate(reported(argv, launch, abs("/home/u/code"))), "claude", "claude", "--resume", uuid)
	trusted(t, rs.Evaluate(reported(argv, launch, abs("/srv/work/x/y"))), "claude", "claude", "--resume", uuid)
	untrusted(t, rs.Evaluate(reported(argv, launch, abs("/home/u/codex"))), ReasonDirNotAllowed)
	untrusted(t, rs.Evaluate(reported(argv, launch, home)), ReasonDirNotAllowed)
	untrusted(t, rs.Evaluate(reported(argv, launch, abs("/home/u/code/../secret"))), ReasonDirNotAllowed)
}

// A rule of the user's own trusts a session file under one directory only;
// a path elsewhere, or one with .., matches no rule.
func TestUnderMatcher(t *testing.T) {
	rs := rules(t, nil, `{"nvim": {"command": ["nvim", "-S", {"under": "~/.local/state/nvim/sessions"}]}}`)
	ok := []string{"nvim", "-S", abs("/home/u/.local/state/nvim/sessions/work.vim")}
	trusted(t, rs.Evaluate(reported(ok, nil, abs("/home/u/code"))), "nvim", ok...)
	untrusted(t, rs.Evaluate(reported([]string{"nvim", "-S", abs("/tmp/x.vim")}, nil, home)), ReasonNoRule)
	untrusted(t, rs.Evaluate(reported([]string{"nvim", "-S", abs("/home/u/.local/state/nvim/sessions/../../../.ssh/id")}, nil, home)), ReasonNoRule)
	untrusted(t, rs.Evaluate(reported([]string{"nvim", "-S", abs("/home/u/.local/state/nvim/sessions")}, nil, home)), ReasonNoRule)
	// A name matches only that name, never a path ending in it.
	untrusted(t, rs.Evaluate(reported([]string{abs("/tmp/x/nvim"), "-S", ok[2]}, nil, home)), ReasonNoRule)
	// A rule without flags trusts its command and nothing after it.
	untrusted(t, rs.Evaluate(reported(append(slices.Clone(ok), "extra"), nil, home)), ReasonFlagsDiffer)
}

func TestNoRuleAndDefaultsOff(t *testing.T) {
	argv := []string{"claude", "--resume", uuid}
	untrusted(t, rules(t, nil, "").Evaluate(reported([]string{"htop"}, nil, home)), ReasonNoRule)
	untrusted(t, rules(t, off(), "").Evaluate(reported(argv, []string{"claude"}, home)), ReasonNoRule)
	untrusted(t, rules(t, nil, `{"claude": false}`).Evaluate(reported(argv, []string{"claude"}, home)), ReasonNoRule)
	// The pi rule takes nothing from the command line.
	trusted(t, rules(t, nil, "").Evaluate(reported([]string{"pi", "--session", uuid}, []string{"pi", "--model", "x"}, home)),
		"pi", "pi", "--session", uuid)
}

// What the holder found about the process is a reason of its own.
func TestProcessFacts(t *testing.T) {
	argv := []string{"claude", "--resume", uuid}
	rs := rules(t, nil, "")
	r := reported(argv, []string{"claude"}, home)
	r.ProgramDiffers = true
	untrusted(t, rs.Evaluate(r), ReasonProgramDiffers)
	r = reported(argv, []string{"claude"}, home)
	r.Wrapped = true
	untrusted(t, rs.Evaluate(r), ReasonWrapped)
	untrusted(t, rs.Evaluate(reported(argv, nil, home)), ReasonLaunchUnreadable)
	untrusted(t, rs.Evaluate(reported(argv, []string{"claude", "mcp", "list"}, home)), ReasonWordExcepted)
}

// A detect rule brings back a program that never reports, from its command
// line, under the rule's name for it.
func TestDetect(t *testing.T) {
	rs := rules(t, nil, `{"ssh": {"command": ["ssh", {"match": "any"}], "flags": {"-A": "keep", "-p": {"action": "keep", "values": 1}}, "detect": true}}`)
	detected := func(launch ...string) Record { return Record{Launch: launch, Cwd: home} }
	v, named := rs.Detect(detected("/usr/bin/ssh", "-p", "2200", "-A", "devbox"))
	if !named {
		t.Fatal("ssh not named")
	}
	trusted(t, v, "ssh", "ssh", "-p", "2200", "-A", "devbox")
	v, _ = rs.Detect(detected("ssh", "devbox", "ls"))
	untrusted(t, v, ReasonExtraArgument)
	if v.Command != nil || v.Program != "ssh" {
		t.Fatalf("untrusted detected %+v", v)
	}
	v, _ = rs.Detect(detected("ssh", "-v", "devbox"))
	untrusted(t, v, ReasonFlagNotListed)
	if _, named := rs.Detect(detected("htop")); named {
		t.Fatal("htop named by no detect rule")
	}
	// A reporting rule does not detect.
	if _, named := rules(t, nil, "").Detect(detected("claude")); named {
		t.Fatal("claude detected")
	}
}

// A mistake leaves the rule out with a warning; the other rules stay.
func TestMistakesAreWarned(t *testing.T) {
	for trust, want := range map[string]string{
		`{"claude": {"dirs": "~/code"}}`:                    `unknown member "dirs"`,
		`{"x": {"cmd": ["x"]}}`:                             `unknown member "cmd"`,
		`{"x": {"dir": "~/code"}}`:                          "command is missing",
		`{"claude": {"flags": {"--model": "keeep"}}}`:       `unknown action "keeep"`,
		`{"claude": {"flags": {"--model": {"values": 0}}}}`: "values",
		`{"my.tool": {"command": ["x"]}}`:                   "dot",
		`{"x": {"command": ["~/bin/x"]}}`:                   "~",
		`{"x": {"command": ["x", {"match": "any"}]}}`:       "detect",
		`{"x": {"command": ["x"], "dir": "code"}}`:          "absolute",
	} {
		var m map[string]json.RawMessage
		json.Unmarshal([]byte(trust), &m)
		rs, warnings := Parse(nil, m, home)
		if len(warnings) != 1 || !strings.Contains(warnings[0], want) {
			t.Errorf("%s: warnings %q, want one about %q", trust, warnings, want)
		}
		// pi stays in force; a mistake in claude's change leaves claude out.
		if v := rs.Evaluate(reported([]string{"pi", "--session", uuid}, nil, home)); !v.Trusted {
			t.Errorf("%s: pi %+v", trust, v)
		}
		if strings.Contains(trust, `"claude"`) {
			if v := rs.Evaluate(reported([]string{"claude", "--resume", uuid}, []string{"claude"}, home)); v.Trusted {
				t.Errorf("%s: claude still trusted", trust)
			}
		}
	}
}

// Right before a restore the under paths are checked again with symbolic
// links followed: a link out of the directory no longer matches.
func TestUnderFollowsLinksBeforeRestore(t *testing.T) {
	rs := rules(t, nil, `{"nvim": {"command": ["nvim", "-S", {"under": `+js(abs("/s"))+`}]}}`)
	links := map[string]string{abs("/s"): abs("/s"), abs("/s/w.vim"): abs("/s/w.vim"), abs("/s/evil.vim"): abs("/etc/evil.vim")}
	real := func(p string) (string, error) { return links[p], nil }
	rec := reported([]string{"nvim", "-S", abs("/s/w.vim")}, nil, home)
	rec.Real = real
	trusted(t, rs.Evaluate(rec), "nvim", "nvim", "-S", abs("/s/w.vim"))
	rec = reported([]string{"nvim", "-S", abs("/s/evil.vim")}, nil, home)
	trusted(t, rs.Evaluate(rec), "nvim", "nvim", "-S", abs("/s/evil.vim")) // as text it matches
	rec.Real = real
	untrusted(t, rs.Evaluate(rec), ReasonNoRule)
}
