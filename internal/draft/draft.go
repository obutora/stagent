// Package draft keeps the reply an agent is writing (書きかけの返事): the
// text its harness has streamed so far, which the transcript gets only once
// the message is complete. A harness's hook (`stagent hook`, MessageDisplay)
// or stagent's extension in it writes one small file per conversation,
// replaced as the text grows; `stagent follow` reads it (PROTOCOL.md "The
// reply being written").
package draft

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/obutora/stagent/internal/fsutil"
)

// maxAge is when a file nobody removed (its agent was killed) is swept.
const maxAge = 24 * time.Hour

// Draft is the content of a conversation's file. The extensions write it
// too (install/extension.go).
type Draft struct {
	// ID tells a message from the next one; opaque.
	ID string `json:"id"`
	// Text is the whole text so far.
	Text string `json:"text"`
	// Final: the message is complete; its transcript record follows.
	Final bool `json:"final,omitempty"`
}

// Path is the file of the conversation harness h records in transcript:
// <dir>/<h>/<the transcript's file name>. The name alone, which holds the
// conversation's id for every harness that streams, so the writer and the
// reader agree however each spells the directories above it.
func Path(dir, h, transcript string) string {
	return filepath.Join(dir, h, filepath.Base(transcript))
}

// Read returns the draft at path.
func Read(path string) (Draft, error) {
	var d Draft
	b, err := os.ReadFile(path)
	if err != nil {
		return d, err
	}
	return d, json.Unmarshal(b, &d)
}

// Write replaces the draft at path.
func Write(path string, d Draft) error {
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, b)
}

// Remove deletes the draft at path and the files beside it left behind
// longer than maxAge.
func Remove(path string, now time.Time) {
	os.Remove(path)
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > maxAge {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}
