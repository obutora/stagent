package holder

import (
	"context"
	"path"
	"runtime"
	"strings"
	"time"

	"github.com/obutora/stagent/internal/ptable"
)

// How the holder follows the session's foreground program
// (Session.Foreground): output or input kicks a look, taken foregroundSettle
// later (the shell has handed the terminal over and the program started),
// at most one per foregroundSettle+foregroundRest.
const (
	foregroundSettle = 100 * time.Millisecond
	foregroundRest   = 900 * time.Millisecond
)

// kickForeground asks for a look at the foreground program. It never waits.
func (h *Holder) kickForeground() {
	select {
	case h.foregroundKick <- struct{}{}:
	default:
	}
}

// watchForeground keeps sess.Foreground and sess.ForegroundCwd up to date
// until ctx ends. Windows tells no terminal's foreground: nothing to follow there.
func (h *Holder) watchForeground(ctx context.Context) {
	if runtime.GOOS == "windows" {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-h.foregroundKick:
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(foregroundSettle):
		}
		h.lookAtForeground()
		select {
		case <-ctx.Done():
			return
		case <-time.After(foregroundRest):
		}
	}
}

func (h *Holder) lookAtForeground() {
	program, cwd := foreground(&liveProcs{}, h.pty.Pid(), &h.foregroundMemo)
	if program == "" {
		return
	}
	h.mu.Lock()
	was, wasCwd := h.sess.Foreground, h.sess.ForegroundCwd
	h.sess.Foreground = program
	if cwd != "" {
		h.sess.ForegroundCwd = cwd
	}
	changed := was != h.sess.Foreground || wasCwd != h.sess.ForegroundCwd
	h.mu.Unlock()
	if changed {
		h.link.wake()
	}
}

// procView is the part of the process table foreground reads;
// *ptable.Snapshot is one.
type procView interface {
	Get(pid int) *ptable.Proc
	PIDs() []int
	Children(pid int) []int
	Argv(pid int) []string
	Cwd(pid int) string
}

// foreground returns the program in the foreground of the terminal whose
// session leader is child, and that program's working directory (the
// child's when unreadable); "" when the terminal's foreground is unknown.
//
// It is the foreground process group's leader, or its first process
// when the leader exited (a pipeline). A launcher (npm run, sh -c, env …)
// stands for the program it started: the youngest child in the group,
// down the tree. Children of other programs (nvim's language servers,
// claude's tools) do not, as they share the group too.
//
// memo (nil remembers nothing) keeps the process it settled on, reused
// while that process lives in the same foreground group.
func foreground(v procView, child int, memo *fgMemo) (program, cwd string) {
	c := v.Get(child)
	if c == nil || c.Tpgid <= 0 {
		return "", ""
	}
	fg := c.Tpgid
	p, words := memo.recall(v, fg)
	if p == nil {
		if p, words = groupProgram(v, fg); p == nil {
			return "", ""
		}
	}
	if memo != nil {
		*memo = fgMemo{fg: fg, pid: p.PID}
	}
	if cwd = v.Cwd(p.PID); cwd == "" {
		cwd = v.Cwd(child)
	}
	return programName(words, p.Name), cwd
}

// groupProgram finds the program of foreground group fg (see foreground)
// and its command words; nil when the group has no process.
func groupProgram(v procView, fg int) (*ptable.Proc, []string) {
	p := v.Get(fg)
	if p == nil || p.Pgrp != fg {
		p = nil
		for _, pid := range v.PIDs() {
			if q := v.Get(pid); q != nil && q.Pgrp == fg {
				p = q
				break
			}
		}
		if p == nil {
			return nil, nil
		}
	}
	words := commandWords(v.Argv(p.PID))
	for range 8 {
		if !launches(words, p.Name) {
			break
		}
		var next *ptable.Proc
		for _, pid := range v.Children(p.PID) {
			if q := v.Get(pid); q != nil && q.Pgrp == fg {
				next = q
			}
		}
		if next == nil {
			break
		}
		p, words = next, commandWords(v.Argv(next.PID))
	}
	return p, words
}

// fgMemo is the process foreground last settled on and its group, so
// that a launcher's long-running program (npm run dev) is not looked for
// in the whole process table on every look.
type fgMemo struct{ fg, pid int }

// recall is the remembered process while it is still in group fg and
// not a launcher (one that has not started its program yet is settled
// again); nil otherwise.
func (m *fgMemo) recall(v procView, fg int) (*ptable.Proc, []string) {
	if m == nil || m.fg != fg {
		return nil, nil
	}
	p := v.Get(m.pid)
	if p == nil || p.Pgrp != fg {
		return nil, nil
	}
	words := commandWords(v.Argv(p.PID))
	if launches(words, p.Name) {
		return nil, nil
	}
	return p, words
}

