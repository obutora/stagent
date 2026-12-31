package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/obutora/stagent/internal/fsutil"
	"github.com/obutora/stagent/internal/rewind"
	"github.com/obutora/stagent/internal/scrollback"
	"github.com/obutora/stagent/internal/task"
	"github.com/obutora/stagent/internal/wire"
	"github.com/obutora/stagent/internal/worktree"
)

// Turns (#1971). The daemon notes where in a session's output each turn of
// its agent starts and ends, from the session's state: a turn starts when
// the agent begins to work, goes on while it waits for an approval or an
// answer, and ends when it rests. When one starts the daemon records the
// state of the work tree the agent runs in (package rewind), and the hook
// that told of the turn is answered only then, so that the agent has not
// changed a file yet. The notes are kept beside the session's scrollback
// (turns.json) and go with it; the states go after scrollback_days.

const (
	// recordWithin bounds recording a state: the hook command gives up
	// after 3 s, and the agent works from then on.
	recordWithin = 2500 * time.Millisecond
	// recordRest: how long a directory whose state took longer than that
	// is left alone, so that not every prompt waits for nothing.
	recordRest = 10 * time.Minute
	// recordLimit bounds the changed and untracked files of a state: they
	// are copied into the repository.
	recordLimit = 100 << 20
	// previewWithin and restoreWithin bound session.restore_preview and
	// session.restore, sweepGitWithin deleting a session's or a
	// repository's old states.
	previewWithin  = time.Minute
	restoreWithin  = 5 * time.Minute
	sweepGitWithin = 30 * time.Second
)

// turnRec is a turn as turns.json keeps it: its number, where and when it
// started and ended, and the state recorded at its start (stateRec; its
// Commit is empty when there is none).
type turnRec struct {
	N           int    `json:"n"`
	StartOffset int64  `json:"start_offset"`
	EndOffset   *int64 `json:"end_offset,omitempty"`
	StartedAt   int64  `json:"started_at"`
	EndedAt     *int64 `json:"ended_at,omitempty"`
	stateRec
}

// restoreRec is a restore done in the session, with the state it replaced.
type restoreRec struct {
	N      int   `json:"n"`
	At     int64 `json:"at"`
	Turn   int   `json:"turn,omitempty"`
	Undoes int   `json:"undoes,omitempty"`
	stateRec
}

// stateRec is a recorded state of the work tree Top.
type stateRec struct {
	Top    string `json:"top,omitempty"`
	GitDir string `json:"git_dir,omitempty"`
	Repo   string `json:"repo,omitempty"`
	Commit string `json:"commit,omitempty"`
	Raw    string `json:"raw,omitempty"`
}

func stateOf(t *rewind.Tree, s rewind.State) stateRec {
	return stateRec{Top: t.Top, GitDir: t.GitDir, Repo: t.Repo, Commit: s.Commit, Raw: s.Raw}
}

// turnsFile is the document stored in turns.json, oldest first. LastTurn
// and LastRestore are the last numbers given.
type turnsFile struct {
	LastTurn    int          `json:"last_turn"`
	LastRestore int          `json:"last_restore"`
	Turns       []turnRec    `json:"turns"`
	Restores    []restoreRec `json:"restores,omitempty"`
	// Repos are the repositories that hold states of the session, by the
	// git directory of the work tree: those of turns no longer listed too,
	// so that retention finds them.
	// See rewind.NotesFile.
	Repos map[string]string `json:"repos,omitempty"`
}

func (f *turnsFile) open() *turnRec {
	if n := len(f.Turns); n > 0 && f.Turns[n-1].EndedAt == nil {
		return &f.Turns[n-1]
	}
	return nil
}

func (f *turnsFile) turn(n int) *turnRec {
	if i := slices.IndexFunc(f.Turns, func(t turnRec) bool { return t.N == n }); i >= 0 {
		return &f.Turns[i]
	}
	return nil
}

func loadTurns(dir string) (turnsFile, error) {
	var f turnsFile
	b, err := os.ReadFile(filepath.Join(dir, rewind.NotesFile))
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &f)
	}
	return f, err
}

