package transcript

import (
	"encoding/json"
	"strings"

	"github.com/obutora/stagent/internal/linediff"
	"github.com/obutora/stagent/internal/wire"
)

// fileChange is what a file-changing tool call does to one file, as its
// input tells: the lines it adds and removes and, when asked, the change as
// a unified diff ("" when the input does not hold the change's text).
type fileChange struct {
	wire.FileChange
	patch string
}

// The input keys of a file-changing tool's text.
var (
	// replaceKeys pair the replaced text's key with the replacement's:
	// Claude Code's, Qwen Code's and Grok Build's edits, OpenCode's,
	// Copilot CLI's (and str_replace_editor's), Pi's edits, Antigravity
	// CLI's edit_file and replace_file_content.
	replaceKeys = [][2]string{
		{"old_string", "new_string"}, {"oldString", "newString"}, {"old_str", "new_str"},
		{"oldText", "newText"}, {"old_text", "new_text"}, {"Target", "Replacement"},
		{"TargetContent", "ReplacementContent"},
	}
	// editListKeys hold a list of replacements: Claude Code's MultiEdit,
	// Pi's and OpenCode's multiedit edits, Antigravity CLI's
	// multi_replace_file_content.
	editListKeys = []string{"edits", "ReplacementChunks"}
	// contentKeys hold a whole file's new text: write, write_file,
	// Copilot CLI's create, Antigravity CLI's write_file and write_to_file.
	contentKeys = []string{"content", "Content", "file_text", "CodeContent"}
)

// fileChanges are the files the tool call e changes (Entry.Touched), one
// change each in the order its input names them: the files of its patches
// (a move under its new path) and the file of a file-changing tool. A
// file whose text the input does not hold (a deleted file, a notebook
// cell, an AST rewrite) counts no lines. withPatch renders the patches.
func fileChanges(e Entry, withPatch bool) []fileChange {
	if len(e.Touched) == 0 {
		return nil
	}
	var out []fileChange
	covered := map[string]bool{}
	if strings.Contains(e.Input, "*** ") {
		for _, s := range patchTexts(e.Input) {
			for _, c := range patchChanges(s, withPatch) {
				covered[c.Path], covered[c.from] = true, true
				out = append(out, c.fileChange)
			}
		}
	}
	if fileTools[strings.ToLower(e.ToolName)] {
		args := inputArgs(e.Input)
		if p := argsPath(args); p != "" && !covered[p] {
			covered[p] = true
			out = append(out, argsChange(p, args, withPatch))
		}
	}
	for _, p := range e.Touched {
		if !covered[p] {
			covered[p] = true
			out = append(out, fileChange{FileChange: wire.FileChange{Path: p}})
		}
	}
	return out
}

// counts are the wire form of changes.
func counts(changes []fileChange) []wire.FileChange {
	if len(changes) == 0 {
		return nil
	}
	out := make([]wire.FileChange, len(changes))
	for i, c := range changes {
		out[i] = c.FileChange
	}
	return out
}

// argsChange is the change of a file-changing tool's arguments to path:
// its replacements (replaceKeys, editListKeys), else its whole new text
// (contentKeys).
func argsChange(path string, args map[string]json.RawMessage, withPatch bool) fileChange {
	c := fileChange{FileChange: wire.FileChange{Path: path}}
	var hunks strings.Builder
	replaced := false
	replace := func(args map[string]json.RawMessage) {
		for _, k := range replaceKeys {
			old, okOld := jsonString(args[k[0]])
			repl, okNew := jsonString(args[k[1]])
			if !okOld && !okNew {
				continue
			}
			replaced = true
			o, n := []byte(withNewline(old)), []byte(withNewline(repl))
			a, r := linediff.Count(o, n)
			c.Added += a
			c.Removed += r
			if withPatch {
				hunks.WriteString(linediff.Hunks(o, n))
			}
			return
		}
	}
	replace(args)
	for _, k := range editListKeys {
		var list []map[string]json.RawMessage
		if json.Unmarshal(args[k], &list) == nil {
			for _, item := range list {
				replace(item)
			}
		}
	}
	if replaced {
		if withPatch && hunks.Len() > 0 {
			c.patch = "--- " + path + "\n+++ " + path + "\n" + hunks.String()
		}
		return c
	}
	for _, k := range contentKeys {
		if s, ok := jsonString(args[k]); ok {
			c.Added = lineCount(s)
			if withPatch {
				c.patch = linediff.Unified(path, nil, []byte(s))
			}
			break
		}
	}
	return c
}