// commandWords is argv, or the words of a title a program wrote over its
// arguments ("npm run dev").
func commandWords(argv []string) []string {
	if len(argv) == 1 && strings.Contains(argv[0], " ") && !strings.ContainsAny(argv[0], `/\`) {
		return strings.Fields(argv[0])
	}
	return argv
}

// launchers are programs that only start another one.
var launchers = map[string]bool{
	"npm": true, "npx": true, "npm-cli": true, "npx-cli": true, "pnpm": true, "pnpx": true,
	"yarn": true, "bunx": true, "env": true, "nohup": true, "time": true, "nice": true,
	"timeout": true, "uv": true, "uvx": true, "poetry": true, "pipenv": true,
}

func launches(words []string, name string) bool {
	program := programName(words, name)
	if launchers[program] {
		return true
	}
	if len(words) == 0 {
		return false
	}
	switch base := commandBase(words[0]); {
	case shells[base]:
		return hasArg(words[1:], "-c")
	case base == "bun":
		return len(words) > 1 && (words[1] == "run" || words[1] == "x")
	}
	return false
}

var shells = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "fish": true, "ksh": true}

// interpreters run a script named on their command line.
func interpreter(base string) bool {
	switch base {
	case "node", "nodejs", "bun", "deno", "ruby", "perl", "php":
		return true
	}
	return shells[base] || strings.HasPrefix(base, "python")
}

// programName names the program a command line runs: its argv[0], or the
// script an interpreter runs (node …/.bin/vite → vite, python -m
// http.server → http.server); the OS's process name when argv is
// unreadable.
func programName(words []string, name string) string {
	if len(words) == 0 {
		return commandBase(name)
	}
	base := commandBase(words[0])
	if !interpreter(base) {
		return base
	}
	args := words[1:]
	for i, a := range args {
		switch {
		case a == "-m" && strings.HasPrefix(base, "python") && i+1 < len(args):
			return args[i+1]
		case a == "-c" || a == "-e":
			return base // inline code
		case strings.HasPrefix(a, "-"):
		case strings.ContainsAny(a, `/\`) || scriptExt[path.Ext(a)]:
			return strings.TrimSuffix(commandBase(a), path.Ext(a))
		}
	}
	return base
}

var scriptExt = map[string]bool{
	".js": true, ".mjs": true, ".cjs": true, ".ts": true, ".mts": true,
	".py": true, ".rb": true, ".pl": true, ".php": true, ".sh": true,
}

func hasArg(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

// commandBase is a command's file name: without directory, a login
// shell's "-" and Windows' ".exe".
func commandBase(s string) string {
	s = path.Base(strings.ReplaceAll(s, `\`, "/"))
	s = strings.TrimPrefix(s, "-")
	if strings.HasSuffix(strings.ToLower(s), ".exe") {
		s = s[:len(s)-4]
	}
	return s
}

// liveProcs reads this host's processes one by one, and takes a snapshot
// of the whole table only when foreground needs one (a pipeline whose
// leader exited, a launcher's children).
type liveProcs struct {
	snap  *ptable.Snapshot
	taken bool
	one   map[int]*ptable.Proc
}

func (l *liveProcs) take() *ptable.Snapshot {
	if !l.taken {
		l.taken = true
		l.snap, _ = ptable.Take()
	}
	return l.snap
}

func (l *liveProcs) Get(pid int) *ptable.Proc {
	if l.snap != nil {
		return l.snap.Get(pid)
	}
	if p, ok := l.one[pid]; ok {
		return p
	}
	var p *ptable.Proc
	if q, ok := ptable.Process(pid); ok {
		p = &q
	}
	if l.one == nil {
		l.one = map[int]*ptable.Proc{}
	}
	l.one[pid] = p
	return p
}

func (l *liveProcs) PIDs() []int {
	if s := l.take(); s != nil {
		return s.PIDs()
	}
	return nil
}

func (l *liveProcs) Children(pid int) []int {
	if s := l.take(); s != nil {
		return s.Children(pid)
	}
	return nil
}

func (l *liveProcs) Argv(pid int) []string {
	v, _ := ptable.Argv(pid)
	return v
}

func (l *liveProcs) Cwd(pid int) string {
	v, _ := ptable.Cwd(pid)
	return v
}