func (d *Daemon) saveTurnsLocked(s *session) error {
	b, err := json.Marshal(s.turns)
	if err == nil {
		err = fsutil.WriteFileAtomic(filepath.Join(d.layout.SessionDataDir(s.s.ID), rewind.NotesFile), b)
	}
	if err != nil {
		d.logf("daemon: session %s: turns: %v", s.s.ID, err)
	}
	return err
}

// restoreTurnsLocked takes back the turns of a session whose holder
// registers with a new daemon.
func (d *Daemon) restoreTurnsLocked(s *session) {
	f, err := loadTurns(d.layout.SessionDataDir(s.s.ID))
	if err != nil {
		d.logf("daemon: session %s: turns: %v (starting without them)", s.s.ID, err)
		return
	}
	s.turns = f
}

// runsAgent reports whether an agent runs in s.
func (s *session) runsAgent() bool {
	return !s.ended && s.s.Harness != "" && s.s.Harness != wire.HarnessOther
}

// inTurn reports whether s's agent is in a turn.
func (s *session) inTurn() bool {
	if !s.runsAgent() {
		return false
	}
	open := s.turns.open() != nil
	switch s.s.State {
	case wire.StateWorking:
		if open || s.s.StateSource != wire.SourceActivity && s.s.StateSource != wire.SourceTerminal {
			return true
		}
		// Only output says so. An agent starting up or redrawing writes
		// without having been asked anything, and typing a prompt is
		// output too: an agent that tells of its prompts starts no turn
		// without one.
		ended := int64(0)
		if n := len(s.turns.Turns); n > 0 {
			ended = *s.turns.Turns[n-1].EndedAt
		}
		return s.promptAt == 0 && s.s.LastInputAt > ended
	case wire.StateNeedsApproval:
		return true
	case wire.StateWaitingInput:
		return s.s.Question != nil || open && s.idlePromptAt == 0
	}
	return false
}

// followTurnLocked starts or ends a turn of s as its state says.
func (d *Daemon) followTurnLocked(s *session) {
	t := s.turns.open()
	if s.inTurn() == (t != nil) || d.closed {
		return
	}
	dir := d.layout.SessionDataDir(s.s.ID)
	now := d.opts.Now().UnixMilli()
	first, end := scrollback.Bounds(dir)
	if t != nil {
		t.EndOffset, t.EndedAt = &end, &now
		d.saveTurnsLocked(s)
		return
	}
	// The turns whose output is gone, and the restores too old to take
	// back, go.
	s.turns.Turns = slices.DeleteFunc(s.turns.Turns, func(t turnRec) bool { return t.EndOffset != nil && *t.EndOffset <= first })
	cutoff := d.statesSinceLocked().UnixMilli()
	s.turns.Restores = slices.DeleteFunc(s.turns.Restores, func(r restoreRec) bool { return r.At < cutoff })
	s.turns.LastTurn++
	n := s.turns.LastTurn
	s.turns.Turns = append(s.turns.Turns, turnRec{N: n, StartOffset: end, StartedAt: now})
	d.saveTurnsLocked(s)

	done := make(chan struct{})
	s.recording = done
	cwd := s.agentCwd()
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer close(done)
		d.recordTurn(s, n, cwd)
	}()
}

// agentCwd is the directory s's agent works in.
func (s *session) agentCwd() string {
	if s.s.ForegroundCwd != "" {
		return s.s.ForegroundCwd
	}
	return s.s.Cwd
}

// statesSinceLocked is the time before which recorded states are deleted.
func (d *Daemon) statesSinceLocked() time.Time {
	return d.opts.Now().Add(-time.Duration(d.eff.Retention.ScrollbackDays) * 24 * time.Hour)
}