// withNewline ends a non-empty text with a newline, so that a replaced
// fragment and its replacement compare as whole lines.
func withNewline(s string) string {
	if s != "" && !strings.HasSuffix(s, "\n") {
		return s + "\n"
	}
	return s
}

// lineCount is the number of lines of s, a last one without newline
// included.
func lineCount(s string) int {
	n := strings.Count(s, "\n")
	if s != "" && !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

// patchChange is one file of an apply_patch patch; from is the old path
// of a move.
type patchChange struct {
	fileChange
	from string
}

// Headers of an apply_patch patch's files (patchPath's first group).
const (
	patchAdd    = "Add File"
	patchUpdate = "Update File"
	patchDelete = "Delete File"
	patchMove   = "Move to"
)

// patchChanges reads the files of an apply_patch patch text (patchPath):
// the lines each adds and removes and, withPatch, the file as a unified
// diff. The patch says no line numbers, so each hunk's range counts from
// the hunk's first line.
func patchChanges(text string, withPatch bool) []patchChange {
	var out []patchChange
	var cur *patchChange
	var kind string // the current file's header
	// The current file's hunks, and the current hunk: its "@@" heading, its
	// lines and their counts on each side.
	var body, hunk strings.Builder
	var heading string
	oldN, newN := 0, 0
	line := func(l string, inOld, inNew bool) {
		if inOld {
			oldN++
		}
		if inNew {
			newN++
		}
		if withPatch {
			hunk.WriteString(l + "\n")
		}
	}
	flushHunk := func() {
		if withPatch && hunk.Len() > 0 {
			body.WriteString(linediff.HunkHeader(0, oldN, 0, newN))
			if heading != "" {
				body.WriteString(" " + heading)
			}
			body.WriteString("\n" + hunk.String())
		}
		hunk.Reset()
		heading, oldN, newN = "", 0, 0
	}
	flushFile := func() {
		if cur == nil {
			return
		}
		flushHunk()
		if withPatch {
			from, to := cur.from, cur.Path
			switch kind {
			case patchAdd:
				from = "/dev/null"
			case patchDelete:
				to = "/dev/null"
			}
			cur.patch = "--- " + from + "\n+++ " + to + "\n" + body.String()
		}
		out = append(out, *cur)
		cur = nil
		body.Reset()
	}
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSuffix(l, "\r")
		if m := patchPath.FindStringSubmatch(l); m != nil {
			path := strings.TrimSpace(m[2]) // as touchedPaths has it
			if m[1] == patchMove {
				if cur != nil {
					cur.Path = path
				}
				continue
			}
			flushFile()
			kind = m[1]
			cur = &patchChange{fileChange: fileChange{FileChange: wire.FileChange{Path: path}}, from: path}
			continue
		}
		if cur == nil {
			continue
		}
		switch {
		case strings.HasPrefix(l, "*** End Patch"):
			flushFile()
		case strings.HasPrefix(l, "*** "): // End of File
		case strings.HasPrefix(l, "@@"):
			flushHunk()
			heading = strings.TrimSpace(strings.TrimPrefix(l, "@@"))
		case strings.HasPrefix(l, "+"):
			cur.Added++
			line(l, false, true)
		case strings.HasPrefix(l, "-"):
			cur.Removed++
			line(l, true, false)
		case kind == patchUpdate:
			// Context; a blank line of it may have lost its space.
			line(" "+strings.TrimPrefix(l, " "), true, true)
		}
	}
	flushFile()
	return out
}
