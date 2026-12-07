// Package resumerules decides whether a program found in a kept shell may
// be brought back after the host restarts (再開の規則), after Rex's resume
// rules (https://www.superlogical.com/rex/docs/customize/resume-rules).
//
// A program either reported its resume command (OSC 7577, osc7577) or was
// found running in front of the shell (detect). A rule names the command
// (its program and the words after it), which flags the program may have
// been started with and whether each comes back (keep, drop, refuse), the
// directories it may come back in (dir) and subcommands that mean there is
// nothing to bring back (except). The rules come from config.json's
// resume.trust over the built-in ones (claude, pi); the report is never
// taken on trust: a restart runs the command the rule builds.
package resumerules

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/obutora/stagent/internal/ptable"
)

// Why a record is not trusted (Verdict.Reason).
const (
	ReasonNoRule           = "no_rule"           // no rule names the command
	ReasonDirNotAllowed    = "dir_not_allowed"   // outside the directories the rule allows
	ReasonFlagNotListed    = "flag_not_listed"   // started with a flag the rule does not list (or refuses)
	ReasonFlagValue        = "flag_value"        // a flag's values do not fit the rule
	ReasonWordExcepted     = "word_excepted"     // started with a subcommand in except
	ReasonExtraArgument    = "extra_argument"    // a detected command line has an argument the rule does not name
	ReasonFlagsDiffer      = "flags_differ"      // the command goes on past a rule without flags
	ReasonProgramDiffers   = "program_differs"   // the process is not the program the command starts
	ReasonWrapped          = "wrapped"           // the process runs under a program that is not a shell
	ReasonLaunchUnreadable = "launch_unreadable" // its command line could not be read
)

// Record is what is known of one program: the command it reported (Argv,
// reported records only), its own command line as the OS shows it (Launch;
// nil when unreadable), its directory, and what the holder found about the
// process.
type Record struct {
	Argv           []string
	Launch         []string
	Cwd            string
	ProgramDiffers bool
	Wrapped        bool
	// Real, set right before the program is brought back, resolves
	// symbolic links (filepath.EvalSymlinks): under paths are checked
	// again with them followed.
	Real func(string) (string, error)
}

// Verdict is what the rules make of a record. Program is the program's
// name. A trusted record has its Rule and the Command a restart runs;
// Reported is the command as reported when it differs. An untrusted one
// has a Reason (Command is nil).
type Verdict struct {
	Program  string
	Trusted  bool
	Rule     string
	Command  []string
	Reported []string
	Reason   string
}

// Actions of a flag.
const (
	actionKeep   = "keep"
	actionDrop   = "drop"
	actionRefuse = "refuse"
)

// How many values a flag takes.
const (
	valuesNone = iota
	valuesOne
	valuesOptional
	valuesMany
)

type flagRule struct {
	action string
	values int
}

// elem is one word of a rule's command: one of words, or a matcher.
type elem struct {
	words  []string
	match  string // uuid, id, name, any, under
	prefix string
	under  string // absolute, clean
}

type rule struct {
	name    string
	command []elem
	flags   map[string]flagRule // nil: the rule has no flags
	dirs    []string
	except  []string
	detect  bool
	builtin bool
}

// Rules are the rules in force.
type Rules struct {
	list []rule
}

var (
	uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	idRe   = regexp.MustCompile(`^[A-Za-z0-9_]{1,128}$`)
	nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)
)

