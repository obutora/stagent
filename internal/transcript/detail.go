package transcript

import (
	"bytes"
	"os"
	"slices"
	"strings"

	"github.com/obutora/stagent/internal/wire"
)

// The limits of a Detail's texts (bytes, UTF-8); `stagent follow`'s detail
// frame carries no more.
const (
	maxDetailInput  = 64 << 10
	maxDetailOutput = 64 << 10
	maxDetailPatch  = 128 << 10
)

// Detail is one tool call as `stagent follow`'s detail op answers it.
type Detail struct {
	Found bool
	// Input is the call's whole input as recorded (JSON text, or a
	// free-form patch/code).
	Input string
	// Output is the call's output: its text, an image as imageRow; the
	// answer row of a question. "" when none is recorded (yet).
	Output string
	// Patch is the files a file-changing call changes as a unified diff
	// (fileChanges).
	Patch string
	// Truncated: Input, Output or Patch was cut to its limit
	// (maxDetailInput, maxDetailOutput, maxDetailPatch).
	Truncated bool
}

// ReadDetail finds the tool call callID and its output in harness's
// transcript at path, reading backwards from the end, and returns them
// (Found false when the transcript holds no such call). Records larger
// than maxLine are skipped, as pages skip them.
func ReadDetail(path, harness, callID string) (Detail, error) {
	if callID == "" {
		return Detail{}, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return Detail{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return Detail{}, err
	}
	// Records without the id hold neither the call nor its output, unless
	// the harness derives its ids.
	skip := !formats[harness].derivedCallIDs
	id := []byte(callID)
	sc := newReverseScanner(f, completeEnd(f, st.Size()))
	lk := &questionLookup{f: f, harness: harness}
	var outputs []Entry // newest first
	for {
		line, start, ok, err := sc.prev()
		if err != nil {
			return Detail{}, err
		}
		if !ok {
			return Detail{}, nil
		}
		if skip && !bytes.Contains(line, id) {
			continue
		}
		lk.start = start
		es := parseEntries(harness, line, lk.asked)
		var call *Entry
		for i := len(es) - 1; i >= 0; i-- {
			e := &es[i]
			switch {
			case e.Role == RoleTool && e.CallID == callID:
				call = e
			case e.Role == RoleToolOutput && e.CallID == callID,
				e.Ask != nil && e.Ask.Kind == wire.AskAnswer && e.Ask.ID == callID:
				outputs = append(outputs, *e)
			}
		}
		if call != nil {
			slices.Reverse(outputs)
			return detailOf(*call, outputs), nil
		}
	}
}

// detailOf is the Detail of call and its outputs (oldest first), each text
// cut to its limit.
func detailOf(call Entry, outputs []Entry) Detail {
	var out []string
	for _, o := range outputs {
		if s := withImageRows(o.Text, len(o.Images)); s != "" {
			out = append(out, s)
		}
	}
	var patch strings.Builder
	for _, c := range fileChanges(call, true) {
		patch.WriteString(c.patch)
	}
	d := Detail{Found: true}
	var cut [3]bool
	d.Input, cut[0] = cutText(call.Input, maxDetailInput)
	d.Output, cut[1] = cutText(strings.Join(out, "\n\n"), maxDetailOutput)
	d.Patch, cut[2] = cutPatch(patch.String(), maxDetailPatch)
	d.Truncated = cut[0] || cut[1] || cut[2]
	return d
}

// cutText cuts s to at most max bytes on a character boundary, the cut
// marked with "…" (clip).
func cutText(s string, max int) (string, bool) {
	return clip(s, max), len(s) > max
}

// cutPatch cuts a patch to at most max bytes after its last whole line, so
// that it stays a diff (on a character, for a line longer than max).
func cutPatch(s string, max int) (string, bool) {
	if len(s) <= max {
		return s, false
	}
	if i := strings.LastIndexByte(s[:max], '\n'); i >= 0 {
		return s[:i+1], true
	}
	return clip(s, max), true
}
