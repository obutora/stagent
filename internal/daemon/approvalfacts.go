package daemon

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/obutora/stagent/internal/task"
	"github.com/obutora/stagent/internal/transcript"
	"github.com/obutora/stagent/internal/wire"
	"github.com/obutora/stagent/internal/worktree"
)

// The facts of an approval (wire.Approval.Facts): what the tool call it is
// about runs or changes, as the harness's hook gave it, and where, as the
// host has it. The agent's own words about the call (its description, the
// reason it gives) are no part of them.

// The limits of the facts an approval carries.
const (
	maxFactCommand = 16 << 10 // bytes
	maxFactFiles   = 50
)

// approvalFacts are the facts of the approval a hook of p asks for or, for
// a harness that checks before its menu, may bring. It reads the disk, so
// it is called before Daemon.mu is taken.
func (d *Daemon) approvalFacts(p wire.HookEventParams, pl hookPayload) *wire.ApprovalFacts {
	cwd := pl.Cwd
	if cwd == "" {
		d.mu.Lock()
		if s := d.hookSessionLocked(p, pl); s != nil {
			cwd = s.agentCwd()
		}
		d.mu.Unlock()
	}
	f := &wire.ApprovalFacts{}
	if filepath.IsAbs(cwd) {
		f.Cwd = filepath.Clean(cwd)
		f.Branch, f.NoBranch = branchAt(task.CanonicalPath(cwd))
	}
	if pl.ToolInputTruncated {
		return f
	}
	command, paths := transcript.Requested(pl.ToolName, pl.ToolInput)
	f.Command, f.CommandCut = cutCommand(command)
	if n := len(paths) - maxFactFiles; n > 0 {
		f.FilesCut = n
	}
	outside, known := false, true
	for i, p := range paths {
		file, out, ok := d.fileFact(f.Cwd, p)
		outside, known = outside || out, known && ok
		if i < maxFactFiles {
			f.Files = append(f.Files, file)
		}
	}
	// One file outside tells, whatever the others are.
	if len(paths) > 0 && (outside || known) {
		f.Outside = &outside
	}
	return f
}

// cutCommand cuts s to maxFactCommand bytes on a character boundary; cut is
// how many bytes that left out.
func cutCommand(s string) (kept string, cut int) {
	if len(s) <= maxFactCommand {
		return s, 0
	}
	n := maxFactCommand
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n], len(s) - n
}

// fileFact is the file a tool working in cwd names p, and whether it is
// outside cwd, past symlinks (ok false: that cannot be told).
func (d *Daemon) fileFact(cwd, p string) (f wire.ApprovalFile, outside, ok bool) {
	p = d.layout.ExpandHome(p)
	if !filepath.IsAbs(p) {
		if cwd == "" {
			return wire.ApprovalFile{Path: p}, false, false
		}
		// Not cleaned: a ".." after a symlink leaves the link's target.
		p = cwd + string(filepath.Separator) + p
	}
	f.Path = filepath.Clean(p)
	real, ok := realPath(p)
	if !ok {
		return f, false, false
	}
	if !task.SamePath(f.Path, real) {
		f.Real = real
	}
	if cwd == "" {
		return f, false, false
	}
	folder := task.CanonicalPath(cwd)
	if rel, err := filepath.Rel(cwd, f.Path); err == nil && filepath.IsLocal(rel) &&
		task.SamePath(filepath.Join(folder, rel), real) {
		f.Real = "" // only the folder's own symlinks (/tmp on a Mac)
	}
	rel, err := filepath.Rel(folder, real)
	return f, err != nil || !filepath.IsLocal(rel), true
}

// realPath is where writing p lands: p with its symlinks resolved, the
// part of it that does not exist yet taken as it is. ok is false when that
// cannot be told (a directory that may not be read, a dangling link).
func realPath(p string) (real string, ok bool) {
	rest := ""
	for {
		real, err := filepath.EvalSymlinks(p)
		if err == nil {
			return filepath.Join(task.CanonicalPath(real), rest), true
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", false
		}
		if _, err := os.Lstat(p); err == nil {
			return "", false
		}
		dir, name := filepath.Split(strings.TrimRight(p, string(filepath.Separator)))
		if name == "" || name == ".." || dir == "" || dir == p {
			return "", false
		}
		p, rest = dir, filepath.Join(name, rest)
	}
}

// branchAt is the branch checked out in the git checkout dir (canonical)
// is in; without one, noBranch is why (wire.NoBranch*; "": it cannot be
// told). It reads HEAD itself: a hook waits on it.
func branchAt(dir string) (branch, noBranch string) {
	if _, err := os.Stat(dir); err != nil {
		return "", ""
	}
	top := worktree.GitTop(dir)
	if top == "" {
		return "", wire.NoBranchNoGit
	}
	git := filepath.Join(top, ".git")
	if b, err := os.ReadFile(git); err == nil { // a worktree's, a submodule's
		to, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
		if !ok {
			return "", ""
		}
		if git = to; !filepath.IsAbs(git) {
			git = filepath.Join(top, git)
		}
	}
	b, err := os.ReadFile(filepath.Join(git, "HEAD"))
	if err != nil {
		return "", ""
	}
	head := strings.TrimSpace(string(b))
	ref, isRef := strings.CutPrefix(head, "ref: ")
	if !isRef {
		return "", wire.NoBranchDetached
	}
	name, isBranch := strings.CutPrefix(ref, "refs/heads/")
	if !isBranch || name == ".invalid" { // a reftable repository's HEAD
		return "", ""
	}
	return name, ""
}
