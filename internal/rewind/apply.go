package rewind

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Save records the present state of the plan's work tree under ref, so that
// the restore can be taken back, and gets the files to write ready. Nothing
// in the work tree changes. A second ref, <ref>-raw, keeps State.Raw.
func (p *Plan) Save(ctx context.Context, ref string) (State, error) {
	if len(p.Blocked) > 0 {
		return State{}, ErrBlocked
	}
	if err := p.stage(ctx); err != nil {
		return State{}, err
	}
	n := p.nowTold
	for _, e := range p.entries {
		if e.creates() {
			n.absent = append(n.absent, e.path)
		}
	}
	commit, err := p.t.keep(ctx, ref, p.now, n)
	if err != nil {
		return State{}, err
	}
	st := State{Commit: commit}
	if p.raw != "" {
		if st.Raw, err = p.t.keep(ctx, ref+"-raw", p.raw, notes{}); err != nil {
			return State{}, err
		}
	}
	return st, nil
}

func (p *Plan) staged(rel string) string {
	return filepath.Join(p.scratch, "new", filepath.FromSlash(rel))
}

// stage writes the target's files beside the work tree and makes sure that
// every file to replace is recorded byte for byte.
func (p *Plan) stage(ctx context.Context) error {
	var olds, news []string
	for _, e := range p.entries {
		if !e.creates() {
			olds = append(olds, e.path)
		}
		if !e.deletes() {
			news = append(news, e.path)
		}
	}
	oldDir, newDir := filepath.Join(p.scratch, "old"), filepath.Join(p.scratch, "new")
	if len(olds) > 0 {
		if err := p.checkOut(ctx, p.nowIndex(), oldDir, []byte(joinZ(olds))); err != nil {
			return err
		}
	}
	if len(news) > 0 {
		if err := p.checkOut(ctx, p.targetIndex(), newDir, []byte(joinZ(news))); err != nil {
			return err
		}
	}
	if err := p.stageRaw(ctx, news); err != nil {
		return err
	}
	for _, rel := range news {
		// git checkout-index tells of a file it could not write on stderr
		// alone.
		if _, err := os.Lstat(p.staged(rel)); err != nil {
			return fmt.Errorf("git could not write %s", rel)
		}
	}
	p.disk = make(map[string]fs.FileInfo, len(olds))
	var info strings.Builder
	for _, rel := range olds {
		st, err := os.Lstat(p.t.path(rel))
		if err != nil {
			return ErrChanged
		}
		p.disk[rel] = st
		same, err := sameContent(p.t.path(rel), filepath.Join(oldDir, filepath.FromSlash(rel)))
		if err != nil {
			return err
		}
		if same {
			continue
		}
		if !st.Mode().IsRegular() {
			return ErrChanged
		}
		f, err := os.Open(p.t.path(rel))
		if err != nil {
			return err
		}
		sha, err := oneLine(p.t.git(ctx, "", f, "hash-object", "-w", "--no-filters", "--stdin"))
		f.Close()
		if err != nil {
			return err
		}
		fmt.Fprintf(&info, "100644 %s\t%s\x00", sha, rel)
	}
	if info.Len() == 0 {
		return nil
	}
	index := filepath.Join(p.scratch, "raw.index")
	if _, err := p.t.git(ctx, index, strings.NewReader(info.String()), "update-index", "-z", "--index-info"); err != nil {
		return err
	}
	var err error
	p.raw, err = p.t.writeTree(ctx, index)
	return err
}

// stageRaw replaces the staged files that the target recorded as they were.
func (p *Plan) stageRaw(ctx context.Context, news []string) error {
	if p.target.Raw == "" {
		return nil
	}
	out, err := p.t.git(ctx, "", nil, "ls-tree", "-r", "-z", p.target.Raw)
	if err != nil {
		return err
	}
	for f := range fields(out) {
		meta, rel, _ := strings.Cut(f, "\t")
		m := strings.Fields(meta)
		if len(m) != 3 || !slices.Contains(news, rel) {
			continue
		}
		b, err := p.t.git(ctx, "", nil, "cat-file", "blob", m[2])
		if err != nil {
			return err
		}
		if err := os.WriteFile(p.staged(rel), b, 0o666); err != nil {
			return err
		}
	}
	return nil
}