// recordTurn records the state of the work tree cwd is in as the one
// before turn n of s.
func (d *Daemon) recordTurn(s *session, n int, cwd string) {
	// Not every directory is in git, and a Mac without git asks to install
	// it when it is run.
	if cwd == "" || worktree.GitTop(task.CanonicalPath(cwd)) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), recordWithin)
	defer cancel()
	d.mu.Lock()
	rest := time.Now().Before(d.recordAfter[cwd])
	d.mu.Unlock()
	if rest {
		return
	}
	tree, err := rewind.Open(ctx, cwd)
	waited := false
	if err == nil {
		var unlock func()
		// A restore of the same files ends first: it sees the turn and
		// puts back what it had done.
		if unlock, waited, err = d.lockTree(ctx, tree); err == nil {
			defer unlock()
			if err = d.noteRepo(s, tree); err != nil {
				return
			}
			var commit string
			if commit, err = tree.Record(ctx, rewind.TurnRef(s.s.ID, n), recordLimit); err == nil {
				d.turnRecorded(s, n, stateOf(tree, rewind.State{Commit: commit}))
				return
			}
		}
	}
	if errors.Is(err, rewind.ErrNotGit) {
		return
	}
	d.logf("daemon: session %s: the state before turn %d is not recorded: %v", s.s.ID, n, err)
	// Time spent waiting for a preview or a restore tells nothing of how
	// long recording takes here.
	if ctx.Err() != nil && !waited {
		d.mu.Lock()
		d.recordAfter[cwd] = time.Now().Add(recordRest)
		d.mu.Unlock()
	}
}

// noteRepo notes that t's repository holds states of s, before it does.
func (d *Daemon) noteRepo(s *session, t *rewind.Tree) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, noted := s.turns.Repos[t.GitDir]; noted {
		return nil
	}
	if s.turns.Repos == nil {
		s.turns.Repos = map[string]string{}
	}
	s.turns.Repos[t.GitDir] = t.Repo
	err := d.saveTurnsLocked(s)
	if err != nil {
		delete(s.turns.Repos, t.GitDir)
	}
	return err
}

func (d *Daemon) turnRecorded(s *session, n int, rec stateRec) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if t := s.turns.turn(n); t != nil {
		t.stateRec = rec
	}
	d.saveTurnsLocked(s)
}

// lockTree keeps two of recording and restoring from running in the same
// work tree at once. waited: another had it.
func (d *Daemon) lockTree(ctx context.Context, t *rewind.Tree) (unlock func(), waited bool, err error) {
	d.mu.Lock()
	l := d.treeLocks[t.GitDir]
	if l == nil {
		l = make(chan struct{}, 1)
		d.treeLocks[t.GitDir] = l
	}
	d.mu.Unlock()
	unlock = func() { <-l }
	select {
	case l <- struct{}{}:
		return unlock, false, nil
	default:
	}
	select {
	case l <- struct{}{}:
		return unlock, true, nil
	case <-ctx.Done():
		return nil, true, context.Cause(ctx)
	}
}

// timeline serves session.timeline.
func (d *Daemon) timeline(p wire.SessionRef) (wire.TimelineResult, error) {
	d.mu.Lock()
	s := d.sessions[p.ID]
	if s == nil {
		d.mu.Unlock()
		return wire.TimelineResult{}, wire.Errorf(wire.ErrNotFound, "%s: no session %q", wire.MethodSessionTimeline, p.ID)
	}
	turns, restores := slices.Clone(s.turns.Turns), slices.Clone(s.turns.Restores)
	cutoff := d.statesSinceLocked().UnixMilli()
	d.mu.Unlock()

	res := wire.TimelineResult{
		Points: []wire.TimelinePoint{}, Sizes: []wire.TimelineSize{},
		Turns: []wire.TimelineTurn{}, Restores: []wire.TimelineRestore{},
	}
	ix, err := scrollback.ReadIndex(d.layout.SessionDataDir(p.ID))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return res, wire.Errorf(wire.ErrInternal, "%s: %v", wire.MethodSessionTimeline, err)
	}
	res.First, res.End = ix.First, ix.End
	for _, x := range ix.Points {
		res.Points = append(res.Points, wire.TimelinePoint(x))
	}
	for _, x := range ix.Sizes {
		res.Sizes = append(res.Sizes, wire.TimelineSize(x))
	}
	for _, t := range turns {
		if t.EndOffset != nil && *t.EndOffset <= ix.First && ix.First > 0 {
			continue // its output is gone
		}
		res.Turns = append(res.Turns, wire.TimelineTurn{
			Turn: t.N, StartOffset: t.StartOffset, EndOffset: t.EndOffset, StartedAt: t.StartedAt, EndedAt: t.EndedAt,
			Restorable: t.Commit != "" && t.StartedAt >= cutoff,
		})
	}
	for _, r := range restores {
		if r.At >= cutoff {
			res.Restores = append(res.Restores, wire.TimelineRestore{Restore: r.N, At: r.At, Turn: r.Turn, Undoes: r.Undoes, Worktree: r.Top})
		}
	}
	return res, nil
}

