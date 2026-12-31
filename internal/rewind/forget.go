package rewind

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/obutora/stagent/internal/wire"
)

// NotesFile is where a session's data directory notes the session's turns
// and restores. Its "repos" are the repositories that hold states of the
// session, by the git directory of the work tree: noted before the first
// state is recorded there, so that nothing is left that nobody knows of.
const NotesFile = "turns.json"

// ReposOf reads the repositories noted in the session directory dir.
func ReposOf(dir string) (map[string]string, error) {
	b, err := os.ReadFile(filepath.Join(dir, NotesFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var notes struct {
		Repos map[string]string `json:"repos"`
	}
	err = json.Unmarshal(b, &notes)
	return notes.Repos, err
}

const (
	turnRefs    = refRoot + "turns/"
	restoreRefs = refRoot + "restores/"
)

// TurnRef keeps the state before turn n of session.
func TurnRef(session string, n int) string { return turnRefs + session + "/" + strconv.Itoa(n) }

// RestoreRef keeps the state that restore n of session replaced.
func RestoreRef(session string, n int) string { return restoreRefs + session + "/" + strconv.Itoa(n) }

// Forget deletes the states of sessions from the repository repo
// (Tree.Repo). Their objects are left to git's own garbage collection.
// Every one of sessions, at least one, must be a session id. The states of
// other sessions stay: another installation may have made them.
func Forget(ctx context.Context, repo string, sessions ...string) error {
	if err := deleteStates(ctx, repo, sessions, nil); err != nil {
		return err
	}
	// git leaves the directories the refs were in. One that is not empty
	// stays.
	for _, id := range sessions {
		os.Remove(filepath.Join(repo, filepath.FromSlash(turnRefs+id)))
		os.Remove(filepath.Join(repo, filepath.FromSlash(restoreRefs+id)))
	}
	for _, dir := range []string{turnRefs, restoreRefs, refRoot} {
		os.Remove(filepath.Join(repo, filepath.FromSlash(dir)))
	}
	return nil
}

// Prune is Forget of the states recorded before t.
func Prune(ctx context.Context, repo string, t time.Time, sessions ...string) error {
	return deleteStates(ctx, repo, sessions, func(at time.Time) bool { return at.Before(t) })
}

// deleteStates deletes the states of sessions, those whose time old accepts
// when it is given. Git
// is asked for this package's refs, never for a pattern made of an id, and
// what it lists is held against the ids here: nothing else is deleted.
func deleteStates(ctx context.Context, repo string, sessions []string, old func(time.Time) bool) error {
	if len(sessions) == 0 {
		return errors.New("no session to delete the states of")
	}
	for _, id := range sessions {
		if !wire.ValidSessionID(id) {
			return fmt.Errorf("not a session id: %q", id)
		}
	}
	out, err := git(ctx, cmd{dir: repo}, "--git-dir=.", "for-each-ref", "--format=%(refname) %(committerdate:unix)", refRoot)
	if err != nil {
		return err
	}
	var refs []string
	for line := range strings.Lines(string(out)) {
		ref, date, _ := strings.Cut(strings.TrimSpace(line), " ")
		at, err := strconv.ParseInt(date, 10, 64)
		if slices.Contains(sessions, sessionOf(ref)) && (old == nil || err == nil && old(time.Unix(at, 0))) {
			refs = append(refs, ref)
		}
	}
	return deleteRefs(ctx, repo, refs)
}

// sessionOf is the session whose state ref keeps ("": none's).
func sessionOf(ref string) string {
	rest, ok := strings.CutPrefix(ref, turnRefs)
	if !ok {
		if rest, ok = strings.CutPrefix(ref, restoreRefs); !ok {
			return ""
		}
	}
	id, _, _ := strings.Cut(rest, "/")
	return id
}

func deleteRefs(ctx context.Context, repo string, refs []string) error {
	if len(refs) == 0 {
		return nil
	}
	del := "delete " + strings.Join(refs, "\ndelete ") + "\n"
	_, err := git(ctx, cmd{dir: repo, stdin: strings.NewReader(del)}, "--git-dir=.", "update-ref", "--stdin")
	return err
}

// movedDir and movedList are what a restore keeps of the files it moved out
// of the work tree: the files, numbered, and which file each number was.
const (
	movedDir  = "moved"
	movedList = "moved.txt"
)

// ClearScratch deletes what restores that were cut off before t left in the
// work tree's git directory. A directory that holds files moved out of the
// work tree is never deleted, since it may hold their only copy: these are
// returned, however old.
func ClearScratch(gitDir string, before time.Time) (kept []string, err error) {
	base := filepath.Join(gitDir, scratchBase)
	entries, err := os.ReadDir(base)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, e := range entries {
		st, err := e.Info()
		if err != nil || !strings.HasPrefix(e.Name(), restorePrefix) {
			continue
		}
		dir := filepath.Join(base, e.Name())
		moved, err := os.ReadDir(filepath.Join(dir, movedDir))
		switch {
		case len(moved) > 0:
			kept = append(kept, dir)
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			errs = append(errs, err)
		case st.ModTime().Before(before):
			errs = append(errs, os.RemoveAll(dir))
		}
	}
	return kept, errors.Join(errs...)
}

// RemoveScratch is ClearScratch of everything, and takes the directory
// itself away when nothing is left in it.
func RemoveScratch(gitDir string) (kept []string, err error) {
	kept, err = ClearScratch(gitDir, time.Now().Add(time.Hour))
	os.Remove(filepath.Join(gitDir, scratchBase))
	return kept, err
}