// builtins are the rules stagent ships. Claude Code's keeps the flags that
// shape a session and drops those that pick a session or start a task —
// and --dangerously-skip-permissions, so a session brought back has its
// permission checks again unless the user keeps the flag. A flag it does
// not list (--print, --background, ...) keeps Claude Code from coming
// back.
func builtins() []rule {
	keep := func(v int) flagRule { return flagRule{actionKeep, v} }
	drop := func(v int) flagRule { return flagRule{actionDrop, v} }
	claude := map[string]flagRule{
		"--add-dir": keep(valuesMany), "--agent": keep(valuesOne), "--agents": keep(valuesOne),
		"--allowedTools": keep(valuesMany), "--allowed-tools": keep(valuesMany),
		"--disallowedTools": keep(valuesMany), "--disallowed-tools": keep(valuesMany),
		"--append-system-prompt": keep(valuesOne), "--system-prompt": keep(valuesOne),
		"--ax-screen-reader": keep(valuesNone), "--bare": keep(valuesNone), "--betas": keep(valuesMany),
		"--brief": keep(valuesNone), "--chrome": keep(valuesNone), "--no-chrome": keep(valuesNone),
		"-d": keep(valuesOptional), "--debug": keep(valuesOptional), "--debug-file": keep(valuesOne),
		"--disable-slash-commands": keep(valuesNone), "--effort": keep(valuesOne),
		"--fallback-model": keep(valuesOne), "--ide": keep(valuesNone), "--mcp-config": keep(valuesMany),
		"--model": keep(valuesOne), "--permission-mode": keep(valuesOne), "--plugin-dir": keep(valuesOne),
		"--restricted": keep(valuesNone), "--safe-mode": keep(valuesNone), "--setting-sources": keep(valuesOne),
		"--settings": keep(valuesOne), "--strict-mcp-config": keep(valuesNone), "--tools": keep(valuesMany),
		"--verbose": keep(valuesNone),

		"--dangerously-skip-permissions": drop(valuesNone), "--allow-dangerously-skip-permissions": drop(valuesNone),
		"-c": drop(valuesNone), "--continue": drop(valuesNone), "-r": drop(valuesOptional), "--resume": drop(valuesOptional),
		"--session-id": drop(valuesOne), "--fork-session": drop(valuesNone), "-n": drop(valuesOne), "--name": drop(valuesOne),
		"--from-pr": drop(valuesOptional), "--teleport": drop(valuesOptional), "-w": drop(valuesOptional),
		"--worktree": drop(valuesOptional), "--tmux": drop(valuesOptional), "--remote-control": drop(valuesOptional),
	}
	return []rule{
		{
			name:    "claude",
			command: []elem{{words: []string{"claude"}}, {words: []string{"--resume"}}, {match: "uuid"}},
			flags:   claude,
			except:  []string{"mcp", "ultrareview", "attach", "agents", "auth", "doctor", "install", "plugin", "setup-token", "update"},
			builtin: true,
		},
		{
			name:    "pi",
			command: []elem{{words: []string{"pi"}}, {words: []string{"--session"}}, {match: "uuid"}},
			builtin: true,
		},
	}
}

// Parse returns the rules in force: the built-in ones unless defaults is
// false, changed, removed or added to by trust (config.json's
// resume.trust, a rule per name). A rule with a mistake is left out with a
// warning naming it; a mistake in a change to a built-in rule leaves the
// whole built-in rule out. home expands a leading ~ in dir and under.
func Parse(defaults *bool, trust map[string]json.RawMessage, home string) (*Rules, []string) {
	byName := map[string]rule{}
	if defaults == nil || *defaults {
		for _, r := range builtins() {
			byName[r.name] = r
		}
	}
	var warnings []string
	names := make([]string, 0, len(trust))
	for n := range trust {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		r, keep, err := parseRule(n, trust[n], byName[n], byName[n].name != "", home)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("resume.trust.%s: %v, so this rule is ignored", n, err))
			delete(byName, n)
			continue
		}
		if keep {
			byName[n] = r
		} else {
			delete(byName, n)
		}
	}
	rs := &Rules{}
	for _, r := range byName {
		rs.list = append(rs.list, r)
	}
	sort.Slice(rs.list, func(i, j int) bool { return rs.list[i].name < rs.list[j].name })
	return rs, warnings
}

