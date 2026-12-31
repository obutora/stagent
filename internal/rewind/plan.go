package rewind

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// State is a recorded state of a work tree.
type State struct {
	Commit string
	// Raw is a commit of the files Commit does not give back byte for byte
	// ("": none): git converts line endings and runs filters on the way in
	// and out, and these files were not what it would write.
	Raw string
}

// What a restore does to a file (Change.Do).
const (
	Modify = "modify"
	Create = "create"
	Delete = "delete"
)

// Change is a file a restore changes.
type Change struct {
	Path string // slash-separated, below the work tree's root
	Do   string
}

// Why a file is left alone or in the way (Reason.Why).
const (
	// WhySubmodule: a submodule's commit differs; its files are its own.
	WhySubmodule = "submodule"
	// WhyIgnored: the file was not recorded because it was ignored then,
	// so it may have been there.
	WhyIgnored = "ignored"
	// WhyHidden: git was told not to look at the file (sparse checkout,
	// assume-unchanged).
	WhyHidden = "hidden"
	// WhyInTheWay: what stands at the path (a directory with files no
	// snapshot holds, a socket, a device) is no file to replace.
	WhyInTheWay = "in_the_way"
	// WhyOtherRepo: the path is inside another repository, or was when the
	// state was recorded: its files are in no state.
	WhyOtherRepo = "other_repository"
)

// Reason names a file and why it is not restored.
type Reason struct{ Path, Why string }

var (
	// ErrNoState: the recorded state is not in the repository any more.
	ErrNoState = errors.New("the recorded state is gone")
	// ErrChanged: a file changed while it was being restored.
	ErrChanged = errors.New("the work tree changed meanwhile")
	// ErrBlocked: Plan.Blocked is not empty.
	ErrBlocked = errors.New("files stand in the way of the restore")
)

const gitlink = "160000"

// entry is a path whose recorded state differs from the present one.
type entry struct {
	path     string
	from, to string // modes, "000000" where there is no file
}

func (e entry) deletes() bool { return e.to == "000000" }
func (e entry) creates() bool { return e.from == "000000" }

func (e entry) change() Change {
	switch {
	case e.deletes():
		return Change{e.path, Delete}
	case e.creates():
		return Change{e.path, Create}
	}
	return Change{e.path, Modify}
}

// Plan is what putting a state back would do, from the present state of
// the work tree. Making one changes no file. Close it.
type Plan struct {
	Changes []Change
	// Left are the files that differ and are left alone.
	Left []Reason
	// Blocked are the files that keep the restore from starting.
	Blocked []Reason
	// Token stands for the plan: the plan of the same state of an
	// unchanged work tree has the same.
	Token string

	t       *Tree
	target  State
	entries []entry
	scratch string
	then    notes  // the target's
	now     string // tree of the present state
	nowTold notes  // what now does not tell
	raw     string // tree of the files now does not give back exactly
	disk    map[string]fs.FileInfo
}

// Plan works out how to put target back.
func (t *Tree) Plan(ctx context.Context, target State) (*Plan, error) {
	if _, err := t.git(ctx, "", nil, "cat-file", "-e", target.Commit+"^{tree}"); err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		return nil, ErrNoState
	}
	// Beside the repository's own files, so that files move between it and
	// the work tree with a rename.
	base := filepath.Join(t.GitDir, scratchBase)
	if err := os.MkdirAll(base, 0o700); err != nil {
		return nil, err
	}
	scratch, err := os.MkdirTemp(base, restorePrefix)
	if err != nil {
		return nil, err
	}
	p := &Plan{t: t, target: target, scratch: scratch}
	if err := p.make(ctx); err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

// scratchBase holds the restores' directories (restorePrefix…), in the work
// tree's git directory.
const (
	scratchBase   = "stagent"
	restorePrefix = "restore-"
)

// Close removes what the plan keeps on disk.
func (p *Plan) Close() {
	if p.scratch != "" {
		os.RemoveAll(p.scratch)
		p.scratch = ""
	}
}

func (p *Plan) nowIndex() string    { return filepath.Join(p.scratch, "now.index") }
func (p *Plan) targetIndex() string { return filepath.Join(p.scratch, "target.index") }