// restoring is what a restore works on, from its RestoreParams.
type restoring struct {
	method string
	s      *session
	rec    stateRec
	tree   *rewind.Tree
	keep   []string // the live sessions' working directories
	tops   map[string]string
}

func (d *Daemon) restoreTarget(method string, p wire.RestoreParams) (*restoring, error) {
	if (p.Turn > 0) == (p.Restore > 0) {
		return nil, wire.Errorf(wire.ErrBadRequest, "%s: give one of turn and restore", method)
	}
	r, err := d.restoreRecord(method, p)
	if err != nil {
		return nil, err
	}
	for i, dir := range r.keep {
		r.keep[i] = task.CanonicalPath(dir)
	}
	return r, nil
}

func (d *Daemon) restoreRecord(method string, p wire.RestoreParams) (*restoring, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.sessions[p.ID]
	if s == nil {
		return nil, wire.Errorf(wire.ErrNotFound, "%s: no session %q", method, p.ID)
	}
	r := &restoring{method: method, s: s, tops: map[string]string{}}
	at := int64(0)
	if t := s.turns.turn(p.Turn); p.Turn > 0 && t != nil {
		r.rec, at = t.stateRec, t.StartedAt
	}
	for _, x := range s.turns.Restores {
		if x.N == p.Restore {
			r.rec, at = x.stateRec, x.At
		}
	}
	if r.rec.Commit == "" || at < d.statesSinceLocked().UnixMilli() {
		return nil, wire.Errorf(wire.ErrNotFound, "%s: that state is not recorded", method)
	}
	for _, o := range d.sessions {
		if !o.ended {
			r.keep = append(r.keep, o.s.Cwd, o.agentCwd())
		}
	}
	return r, nil
}

// free is an error while an agent works in r's work tree, in a turn or not,
// and once the daemon stops.
func (d *Daemon) free(r *restoring) error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		// It puts back what it had done instead of being killed half way.
		return wire.Errorf(wire.ErrUnavailable, "%s: the daemon is stopping", r.method)
	}
	var cwds []string
	own := false
	for _, o := range d.sessions {
		if o.runsAgent() && (o.turns.open() != nil || o.s.State == wire.StateWorking) {
			cwds = append(cwds, o.agentCwd())
			own = own || o == r.s
		}
	}
	d.mu.Unlock()
	busy := wire.Errorf(wire.ErrBusy, "%s: an agent is working in %s", r.method, r.rec.Top)
	if own {
		return busy
	}
	for _, cwd := range cwds {
		top, ok := r.tops[cwd]
		if !ok {
			top = worktree.GitTop(task.CanonicalPath(cwd))
			r.tops[cwd] = top
		}
		if task.SamePath(top, task.CanonicalPath(r.rec.Top)) {
			return busy
		}
	}
	return nil
}