// parseRule reads one entry of resume.trust: false removes the rule; an
// object with a command is a whole rule; one without changes the built-in
// rule base (has: there is one). keep is false when the rule goes.
func parseRule(name string, raw json.RawMessage, base rule, has bool, home string) (rule, bool, error) {
	if strings.Contains(name, ".") {
		return rule{}, false, fmt.Errorf("a rule's name can't have a dot in it")
	}
	if name == "" {
		return rule{}, false, fmt.Errorf("a rule needs a name")
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("false")) {
		return rule{}, false, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return rule{}, false, fmt.Errorf("a rule is false or an object")
	}
	for k := range m {
		switch k {
		case "command", "flags", "dir", "except", "detect":
		default:
			return rule{}, false, fmt.Errorf("unknown member %q", k)
		}
	}
	r := rule{name: name}
	if c, ok := m["command"]; ok {
		cmd, err := parseCommand(c, home)
		if err != nil {
			return rule{}, false, err
		}
		r.command = cmd
	} else if has {
		r = base
		r.builtin = false
		r.flags = maps.Clone(base.flags)
	} else {
		return rule{}, false, fmt.Errorf("command is missing")
	}
	if f, ok := m["flags"]; ok {
		if r.flags == nil || m["command"] != nil {
			r.flags = map[string]flagRule{}
		}
		var fm map[string]json.RawMessage
		if err := json.Unmarshal(f, &fm); err != nil {
			return rule{}, false, fmt.Errorf("flags is an object of flag names")
		}
		for fl, v := range fm {
			if !strings.HasPrefix(fl, "-") || fl == "-" || fl == "--" || strings.ContainsAny(fl, "= ") {
				return rule{}, false, fmt.Errorf("flags: %q is not a flag", fl)
			}
			fr, err := parseFlag(v)
			if err != nil {
				return rule{}, false, fmt.Errorf("flags: %q: %v", fl, err)
			}
			r.flags[fl] = fr
		}
	}
	if d, ok := m["dir"]; ok {
		dirs, err := stringsOrFalse(d)
		if err != nil {
			return rule{}, false, fmt.Errorf("dir: %v", err)
		}
		r.dirs = nil
		for _, s := range dirs {
			p := expand(s, home)
			if !filepath.IsAbs(p) {
				return rule{}, false, fmt.Errorf("dir: %q is not absolute (start it with ~ or a full path)", s)
			}
			r.dirs = append(r.dirs, filepath.Clean(p))
		}
	}
	if e, ok := m["except"]; ok {
		words, err := stringsOrFalse(e)
		if err != nil {
			return rule{}, false, fmt.Errorf("except: %v", err)
		}
		for _, w := range words {
			if w == "" || strings.HasPrefix(w, "-") || strings.Contains(w, " ") {
				return rule{}, false, fmt.Errorf("except: %q can't be empty, start with - or hold a space", w)
			}
		}
		r.except = words
	}
	if d, ok := m["detect"]; ok {
		if err := json.Unmarshal(d, &r.detect); err != nil {
			return rule{}, false, fmt.Errorf("detect is true or false")
		}
	}
	if len(r.except) > 0 && r.flags == nil {
		return rule{}, false, fmt.Errorf("a rule with except must also have flags")
	}
	for _, e := range r.command {
		if e.match == "any" && !r.detect {
			return rule{}, false, fmt.Errorf(`{"match": "any"} works only in a rule with detect`)
		}
	}
	return r, true, nil
}

// expand replaces a leading ~ (alone, or before a path separator) with
// home.
func expand(s, home string) string {
	rest, ok := strings.CutPrefix(s, "~")
	if !ok || rest != "" && !os.IsPathSeparator(rest[0]) {
		return s
	}
	return filepath.Join(home, rest)
}

// inside reports whether the clean path p is strictly inside the
// directory dir, by whole path components.
func inside(p, dir string) bool {
	sep := string(filepath.Separator)
	return strings.HasPrefix(p, strings.TrimSuffix(dir, sep)+sep)
}

// stringsOrFalse reads one string, a list of them, or false (none).
func stringsOrFalse(raw json.RawMessage) ([]string, error) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("false")) {
		return nil, nil
	}
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return []string{one}, nil
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("one string, a list of them, or false")
	}
	return list, nil
}