// sameContent reports whether a and b are the same kind of file with the
// same bytes, or links to the same place. A missing b differs.
func sameContent(a, b string) (bool, error) {
	as, err := os.Lstat(a)
	if err != nil {
		return false, err
	}
	bs, err := os.Lstat(b)
	if err != nil || as.Mode().Type() != bs.Mode().Type() {
		return false, nil
	}
	if as.Mode()&fs.ModeSymlink != 0 {
		at, err := os.Readlink(a)
		if err != nil {
			return false, err
		}
		bt, err := os.Readlink(b)
		return at == bt, err
	}
	if as.Size() != bs.Size() {
		return false, nil
	}
	af, err := os.Open(a)
	if err != nil {
		return false, err
	}
	defer af.Close()
	bf, err := os.Open(b)
	if err != nil {
		return false, err
	}
	defer bf.Close()
	ab, bb := make([]byte, 64<<10), make([]byte, 64<<10)
	for {
		n, aerr := io.ReadFull(af, ab)
		m, berr := io.ReadFull(bf, bb)
		if !bytes.Equal(ab[:n], bb[:m]) {
			return false, nil
		}
		if aerr != nil || berr != nil {
			if errors.Is(aerr, io.EOF) || errors.Is(aerr, io.ErrUnexpectedEOF) {
				return true, nil
			}
			return false, errors.Join(aerr, berr)
		}
	}
}

// RollbackError is a restore that failed and could not put everything back.
// The files it had moved are kept in Dir (moved/, named by moved.txt), and in
// the state Save recorded.
type RollbackError struct {
	Err, Rollback error
	Dir           string
}

func (e *RollbackError) Error() string {
	return fmt.Sprintf("%v; putting the files back failed too: %v (they are kept in %s)", e.Err, e.Rollback, e.Dir)
}

func (e *RollbackError) Unwrap() error { return e.Err }

// Apply puts the state back, after Save. It moves the files it replaces out
// of the work tree, checks each is still the one that was recorded, and
// writes no file over another. goOn, asked before each step, ends the
// restore with its error. Whatever ends it, every step taken is undone
// first; when one cannot be, the error is a *RollbackError. Directories
// left empty go, but for keep (absolute paths: the sessions' working
// directories) and those above them.
func (p *Plan) Apply(goOn func() error, keep []string) error {
	if len(p.Blocked) > 0 {
		return ErrBlocked
	}
	a := &applying{p: p, keep: keep}
	err := a.run(goOn)
	if err == nil {
		return nil
	}
	if rerr := a.rollBack(); rerr != nil {
		kept := p.scratch
		p.scratch = "" // Close leaves it, and so does ClearScratch
		return &RollbackError{Err: err, Rollback: rerr, Dir: kept}
	}
	return err
}

type applying struct {
	p    *Plan
	keep []string
	undo []func() error // the steps taken, oldest first
	n    int            // files moved out
	list *os.File       // movedList
}

func (a *applying) run(goOn func() error) error {
	if err := os.MkdirAll(filepath.Join(a.p.scratch, movedDir), 0o700); err != nil {
		return err
	}
	var err error
	if a.list, err = os.Create(filepath.Join(a.p.scratch, movedList)); err != nil {
		return err
	}
	defer a.list.Close()
	for _, e := range a.p.entries {
		if e.creates() {
			continue
		}
		if err := errors.Join(goOn(), a.realDirs(e.path)); err != nil {
			return err
		}
		if err := a.moveOut(e.path); err != nil {
			return err
		}
	}
	for _, e := range a.p.entries {
		if e.deletes() {
			if err := a.dropEmpty(path.Dir(e.path)); err != nil {
				return err
			}
		}
	}
	for _, e := range a.p.entries {
		if e.deletes() {
			continue
		}
		if err := goOn(); err != nil {
			return err
		}
		if err := a.place(e); err != nil {
			return err
		}
	}
	return goOn()
}

func (a *applying) rollBack() error {
	var errs []error
	for _, undo := range slices.Backward(a.undo) {
		errs = append(errs, undo())
	}
	return errors.Join(errs...)
}

// realDirs makes sure no directory above rel became a link: the file behind
// it would be another one.
func (a *applying) realDirs(rel string) error {
	if at, st := a.p.t.standing(rel); st == nil || at != rel {
		return ErrChanged
	}
	return nil
}

// moveOut moves the file at rel out of the work tree. It must be the one
// Save recorded.
func (a *applying) moveOut(rel string) error {
	from := a.p.t.path(rel)
	a.n++
	to := filepath.Join(a.p.scratch, movedDir, strconv.Itoa(a.n))
	// Written first: were this process cut off, it tells where the file was.
	if _, err := fmt.Fprintf(a.list, "%d\t%s\n", a.n, from); err != nil {
		return err
	}
	if err := move(from, to); err != nil {
		return err
	}
	a.undo = append(a.undo, func() error { return move(to, from) })
	st, err := os.Lstat(to)
	if err != nil {
		return err
	}
	was := a.p.disk[rel]
	if st.Size() != was.Size() || st.Mode() != was.Mode() ||
		st.Mode().IsRegular() && !st.ModTime().Equal(was.ModTime()) {
		return ErrChanged
	}
	if st.Mode()&fs.ModeSymlink != 0 {
		if same, err := sameContent(to, filepath.Join(a.p.scratch, "old", filepath.FromSlash(rel))); err != nil || !same {
			return errors.Join(ErrChanged, err)
		}
	}
	return nil
}