func (p *Plan) make(ctx context.Context) error {
	var err error
	if p.then, err = p.t.notesOf(ctx, p.target.Commit); err != nil {
		return err
	}
	if p.now, p.nowTold, err = p.t.snapshot(ctx, p.nowIndex(), 0); err != nil {
		return err
	}
	if _, err := p.t.git(ctx, p.targetIndex(), nil, "read-tree", p.target.Commit); err != nil {
		return err
	}
	entries, err := p.diff(ctx)
	if err != nil {
		return err
	}
	// A file the restore would write over may be one the snapshot passed
	// over: ignored since, say. It is recorded as well, so that nothing is
	// written over that could not come back.
	if unseen := p.unseen(entries); len(unseen) > 0 {
		if _, err := p.t.git(ctx, p.nowIndex(), strings.NewReader(joinZ(unseen)), "update-index", "--add", "-z", "--stdin"); err != nil {
			return err
		}
		if p.now, err = p.t.writeTree(ctx, p.nowIndex()); err != nil {
			return err
		}
		if p.nowTold.sizes, err = p.t.sizes(ctx, p.nowIndex(), p.nowTold.set); err != nil {
			return err
		}
		if entries, err = p.diff(ctx); err != nil {
			return err
		}
	}
	if err := p.sort(ctx, entries); err != nil {
		return err
	}
	h := sha256.New()
	fmt.Fprintln(h, p.now, p.target, p.entries, p.Left, p.Blocked)
	p.Token = hex.EncodeToString(h.Sum(nil)[:16])
	return nil
}

func joinZ(paths []string) string { return strings.Join(paths, "\x00") + "\x00" }

// diff lists what differs between the present state and the target.
func (p *Plan) diff(ctx context.Context) ([]entry, error) {
	out, err := p.t.git(ctx, "", nil, "diff-tree", "-r", "-z", "--raw", "--no-renames", p.now, p.target.Commit+"^{tree}")
	if err != nil {
		return nil, err
	}
	var es []entry
	meta := ""
	for f := range fields(out) {
		if meta == "" {
			meta = f
			continue
		}
		m := strings.Fields(strings.TrimPrefix(meta, ":"))
		if len(m) != 5 {
			return nil, fmt.Errorf("git diff-tree: unexpected %q", meta)
		}
		es = append(es, entry{path: f, from: m[0], to: m[1]})
		meta = ""
	}
	return es, nil
}

// unseen lists the files on disk that entries would write over and that the
// present state does not hold: at a path it creates, or as a file where the
// path needs a directory.
func (p *Plan) unseen(entries []entry) []string {
	gone := map[string]bool{}
	for _, e := range entries {
		if e.deletes() {
			gone[e.path] = true
		}
	}
	found := map[string]bool{}
	for _, e := range entries {
		if !e.creates() || e.to == gitlink {
			continue
		}
		at, st := p.t.standing(e.path)
		if st == nil || gone[at] || !recordable(st) || at == e.path && p.renamed(e.path, st, gone) {
			continue
		}
		found[at] = true
	}
	return sortedKeys(found)
}

func sortedKeys(m map[string]bool) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}

func recordable(st fs.FileInfo) bool {
	return st.Mode().IsRegular() || st.Mode()&fs.ModeSymlink != 0
}

// standing is the first thing on the way down to rel that is no directory,
// or rel itself (a directory too); nil when nothing stands there.
func (t *Tree) standing(rel string) (string, fs.FileInfo) {
	for i := 0; ; {
		n := strings.IndexByte(rel[i:], '/')
		at := rel
		if n >= 0 {
			at = rel[:i+n]
		}
		st, err := os.Lstat(t.path(at))
		if err != nil {
			return "", nil
		}
		if n < 0 || !st.IsDir() {
			return at, st
		}
		i += n + 1
	}
}

// renamed reports whether the file st found at rel is one of gone under
// another spelling: on a file system that does not tell Foo from foo, the
// file at Foo is the foo the restore deletes first.
func (p *Plan) renamed(rel string, st fs.FileInfo, gone map[string]bool) bool {
	names, err := os.ReadDir(filepath.Dir(p.t.path(rel)))
	if err != nil {
		return false
	}
	base := path.Base(rel)
	if slices.ContainsFunc(names, func(d fs.DirEntry) bool { return d.Name() == base }) {
		return false // it has the very name: a file of its own
	}
	for g := range gone {
		if gs, err := os.Lstat(p.t.path(g)); err == nil && os.SameFile(gs, st) {
			return true
		}
	}
	return false
}