// parseCommand reads a command: its first element names the program (a
// name or an absolute path, or a list of them); each later one is a word,
// a list of words, or a matcher object.
func parseCommand(raw json.RawMessage, home string) ([]elem, error) {
	var parts []json.RawMessage
	if err := json.Unmarshal(raw, &parts); err != nil || len(parts) == 0 {
		return nil, fmt.Errorf("command is a list that starts with the program")
	}
	var out []elem
	for i, p := range parts {
		if i == 0 {
			names, err := stringsOrFalse(p)
			if err != nil || len(names) == 0 {
				return nil, fmt.Errorf("command element 1 is the program's name or full path")
			}
			for _, n := range names {
				switch {
				case strings.HasPrefix(n, "~"):
					return nil, fmt.Errorf("command element 1: %q starts with ~, which stands for the home directory only in dir and under; write the program's name or its full path", n)
				case strings.HasPrefix(n, "/"):
				case n == "" || strings.HasPrefix(n, "-") || strings.ContainsAny(n, `/\`):
					return nil, fmt.Errorf("command element 1: %q is neither a name nor a full path", n)
				}
			}
			out = append(out, elem{words: names})
			continue
		}
		var obj map[string]string
		if json.Unmarshal(p, &obj) == nil {
			e, err := parseMatcher(obj, home)
			if err != nil {
				return nil, fmt.Errorf("command element %d: %v", i+1, err)
			}
			out = append(out, e)
			continue
		}
		words, err := stringsOrFalse(p)
		if err != nil || len(words) == 0 {
			return nil, fmt.Errorf("command element %d is a word, a list of words or a matcher", i+1)
		}
		out = append(out, elem{words: words})
	}
	return out, nil
}

func parseMatcher(obj map[string]string, home string) (elem, error) {
	if u, ok := obj["under"]; ok {
		if len(obj) != 1 {
			return elem{}, fmt.Errorf("under takes no other member")
		}
		p := expand(u, home)
		if !filepath.IsAbs(p) {
			return elem{}, fmt.Errorf("under: %q is not absolute", u)
		}
		return elem{match: "under", under: filepath.Clean(p)}, nil
	}
	e := elem{match: obj["match"], prefix: obj["prefix"]}
	for k := range obj {
		if k != "match" && k != "prefix" {
			return elem{}, fmt.Errorf("unknown member %q", k)
		}
	}
	switch e.match {
	case "uuid", "id", "name":
	case "any":
		if e.prefix != "" {
			return elem{}, fmt.Errorf("any takes no prefix")
		}
	default:
		return elem{}, fmt.Errorf(`unknown match %q (uuid, id, name or any)`, e.match)
	}
	return e, nil
}

// parseFlag reads a flag's word, or an object with action and values.
func parseFlag(raw json.RawMessage) (flagRule, error) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("false")) {
		return flagRule{action: actionRefuse}, nil
	}
	var word string
	if json.Unmarshal(raw, &word) == nil {
		if !validAction(word) {
			return flagRule{}, fmt.Errorf("unknown action %q (keep, drop or refuse)", word)
		}
		return flagRule{action: word}, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return flagRule{}, fmt.Errorf("a flag is keep, drop, refuse, false or an object")
	}
	fr := flagRule{}
	for k, v := range obj {
		switch k {
		case "action":
			if json.Unmarshal(v, &fr.action) != nil || !validAction(fr.action) {
				return flagRule{}, fmt.Errorf("unknown action %s (keep, drop or refuse)", v)
			}
		case "values":
			var n int
			var s string
			switch {
			case json.Unmarshal(v, &n) == nil && n == 1:
				fr.values = valuesOne
			case json.Unmarshal(v, &s) == nil && s == "none":
				fr.values = valuesNone
			case s == "optional":
				fr.values = valuesOptional
			case s == "many":
				fr.values = valuesMany
			case s == "1":
				return flagRule{}, fmt.Errorf(`unknown values "1" (did you mean the number 1, without quotes?)`)
			case n == 0 && s == "":
				return flagRule{}, fmt.Errorf(`unknown values %s (did you mean "none"?)`, v)
			default:
				return flagRule{}, fmt.Errorf(`unknown values %s ("none", 1, "optional" or "many")`, v)
			}
		default:
			return flagRule{}, fmt.Errorf("unknown member %q", k)
		}
	}
	if fr.action == "" {
		return flagRule{}, fmt.Errorf("action is missing")
	}
	return fr, nil
}

func validAction(a string) bool {
	return a == actionKeep || a == actionDrop || a == actionRefuse
}

// Evaluate judges a reported record.
func (rs *Rules) Evaluate(rec Record) Verdict {
	v := Verdict{Program: programName(rec)}
	if len(rec.Argv) == 0 {
		v.Reason = ReasonNoRule
		return v
	}
	var r *rule
	n := 0
	for i := range rs.list {
		if k, ok := matchPrefix(rs.list[i].command, rec.Argv, rec.Real); ok {
			r, n = &rs.list[i], k
			break
		}
	}
	if r == nil {
		v.Reason = ReasonNoRule
		return v
	}
	v.Rule = r.name
	switch {
	case rec.ProgramDiffers:
		v.Reason = ReasonProgramDiffers
		return v
	case rec.Wrapped:
		v.Reason = ReasonWrapped
		return v
	case !dirAllowed(r.dirs, rec.Cwd):
		v.Reason = ReasonDirNotAllowed
		return v
	}
	command := slices.Clone(rec.Argv[:n])
	if r.flags == nil {
		if len(rec.Argv) > n {
			v.Reason = ReasonFlagsDiffer
			return v
		}
	} else {
		args, ok := programArgs(rec.Launch, rec.Argv[0])
		if !ok {
			v.Reason = ReasonLaunchUnreadable
			return v
		}
		// The rule's own command at the start is skipped.
		if k, ok := matchPrefix(r.command[1:], args, nil); ok {
			args = args[k:]
		}
		kept, reason := readFlags(r, args)
		if reason != "" {
			v.Reason = reason
			return v
		}
		command = append(command, kept...)
	}
	v.Trusted, v.Command = true, command
	if !slices.Equal(command, rec.Argv) {
		v.Reported = slices.Clone(rec.Argv)
	}
	v.Rule = r.name
	return v
}

// Detect judges a program found running in front of the shell
// (rec.Launch). named is false when no detect rule names the program:
// such a program gets no record at all.
func (rs *Rules) Detect(rec Record) (v Verdict, named bool) {
	if len(rec.Launch) == 0 {
		return Verdict{}, false
	}
	base := ptable.BaseName(rec.Launch[0])
	for i := range rs.list {
		r := &rs.list[i]
		if !r.detect {
			continue
		}
		name := ""
		for _, w := range r.command[0].words {
			if w == rec.Launch[0] || !strings.HasPrefix(w, "/") && ptable.BaseName(w) == base {
				name = w
			}
		}
		if name == "" {
			continue
		}
		v = Verdict{Program: name, Rule: r.name}
		switch {
		case rec.Wrapped:
			v.Reason = ReasonWrapped
			return v, true
		case !dirAllowed(r.dirs, rec.Cwd):
			v.Reason = ReasonDirNotAllowed
			return v, true
		}
		command, reason := matchDetected(r, rec.Launch[1:], rec.Cwd, rec.Real)
		if reason != "" {
			v.Reason = reason
			return v, true
		}
		v.Trusted, v.Command = true, append([]string{name}, command...)
		return v, true
	}
	return Verdict{}, false
}

// matchDetected matches a command line against the words of r, with only
// the flags r lists before, between or after them; the command comes back
// with the flags in the order typed, without the dropped ones.
func matchDetected(r *rule, args []string, cwd string, real func(string) (string, error)) ([]string, string) {
	var out []string
	words := r.command[1:]
	w := 0
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			for _, rest := range args[i+1:] {
				if w >= len(words) || !matchElem(words[w], rest, cwd, real) {
					return nil, ReasonExtraArgument
				}
				out = append(out, rest)
				w++
			}
			break
		}
		if isFlag(a) {
			kept, used, reason := readFlag(r, args, i)
			if reason != "" {
				return nil, reason
			}
			out = append(out, kept...)
			i += used
			continue
		}
		if w >= len(words) || !matchElem(words[w], a, cwd, real) {
			return nil, ReasonExtraArgument
		}
		out = append(out, a)
		w++
	}
	if w < len(words) {
		return nil, ReasonExtraArgument
	}
	return out, ""
}

// readFlags reads the flags of a program's own arguments: those r keeps
// come back as typed; a positional argument never does, and the first one
// may be a word of except.
func readFlags(r *rule, args []string) ([]string, string) {
	var kept []string
	positional := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if !isFlag(a) {
			if !positional && slices.Contains(r.except, a) {
				return nil, ReasonWordExcepted
			}
			positional = true
			continue
		}
		k, used, reason := readFlag(r, args, i)
		if reason != "" {
			return nil, reason
		}
		kept = append(kept, k...)
		i += used
	}
	return kept, ""
}

// readFlag reads flag args[i] by r's flags: what of it r keeps (the flag
// as typed and its values), how many of the arguments after it are its
// values, or why it does not fit.
func readFlag(r *rule, args []string, i int) (kept []string, used int, reason string) {
	a := args[i]
	name, inline, hasInline := strings.Cut(a, "=")
	if !strings.HasPrefix(a, "--") {
		name, hasInline = a, false
	}
	fr, ok := r.flags[name]
	if !ok || fr.action == actionRefuse {
		return nil, 0, ReasonFlagNotListed
	}
	vals, used, ok := flagValues(fr, hasInline, inline, args[i+1:])
	if !ok {
		return nil, 0, ReasonFlagValue
	}
	if fr.action == actionKeep {
		kept = append([]string{a}, vals...)
	}
	return kept, used, ""
}

func isFlag(a string) bool { return len(a) > 1 && a[0] == '-' }

// flagValues takes a flag's values from rest (and its inline --x=v):
// used is how many of rest it took.
func flagValues(fr flagRule, hasInline bool, inline string, rest []string) (vals []string, used int, ok bool) {
	switch fr.values {
	case valuesNone:
		return nil, 0, !hasInline
	case valuesOne:
		if hasInline {
			return nil, 0, inline != ""
		}
		if len(rest) == 0 {
			return nil, 0, false
		}
		return rest[:1], 1, true
	case valuesOptional:
		if hasInline || len(rest) == 0 || isFlag(rest[0]) {
			return nil, 0, true
		}
		return rest[:1], 1, true
	}
	// many
	for used < len(rest) && !isFlag(rest[used]) && rest[used] != "--" {
		used++
	}
	return rest[:used], used, hasInline || used > 0
}

// matchPrefix reports how many elements of argv the command cmd matches
// from its start.
func matchPrefix(cmd []elem, argv []string, real func(string) (string, error)) (int, bool) {
	if len(argv) < len(cmd) {
		return 0, false
	}
	for i, e := range cmd {
		if !matchElem(e, argv[i], "", real) {
			return 0, false
		}
	}
	return len(cmd), true
}

// matchElem matches one argument a (relative paths are taken from cwd;
// real: see Record.Real).
func matchElem(e elem, a, cwd string, real func(string) (string, error)) bool {
	if e.words != nil {
		return slices.Contains(e.words, a)
	}
	switch e.match {
	case "under":
		p := a
		if !filepath.IsAbs(p) {
			if cwd == "" || strings.Contains(p, "..") {
				return false
			}
			p = filepath.Join(cwd, p)
		}
		if strings.Contains(a, "..") || filepath.Clean(p) != p || !inside(p, e.under) {
			return false
		}
		if real == nil {
			return true
		}
		rp, err := real(p)
		rd, err2 := real(e.under)
		return err == nil && err2 == nil && inside(rp, rd)
	case "any":
		return a != "" && !strings.HasPrefix(a, "-")
	}
	rest, ok := strings.CutPrefix(a, e.prefix)
	if !ok {
		return false
	}
	switch e.match {
	case "uuid":
		return uuidRe.MatchString(rest)
	case "id":
		return idRe.MatchString(rest)
	case "name":
		return nameRe.MatchString(rest) && !slices.Contains(strings.Split(rest, "/"), "..")
	}
	return false
}

// dirAllowed: no dirs allows any; otherwise cwd is one of dirs or below.
func dirAllowed(dirs []string, cwd string) bool {
	if len(dirs) == 0 {
		return true
	}
	if cwd == "" || !filepath.IsAbs(cwd) || filepath.Clean(cwd) != cwd {
		return false
	}
	for _, d := range dirs {
		if cwd == d || inside(cwd, d) {
			return true
		}
	}
	return false
}

// programArgs finds the program's own arguments in its command line: after
// the element naming program (by base name) among the first three, so
// `node /opt/homebrew/bin/claude --model x` reads `--model x`.
func programArgs(launch []string, program string) ([]string, bool) {
	base := ptable.BaseName(program)
	for i := range min(len(launch), 3) {
		if ptable.BaseName(launch[i]) == base {
			return launch[i+1:], true
		}
	}
	return nil, false
}

// IsProgram reports whether the process with command line launch is the
// program the command argv starts: argv's program among the first three
// elements of launch, by base name.
func IsProgram(launch []string, argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	_, ok := programArgs(launch, argv[0])
	return ok
}

// programName is the record's program: the base name of its command.
func programName(rec Record) string {
	if len(rec.Argv) > 0 {
		return filepath.Base(rec.Argv[0])
	}
	if len(rec.Launch) > 0 {
		return filepath.Base(rec.Launch[0])
	}
	return ""
}