// planRestore makes the plan of r with its work tree locked; the caller
// closes the plan, then unlocks.
func (d *Daemon) planRestore(ctx context.Context, r *restoring) (*rewind.Plan, func(), error) {
	if err := d.free(r); err != nil {
		return nil, nil, err
	}
	tree, err := rewind.Open(ctx, r.rec.Top)
	if err != nil || tree.GitDir != r.rec.GitDir {
		if ctx.Err() != nil {
			return nil, nil, d.restoreError(r, ctx.Err())
		}
		return nil, nil, wire.Errorf(wire.ErrNotFound, "%s: %s is not the work tree it was", r.method, r.rec.Top)
	}
	r.tree = tree
	unlock, _, err := d.lockTree(ctx, tree)
	if err != nil {
		return nil, nil, d.restoreError(r, err)
	}
	plan, err := tree.Plan(ctx, rewind.State{Commit: r.rec.Commit, Raw: r.rec.Raw})
	if err == nil {
		if err = d.free(r); err == nil {
			return plan, unlock, nil
		}
		plan.Close()
	}
	unlock()
	return nil, nil, d.restoreError(r, err)
}

func (d *Daemon) restoreError(r *restoring, err error) error {
	if we, ok := errors.AsType[*wire.Error](err); ok {
		return we
	}
	code := wire.ErrInternal
	switch {
	case errors.Is(err, rewind.ErrNoState):
		code = wire.ErrNotFound
	case errors.Is(err, rewind.ErrChanged):
		code = wire.ErrChanged
	case errors.Is(err, rewind.ErrBlocked):
		code = wire.ErrRefused
	}
	d.logf("daemon: session %s: %s: %v", r.s.s.ID, r.method, err)
	return wire.Errorf(code, "%s: %v", r.method, err)
}

// restorePreview serves session.restore_preview.
func (d *Daemon) restorePreview(p wire.RestoreParams) (wire.RestorePreview, error) {
	r, err := d.restoreTarget(wire.MethodSessionRestorePreview, p)
	if err != nil {
		return wire.RestorePreview{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), previewWithin)
	defer cancel()
	plan, unlock, err := d.planRestore(ctx, r)
	if err != nil {
		return wire.RestorePreview{}, err
	}
	defer unlock()
	defer plan.Close()
	inexact, err := plan.Inexact(ctx)
	if err != nil {
		return wire.RestorePreview{}, d.restoreError(r, err)
	}
	res := wire.RestorePreview{
		Worktree: r.tree.Top, Files: []wire.RestoreFile{}, Total: len(plan.Changes),
		Inexact: append([]string{}, inexact[:min(len(inexact), wire.RestoreListMax)]...),
		Left:    restoreSkips(plan.Left), Blocked: restoreSkips(plan.Blocked), Token: plan.Token,
	}
	for _, c := range plan.Changes[:min(len(plan.Changes), wire.RestoreListMax)] {
		res.Files = append(res.Files, wire.RestoreFile{Path: c.Path, Change: c.Do})
	}
	return res, nil
}

func restoreSkips(rs []rewind.Reason) []wire.RestoreSkip {
	out := []wire.RestoreSkip{}
	for _, r := range rs[:min(len(rs), wire.RestoreListMax)] {
		out = append(out, wire.RestoreSkip{Path: r.Path, Why: r.Why})
	}
	return out
}