// dropEmpty removes the directory dir and those above it that are empty.
func (a *applying) dropEmpty(dir string) error {
	for ; dir != "."; dir = path.Dir(dir) {
		full := a.p.t.path(dir)
		if a.kept(full) {
			return nil
		}
		st, err := os.Lstat(full)
		if errors.Is(err, fs.ErrNotExist) {
			continue // gone with another file's
		}
		if err != nil {
			return err
		}
		if !st.IsDir() || os.Remove(full) != nil {
			return nil // not empty
		}
		a.undo = append(a.undo, func() error {
			if err := os.Mkdir(full, st.Mode().Perm()); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
			return nil
		})
	}
	return nil
}

func (a *applying) kept(dir string) bool {
	return slices.ContainsFunc(a.keep, func(k string) bool {
		rel, err := filepath.Rel(dir, k)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	})
}

// place puts the staged file of e into the work tree, where nothing stands
// any more.
func (a *applying) place(e entry) error {
	to, from := a.p.t.path(e.path), a.p.staged(e.path)
	if err := a.makeDirs(path.Dir(e.path)); err != nil {
		return err
	}
	// Empty directories may be left where a file goes.
	if st, err := os.Lstat(to); err == nil && st.IsDir() {
		if err := a.dropEmptyBelow(e.path); err != nil {
			return err
		}
	}
	// git knows of a file's mode only whether it is executable: the rest
	// stays as it was.
	if was := a.p.disk[e.path]; was != nil && was.Mode().IsRegular() && e.to != "120000" {
		perm := was.Mode().Perm() &^ 0o111
		if e.to == "100755" {
			perm |= perm & 0o444 >> 2
		}
		if err := os.Chmod(from, perm); err != nil {
			return err
		}
	}
	if err := move(from, to); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return ErrChanged
		}
		return err
	}
	placed, err := os.Lstat(to)
	if err != nil {
		return err
	}
	a.undo = append(a.undo, func() error {
		st, err := os.Lstat(to)
		if err != nil {
			return err
		}
		if st.Size() != placed.Size() || !st.ModTime().Equal(placed.ModTime()) {
			return fmt.Errorf("%s changed since it was put back", e.path)
		}
		return os.Remove(to)
	})
	return nil
}

// makeDirs makes the directories down to dir that are missing.
func (a *applying) makeDirs(dir string) error {
	if dir == "." {
		return nil
	}
	if err := a.makeDirs(path.Dir(dir)); err != nil {
		return err
	}
	full := a.p.t.path(dir)
	st, err := os.Lstat(full)
	switch {
	case err == nil && st.IsDir():
		return nil
	case err == nil:
		return ErrChanged
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	if err := os.Mkdir(full, 0o777); err != nil {
		return err
	}
	a.undo = append(a.undo, func() error { return os.Remove(full) })
	return nil
}

// dropEmptyBelow removes the directory rel, which holds nothing but empty
// directories.
func (a *applying) dropEmptyBelow(rel string) error {
	var dirs []string
	err := filepath.WalkDir(a.p.t.path(rel), func(f string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return ErrChanged // it had none when the plan was made
		}
		dirs = append(dirs, f)
		return nil
	})
	if err != nil {
		return err
	}
	for _, full := range slices.Backward(dirs) {
		st, err := os.Lstat(full)
		if err != nil {
			return err
		}
		if err := os.Remove(full); err != nil {
			return err
		}
		a.undo = append(a.undo, func() error { return os.Mkdir(full, st.Mode().Perm()) })
	}
	return nil
}

// move moves a file or a link, never over another: fs.ErrExist.
func move(from, to string) error {
	st, err := os.Lstat(from)
	if err != nil {
		return err
	}
	if st.Mode()&fs.ModeSymlink != 0 {
		target, err := os.Readlink(from)
		if err != nil {
			return err
		}
		if err := os.Symlink(target, to); err != nil {
			return err
		}
		return os.Remove(from)
	}
	if err := os.Link(from, to); err == nil {
		return os.Remove(from)
	} else if errors.Is(err, fs.ErrExist) {
		return err
	}
	// No hard links here, or another file system.
	if _, err := os.Lstat(to); err == nil {
		return fs.ErrExist
	}
	if os.Rename(from, to) == nil {
		return nil
	}
	if err := copyFile(from, to, st.Mode().Perm()); err != nil {
		return err
	}
	if err := errors.Join(os.Chmod(to, st.Mode().Perm()), os.Chtimes(to, st.ModTime(), st.ModTime())); err != nil {
		os.Remove(to)
		return err
	}
	// What was written while it was copied is not in the copy.
	if now, err := os.Lstat(from); err != nil || !now.ModTime().Equal(st.ModTime()) || now.Size() != st.Size() {
		os.Remove(to)
		return ErrChanged
	}
	return os.Remove(from)
}
