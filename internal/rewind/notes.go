package rewind

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// notes tell of a recorded state what its tree does not. The message of its
// commit holds them, a line each.
type notes struct {
	// absent are files known not to have been there: that the tree lacks a
	// file may only tell that it was ignored.
	absent []string
	// nested are the other repositories inside the work tree that the
	// repository does not know as submodules.
	nested []string
	// exclude are the ignore rules that are in no file of the tree: the
	// user's (core.excludesFile) and the repository's (info/exclude).
	exclude string
	// sizes are the sizes on disk of the tree's files, in its order (-1: no
	// regular file); none where git converts no file on its way in or out.
	// A file it gives back with another size does not have the bytes it had.
	sizes []int64

	// set are the settings they were made by (Tree.settings); not kept.
	set map[string]string
}

const (
	absentNote  = "absent "
	nestedNote  = "nested "
	excludeNote = "exclude "
	sizesNote   = "sizes "
)

// keep makes a commit of tree with n and points ref at it.
func (t *Tree) keep(ctx context.Context, ref, tree string, n notes) (string, error) {
	var msg strings.Builder
	msg.WriteString("stagent: " + strings.TrimPrefix(ref, refRoot) + "\n\n")
	for _, path := range n.absent {
		msg.WriteString(absentNote + strconv.QuoteToASCII(path) + "\n")
	}
	for _, path := range n.nested {
		msg.WriteString(nestedNote + strconv.QuoteToASCII(path) + "\n")
	}
	if n.exclude != "" {
		msg.WriteString(excludeNote + strconv.QuoteToASCII(n.exclude) + "\n")
	}
	if len(n.sizes) > 0 {
		b := []byte(sizesNote)
		for _, size := range n.sizes {
			b = append(strconv.AppendInt(b, size, 10), ' ')
		}
		msg.Write(append(b, '\n'))
	}
	commit, err := oneLine(t.git(ctx, "", strings.NewReader(msg.String()), "commit-tree", tree))
	if err != nil {
		return "", err
	}
	if _, err := t.git(ctx, "", nil, "update-ref", ref, commit); err != nil {
		return "", err
	}
	return commit, nil
}

// notesOf reads what keep wrote.
func (t *Tree) notesOf(ctx context.Context, commit string) (notes, error) {
	var n notes
	out, err := t.git(ctx, "", nil, "cat-file", "commit", commit)
	if err != nil {
		return n, err
	}
	for line := range strings.Lines(string(out)) {
		note, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		if note+" " == sizesNote {
			for f := range strings.FieldsSeq(value) {
				size, err := strconv.ParseInt(f, 10, 64)
				if err != nil {
					return n, err
				}
				n.sizes = append(n.sizes, size)
			}
			continue
		}
		text, err := strconv.Unquote(value)
		if err != nil {
			continue // git's own header
		}
		switch note + " " {
		case absentNote:
			n.absent = append(n.absent, text)
		case nestedNote:
			n.nested = append(n.nested, text)
		case excludeNote:
			n.exclude = text
		}
	}
	return n, nil
}

// settings are the repository's core.* settings the notes need, by their
// name in lower case. One without a value is "true".
func (t *Tree) settings(ctx context.Context) (map[string]string, error) {
	out, err := t.git(ctx, "", nil, "config", "-z", "--get-regexp", `^core\.(autocrlf|attributesfile|excludesfile)$`)
	// Exit code 1: none is set.
	if ee, ok := errors.AsType[*exec.ExitError](err); err != nil && (!ok || ee.ExitCode() != 1) {
		return nil, err
	}
	set := map[string]string{}
	for f := range fields(out) {
		name, value, ok := strings.Cut(f, "\n")
		if !ok {
			value = "true"
		}
		set[name] = value
	}
	return set, nil
}

// userFile reads the file that setting names, or git's own choice for it:
// name in the user's git configuration directory. One git cannot read has
// no say, so neither has it here.
func (t *Tree) userFile(set map[string]string, setting, name string) string {
	home := os.Getenv("HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	file, ok := set[setting]
	switch rest, inHome := strings.CutPrefix(file, "~/"); {
	case !ok && os.Getenv("XDG_CONFIG_HOME") != "":
		file = filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "git", name)
	case !ok:
		file = filepath.Join(home, ".config", "git", name)
	case inHome:
		file = filepath.Join(home, rest)
	case !filepath.IsAbs(file):
		file = filepath.Join(t.Top, file)
	}
	return readText(file)
}

func (t *Tree) infoFile(name string) string { return readText(filepath.Join(t.Repo, "info", name)) }

// readText reads the file at path, without a byte order mark ("": there is
// none).
func readText(path string) string {
	b, _ := os.ReadFile(path)
	return strings.TrimPrefix(string(b), "\ufeff")
}

// outerRules are the ignore rules outside the work tree, the stronger last,
// as one file of them.
func (t *Tree) outerRules(set map[string]string) string {
	rules := t.userFile(set, "core.excludesfile", "ignore")
	if rules != "" && !strings.HasSuffix(rules, "\n") {
		rules += "\n"
	}
	return rules + t.infoFile("exclude")
}

// sizes are notes.sizes of the files of index.
func (t *Tree) sizes(ctx context.Context, index string, set map[string]string) ([]int64, error) {
	files, err := t.git(ctx, index, nil, "ls-files", "-z")
	if err != nil || !t.converts(set, files) {
		return nil, err
	}
	var sizes []int64
	for rel := range fields(files) {
		size := int64(-1)
		if st, err := os.Lstat(t.path(rel)); err == nil && st.Mode().IsRegular() {
			size = st.Size()
		}
		sizes = append(sizes, size)
	}
	return sizes, ctx.Err()
}

// converts reports whether git may change files (NUL-terminated) as it
// takes them in or gives them back: line endings by core.autocrlf, or
// anything by attributes.
func (t *Tree) converts(set map[string]string, files []byte) bool {
	switch strings.ToLower(set["core.autocrlf"]) {
	case "", "false", "no", "off", "0":
	default:
		return true
	}
	if t.infoFile("attributes") != "" || t.userFile(set, "core.attributesfile", "attributes") != "" {
		return true
	}
	for rel := range fields(files) {
		if path.Base(rel) == ".gitattributes" {
			return true
		}
	}
	return false
}
