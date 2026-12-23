package follow

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/draft"
)

func assistantRecord(text string) string {
	b, _ := json.Marshal(text)
	return `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":` + string(b) + `}]},"timestamp":"2026-09-30T00:00:01Z"}` + "\n"
}

// draftFixture follows a claude whose transcript is at path; write puts the
// reply being written in place, and got runs a look at it and tells the
// frames that came.
func draftFixture(t *testing.T, prompts ...string) (x *fixture, path, file string, write func(id, text string, final bool), got func() string) {
	x = newFixture(t, sshTree())
	x.f.drafts = t.TempDir()
	p, path := x.claude(102, 101, prompts...)
	p.fg()
	file = draft.Path(x.f.drafts, "claude", path)
	write = func(id, text string, final bool) {
		t.Helper()
		if err := draft.Write(file, draft.Draft{ID: id, Text: text, Final: final}); err != nil {
			t.Fatal(err)
		}
	}
	got = func() string {
		t.Helper()
		x.do(x.f.lookDraft())
		x.do(x.f.tail())
		return describeFrames(x.t, x)
	}
	return
}

func describeFrames(t *testing.T, x *fixture) string {
	t.Helper()
	var out []string
	for line := range strings.Lines(x.out.String()) {
		var f struct {
			T, Key, Text string
			Reset        bool
			Messages     []struct{ Text string }
		}
		if err := json.Unmarshal([]byte(line), &f); err != nil {
			t.Fatal(err)
		}
		switch f.T {
		case "draft":
			op := "+"
			if f.Reset {
				op = "="
			}
			out = append(out, op+f.Text)
		case "messages":
			for _, m := range f.Messages {
				out = append(out, "row:"+m.Text)
			}
		}
	}
	x.out.Reset()
	return strings.Join(out, "|")
}

func expect(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Fatalf("frames %q, want %q", got, want)
	}
}

// The reply being written is sent as it grows, only what was added, and
// goes with the record that holds it, however the two are timed.
func TestFollowSendsTheDraft(t *testing.T) {
	x, path, _, write, got := draftFixture(t, "hi")
	x.do(x.f.scan())
	expect(t, describeFrames(t, x), "row:hi")

	write("m1", "One\n", false)
	expect(t, got(), "=One")
	expect(t, got(), "")
	write("m1", "One\ntwo 日本\n", false)
	expect(t, got(), "+\ntwo 日本")
	// The record overtakes the last batch.
	appendTo(t, path, assistantRecord("One\ntwo 日本\nthree"))
	expect(t, got(), "row:One\ntwo 日本\nthree")
	write("m1", "One\ntwo 日本\nthree", true)
	expect(t, got(), "")
	// The user's row (an answer, a queued prompt) does not bring it back.
	appendTo(t, path, userRecord("answer"))
	expect(t, got(), "row:answer")

	// The next message; another text of the same message goes on after the
	// first one's record.
	write("m2", "Look", false)
	expect(t, got(), "=Look")
	write("m2", "Look here.\n\nAnd", false)
	appendTo(t, path, assistantRecord("Look here."))
	expect(t, got(), "row:Look here.|=And")

	// A row that is not the draft's: the app dropped the draft with the
	// frame and gets it again.
	appendTo(t, path, userRecord("u2"))
	write("m3", "Third", false)
	expect(t, got(), "row:u2|=Third")
	// The hook removed it (another prompt).
	os.Remove(draft.Path(x.f.drafts, "claude", path))
	expect(t, got(), "=")
}

// A follower that starts amid a reply shows it at once; one whose record
// is there already, one cut short long ago and a complete one whose record
// never came are not shown.
func TestFollowDraftAtTheStart(t *testing.T) {
	long := strings.Repeat("あ", 20<<10)
	for _, c := range []struct {
		name, record, text string
		final              bool
		age                time.Duration
		want               string
	}{
		{"writing", "", "Now", false, 0, "=Now"},
		{"recorded", "Done.", "Done.", true, 0, ""},
		{"clipped record", long, long, true, 0, ""},
		{"stalled", "", "Now", false, 61 * time.Second, ""},
		{"complete", "", "Now", true, 11 * time.Second, ""},
	} {
		x, path, file, write, _ := draftFixture(t, "hi")
		if c.record != "" {
			appendTo(t, path, assistantRecord(c.record))
		}
		write("m1", c.text, c.final)
		at := time.Now().Add(-c.age)
		if err := os.Chtimes(file, at, at); err != nil {
			t.Fatal(err)
		}
		x.do(x.f.scan())
		var drafts []string
		for _, p := range strings.Split(describeFrames(t, x), "|") {
			if p != "" && !strings.HasPrefix(p, "row:") {
				drafts = append(drafts, p)
			}
		}
		if s := strings.Join(drafts, "|"); s != c.want {
			t.Errorf("%s: %s", c.name, fmt.Sprintf("%.80q, want %q", s, c.want))
		}
	}
}