// sort tells the entries to restore from those to leave alone and those in
// the way.
func (p *Plan) sort(ctx context.Context, entries []entry) error {
	if len(entries) == 0 {
		return nil
	}
	hidden, err := p.hidden(ctx)
	if err != nil {
		return err
	}
	// Files the target does not have are the turn's, but for those that
	// were there and are in no state: ignored ones and those of other
	// repositories. absent are known not to have been there.
	absent := map[string]bool{}
	for _, f := range p.then.absent {
		absent[f] = true
	}
	ignored, err := p.ignoredThen(ctx, entries, absent)
	if err != nil {
		return err
	}
	repoThen := map[string]string{} // why, by its directory
	for _, dir := range p.then.nested {
		repoThen[dir] = WhyOtherRepo
	}
	for _, e := range entries {
		if e.to == gitlink {
			repoThen[e.path] = WhySubmodule
		}
	}
	left := map[string]bool{}
	for _, e := range entries {
		if e.deletes() && !absent[e.path] {
			if dir := above(e.path, repoThen); dir != "" {
				// Told once for all of its files.
				if why := (Reason{dir, repoThen[dir]}); !left[dir] {
					left[dir] = true
					p.Left = append(p.Left, why)
				}
				left[e.path] = true
				continue
			}
		}
		why := ""
		switch {
		case e.from == gitlink || e.to == gitlink:
			why = WhySubmodule
		case hidden[e.path]:
			why = WhyHidden
		case e.deletes() && ignored[e.path]:
			why = WhyIgnored
		}
		if why != "" {
			if !left[e.path] {
				left[e.path] = true
				p.Left = append(p.Left, Reason{e.path, why})
			}
			continue
		}
		p.entries = append(p.entries, e)
		p.Changes = append(p.Changes, e.change())
	}
	gone := map[string]bool{}
	for _, e := range p.entries {
		if e.deletes() {
			gone[e.path] = true
		}
	}
	repos := map[string]bool{}
	for _, e := range p.entries {
		if why := p.inTheWay(e, left, gone, repos); why != "" {
			p.Blocked = append(p.Blocked, Reason{e.path, why})
		}
	}
	return nil
}

// above is the directory above rel that is in dirs ("": none is).
func above(rel string, dirs map[string]string) string {
	for dir := path.Dir(rel); dir != "."; dir = path.Dir(dir) {
		if _, ok := dirs[dir]; ok {
			return dir
		}
	}
	return ""
}

// inTheWay is why e cannot be restored ("": it can). repos remembers which
// directories hold a repository of their own.
func (p *Plan) inTheWay(e entry, left, gone, repos map[string]bool) string {
	for dir := path.Dir(e.path); dir != "."; dir = path.Dir(dir) {
		if left[dir] {
			return WhyInTheWay
		}
		other, known := repos[dir]
		if !known {
			_, err := os.Lstat(filepath.Join(p.t.path(dir), ".git"))
			other = err == nil
			repos[dir] = other
		}
		if other {
			return WhyOtherRepo
		}
	}
	if !e.creates() {
		return ""
	}
	at, st := p.t.standing(e.path)
	switch {
	case st == nil || gone[at] || at == e.path && p.renamed(e.path, st, gone):
		return ""
	case !st.IsDir():
		return WhyInTheWay // nothing git records
	}
	// A directory gives way when the restore deletes every file in it.
	blocked := ""
	filepath.WalkDir(p.t.path(e.path), func(f string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(p.t.Top, f)
		if err != nil || rerr != nil || !gone[filepath.ToSlash(rel)] {
			blocked = WhyInTheWay
			return fs.SkipAll
		}
		return nil
	})
	return blocked
}

// hidden are the files the index says not to look at: what it holds of them
// is not what is on disk.
func (p *Plan) hidden(ctx context.Context) (map[string]bool, error) {
	out, err := p.t.git(ctx, p.nowIndex(), nil, "ls-files", "-z", "-v")
	if err != nil {
		return nil, err
	}
	m := map[string]bool{}
	for f := range fields(out) {
		// "S <path>": skip-worktree; a lowercase tag: assume-unchanged.
		if len(f) > 2 && (f[0] == 'S' || f[0] >= 'a' && f[0] <= 'z') {
			m[f[2:]] = true
		}
	}
	return m, nil
}

