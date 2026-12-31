package install

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/obutora/stagent/internal/rewind"
)

// What a purge can leave in the user's repositories: Finding.Kind.
const (
	// repoRecords: the states recorded before turns could not be deleted.
	repoRecords = "repository_records"
	// repoMissing: the repository is not where it was. If it was moved, its
	// states moved with it.
	repoMissing = "repository_missing"
	// repoMoved: files that an unfinished restore moved out of the work
	// tree, kept because there may be no other copy.
	repoMoved = "moved_files"
)

// forgetWithin bounds the git commands of one repository.
const forgetWithin = 20 * time.Second

// forgetRepos deletes what stagent put in the user's repositories, by the
// notes of the sessions: their refs under refs/stagent/, and what restores
// left in <git dir>/stagent/. Nothing else in a repository is touched. What
// it cannot delete, or will not, is returned; it never keeps the rest of
// the purge from going on.
func (e *env) forgetRepos(r *UninstallReport) []Finding {
	left := []Finding{}
	sessions := map[string][]string{} // by repository
	gitDirs := map[string]bool{}
	dataDirs := []string{e.l.DataDir}
	if d := e.m.Layout.DataDir; d != "" {
		dataDirs = addUnique(dataDirs, d)
	}
	for _, data := range dataDirs {
		entries, err := os.ReadDir(data)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			left = append(left, Finding{Target: data, Detail: "the notes of which repositories hold recorded states cannot be read: " + err.Error()})
		}
		for _, d := range entries {
			if !d.IsDir() {
				continue
			}
			repos, err := rewind.ReposOf(filepath.Join(data, d.Name()))
			if err != nil {
				left = append(left, Finding{
					Target: filepath.Join(data, d.Name(), rewind.NotesFile),
					Detail: "it named repositories that hold recorded states (refs/stagent/) and cannot be read: " + err.Error(),
				})
			}
			for gitDir, repo := range repos {
				gitDirs[gitDir] = true
				sessions[repo] = addUnique(sessions[repo], d.Name())
			}
		}
	}
	for _, repo := range slices.Sorted(maps.Keys(sessions)) {
		if _, err := os.Stat(repo); errors.Is(err, fs.ErrNotExist) {
			left = append(left, Finding{
				Target: repo, Kind: repoMissing, Command: e.forgetCommand(""),
				Detail: "the repository is gone; if it was moved, run the command in it",
			})
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), forgetWithin)
		err := rewind.Forget(ctx, repo, sessions[repo]...)
		cancel()
		if !r.step("delete-refs", repo, err) {
			left = append(left, Finding{Target: repo, Kind: repoRecords, Command: e.forgetCommand(repo), Detail: err.Error()})
		}
	}
	for _, gitDir := range slices.Sorted(maps.Keys(gitDirs)) {
		kept, err := rewind.RemoveScratch(gitDir)
		for _, dir := range kept {
			left = append(left, Finding{
				Target: dir, Kind: repoMoved, Command: e.deleteCommand(dir),
				Detail: "files an unfinished restore moved out of the work tree, maybe their only copy; moved.txt tells where each was",
			})
		}
		if err != nil {
			dir := filepath.Join(gitDir, "stagent")
			left = append(left, Finding{Target: dir, Kind: repoRecords, Command: e.deleteCommand(dir), Detail: err.Error()})
		}
	}
	return left
}

// forgetCommand deletes every state recorded in the repository repo, or in
// the one it is run in.
func (e *env) forgetCommand(repo string) string {
	quote := shellQuote
	if e.goos == "windows" {
		quote = psQuote
	}
	git := "git"
	if repo != "" {
		git += " --git-dir=" + quote(repo)
	}
	if e.goos == "windows" {
		return git + " for-each-ref --format='%(refname)' refs/stagent/ | ForEach-Object { " + git + " update-ref -d $_ }"
	}
	return git + " for-each-ref --format='delete %(refname)' refs/stagent/ | " + git + " update-ref --stdin"
}

func (e *env) deleteCommand(dir string) string {
	if e.goos == "windows" {
		return "Remove-Item -Recurse -Force -LiteralPath " + psQuote(dir)
	}
	return "rm -rf " + shellQuote(dir)
}
