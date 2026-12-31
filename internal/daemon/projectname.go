package daemon

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/obutora/stagent/internal/task"
	"github.com/obutora/stagent/internal/wire"
)

// The names a push of notify.content project may carry: the harness and the
// project's folder. Nicknames, schedule names, task names, branches and
// worktree folders often come from an instruction, and a program names
// itself as it likes, so none of them is a project's name.

// projectLabelLocked is s's title at notify.content project.
func (d *Daemon) projectLabelLocked(s *session) string {
	return sessionLabel(s.s.Harness, d.projectFolderLocked(s.s.Cwd))
}

// scheduleProjectLabelLocked is the same for a schedule: a command one goes
// by its folder alone.
func (d *Daemon) scheduleProjectLabelLocked(s *wire.Schedule) string {
	folder := d.projectFolderLocked(s.Cwd)
	if s.Harness == "" {
		return folder
	}
	return sessionLabel(s.Harness, folder)
}

// projectFolderLocked names the project directory cwd belongs to: in a
// worktree the folder of the source checkout, else cwd's own ("" at a root).
func (d *Daemon) projectFolderLocked(cwd string) string {
	if cwd == "" {
		return ""
	}
	p := task.CanonicalPath(cwd)
	if t := d.taskLocked(d.worktreeTaskLocked(p)); t != nil {
		return folderName(t.Repo)
	}
	if main := linkedWorktreeOf(p); main != "" {
		return folderName(main)
	}
	// <worktree folder>/<source checkout's folder>/<name>, also once git no
	// longer knows the worktree.
	if f := d.eff.WorktreeFolder; f != "" {
		// As written too: the symlinks of a removed worktree's path no
		// longer resolve.
		for _, at := range [][2]string{{task.CanonicalPath(f), p}, {f, cwd}} {
			if rel, err := filepath.Rel(at[0], at[1]); err == nil && rel != "." && filepath.IsLocal(rel) {
				first, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
				return first
			}
		}
	}
	return folderName(cwd)
}

// linkedWorktreeOf is the source checkout (or bare repository) of the linked
// worktree path p is in, "" when it is in none: its .git is a file naming
// <common dir>/worktrees/<id>.
func linkedWorktreeOf(p string) string {
	for dir := p; ; dir = filepath.Dir(dir) {
		dotGit := filepath.Join(dir, ".git")
		if fi, err := os.Lstat(dotGit); err == nil {
			if !fi.Mode().IsRegular() {
				return ""
			}
			b, _ := os.ReadFile(dotGit)
			gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
			if !ok {
				return ""
			}
			if !filepath.IsAbs(gitdir) {
				gitdir = filepath.Join(dir, gitdir)
			}
			worktrees := filepath.Dir(filepath.Clean(gitdir))
			if filepath.Base(worktrees) != "worktrees" {
				return "" // a submodule
			}
			common := filepath.Dir(worktrees)
			if filepath.Base(common) == ".git" {
				return filepath.Dir(common)
			}
			return strings.TrimSuffix(common, ".git")
		}
		if filepath.Dir(dir) == dir {
			return ""
		}
	}
}

// folderName is the last element of path p, "" for a root.
func folderName(p string) string {
	p = strings.TrimRight(strings.ReplaceAll(p, `\`, "/"), "/")
	base := p[strings.LastIndexByte(p, '/')+1:]
	if strings.HasSuffix(base, ":") {
		return ""
	}
	return base
}