// restore serves session.restore: what the preview of p.Token showed, or
// nothing. An agent whose turn starts meanwhile ends it, and it puts back
// what it had done; the hook that told of the turn waits for that.
func (d *Daemon) restore(p wire.RestoreParams) (wire.RestoreResult, error) {
	var none wire.RestoreResult
	r, err := d.restoreTarget(wire.MethodSessionRestore, p)
	if err != nil {
		return none, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), restoreWithin)
	defer cancel()
	plan, unlock, err := d.planRestore(ctx, r)
	if err != nil {
		return none, err
	}
	defer unlock()
	defer plan.Close()
	if plan.Token != p.Token {
		return none, wire.Errorf(wire.ErrChanged, "%s: the work tree is not as the preview showed it", r.method)
	}
	if len(plan.Changes) == 0 {
		return none, nil
	}

	d.mu.Lock()
	r.s.turns.LastRestore++
	n := r.s.turns.LastRestore
	d.mu.Unlock()
	ref := rewind.RestoreRef(p.ID, n)
	was, err := plan.Save(ctx, ref)
	if err != nil {
		return none, d.restoreError(r, err)
	}
	// Noted before a file is touched: were this process cut off in the
	// middle, the app could still take it back.
	d.mu.Lock()
	rec := stateOf(r.tree, was)
	r.s.turns.Restores = append(r.s.turns.Restores, restoreRec{
		N: n, At: d.opts.Now().UnixMilli(), Turn: p.Turn, Undoes: p.Restore, stateRec: rec,
	})
	err = d.saveTurnsLocked(r.s)
	d.mu.Unlock()
	if err == nil {
		err = plan.Apply(func() error { return d.free(r) }, r.keep)
	}
	if err == nil {
		d.logf("daemon: session %s: restored %d files of %s", p.ID, len(plan.Changes), r.tree.Top)
		return wire.RestoreResult{Restore: n, Total: len(plan.Changes)}, nil
	}
	if _, partly := errors.AsType[*rewind.RollbackError](err); !partly {
		d.mu.Lock()
		r.s.turns.Restores = slices.DeleteFunc(r.s.turns.Restores, func(x restoreRec) bool { return x.N == n })
		d.saveTurnsLocked(r.s)
		d.mu.Unlock()
	}
	return none, d.restoreError(r, err)
}

// sweepStates deletes the sessions' recorded states older than before from
// the repositories their turns name.
func (d *Daemon) sweepStates(sessions []string, before time.Time) {
	byRepo := map[string][]string{} // sessions
	gitDirs := map[string]string{}
	for _, id := range sessions {
		noted, err := rewind.ReposOf(d.layout.SessionDataDir(id))
		if err != nil {
			continue
		}
		maps.Copy(gitDirs, noted)
		for _, repo := range uniqueRepos(noted) {
			byRepo[repo] = append(byRepo[repo], id)
		}
	}
	for repo, ids := range byRepo {
		d.gitSweep(repo, func(ctx context.Context) error { return rewind.Prune(ctx, repo, before, ids...) })
	}
	for dir := range gitDirs {
		if _, err := rewind.ClearScratch(dir, before); err != nil {
			d.logf("daemon: retention: %v", err)
		}
	}
}

// dropSession deletes the recorded states of session id, whose output is
// too old, and its data directory. While a state cannot be deleted or a
// restore's files are left, the notes that name the repository stay, so
// that they are found again.
func (d *Daemon) dropSession(id string) error {
	dir := d.layout.SessionDataDir(id)
	repos, err := rewind.ReposOf(dir)
	if err != nil {
		d.logf("daemon: retention: session %s: turns: %v", id, err)
	}
	done := true
	for _, repo := range uniqueRepos(repos) {
		done = d.gitSweep(repo, func(ctx context.Context) error { return rewind.Forget(ctx, repo, id) }) && done
	}
	for gitDir := range repos {
		kept, err := rewind.ClearScratch(gitDir, time.Time{})
		done = done && err == nil && len(kept) == 0
	}
	if done {
		return os.RemoveAll(dir)
	}
	entries, err := os.ReadDir(dir)
	for _, e := range entries {
		if e.Name() != rewind.NotesFile {
			err = errors.Join(err, os.RemoveAll(filepath.Join(dir, e.Name())))
		}
	}
	return err
}

// gitSweep runs f on the repository repo and reports whether nothing of it
// is left to do.
func (d *Daemon) gitSweep(repo string, f func(context.Context) error) bool {
	if !task.IsDir(repo) {
		return true // the repository is gone, and the states with it
	}
	ctx, cancel := context.WithTimeout(context.Background(), sweepGitWithin)
	defer cancel()
	err := f(ctx)
	if err != nil {
		d.logf("daemon: retention: %s: %v", repo, err)
	}
	return err == nil
}

func uniqueRepos(byGitDir map[string]string) []string {
	return slices.Compact(slices.Sorted(maps.Values(byGitDir)))
}