// ignoredThen are the files among those entries deletes that the target's
// ignore rules pass over: that the target does not have them does not tell
// they were not there, unless they are absent.
func (p *Plan) ignoredThen(ctx context.Context, entries []entry, absent map[string]bool) (map[string]bool, error) {
	var dels []string
	for _, e := range entries {
		if e.deletes() && !absent[e.path] {
			dels = append(dels, e.path)
		}
	}
	if len(dels) == 0 {
		return nil, nil
	}
	rules, err := p.t.git(ctx, p.targetIndex(), nil, "ls-files", "-z", "--", ":(top,glob)**/.gitignore")
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(p.scratch, "rules")
	if err := p.checkOut(ctx, p.targetIndex(), dir, rules); err != nil {
		return nil, err
	}
	if err := prependRules(filepath.Join(dir, ".gitignore"), p.then.exclude); err != nil {
		return nil, err
	}
	out, err := git(ctx, cmd{dir: dir, gitDir: p.t.GitDir, index: p.targetIndex(), stdin: strings.NewReader(joinZ(dels))},
		"check-ignore", "--no-index", "-z", "--stdin")
	// Exit code 1: none is.
	if ee, ok := errors.AsType[*exec.ExitError](err); err != nil && (!ok || ee.ExitCode() != 1) {
		return nil, err
	}
	m := map[string]bool{}
	for f := range fields(out) {
		m[f] = true
	}
	return m, nil
}

// prependRules puts the rules that were outside the work tree before those
// of its top .gitignore, which are stronger.
func prependRules(file, rules string) error {
	if rules == "" {
		return nil
	}
	if !strings.HasSuffix(rules, "\n") {
		rules += "\n"
	}
	// git reads no .gitignore that is a link.
	if st, err := os.Lstat(file); err == nil && st.Mode().IsRegular() {
		rules += readText(file)
	}
	if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.WriteFile(file, []byte(rules), 0o600)
}

// Inexact lists the files the restore writes that do not come back byte for
// byte as they were: git converts line endings and runs filters on the way
// in and out, and what it gives back has another size than the file had.
func (p *Plan) Inexact(ctx context.Context) ([]string, error) {
	if len(p.then.sizes) == 0 {
		return nil, nil
	}
	had := map[string]int64{}
	for _, e := range p.entries {
		if !e.deletes() {
			had[e.path] = -1
		}
	}
	if p.target.Raw != "" { // these come back as they were
		out, err := p.t.git(ctx, "", nil, "ls-tree", "-r", "-z", "--name-only", p.target.Raw)
		if err != nil {
			return nil, err
		}
		for rel := range fields(out) {
			delete(had, rel)
		}
	}
	files, err := p.t.git(ctx, p.targetIndex(), nil, "ls-files", "-z")
	if err != nil {
		return nil, err
	}
	var back []string
	i := 0
	for rel := range fields(files) {
		if _, ok := had[rel]; ok && i < len(p.then.sizes) && p.then.sizes[i] >= 0 {
			had[rel] = p.then.sizes[i]
			back = append(back, rel)
		}
		i++
	}
	if len(back) == 0 {
		return nil, nil
	}
	dir := filepath.Join(p.scratch, "back")
	defer os.RemoveAll(dir)
	if err := p.checkOut(ctx, p.targetIndex(), dir, []byte(joinZ(back))); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(back, func(rel string) bool {
		st, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel)))
		return err == nil && st.Size() == had[rel]
	}), nil
}

// checkOut writes the files of index named by paths (NUL-terminated) below
// dir, which it makes, as git would write them into the work tree. dir is
// taken for the work tree, so the attributes in force are the index's own.
func (p *Plan) checkOut(ctx context.Context, index, dir string, paths []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil || len(paths) == 0 {
		return err
	}
	_, err := git(ctx, cmd{dir: dir, gitDir: p.t.GitDir, index: index, stdin: bytes.NewReader(paths)}, "checkout-index", "-z", "--stdin")
	return err
}
