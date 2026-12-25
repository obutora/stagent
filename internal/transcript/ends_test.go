package transcript

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obutora/stagent/internal/wire"
)

// claudeLines writes a Claude Code transcript of records and returns its
// path.
func claudeLines(t *testing.T, records ...any) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "c.jsonl")
	var b []byte
	for _, r := range records {
		l, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		b = append(append(b, l...), '\n')
	}
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

type rec = map[string]any

func userRec(at, text string) rec {
	return rec{"type": "user", "timestamp": at, "message": rec{"content": text}}
}

func replyRec(text string) rec {
	return rec{"type": "assistant", "message": rec{"content": []rec{{"type": "text", "text": text}}}}
}

func toolRec(name string, input any) rec {
	return rec{"type": "assistant", "message": rec{"content": []rec{{"type": "tool_use", "id": "t1", "name": name, "input": input}}}}
}

func readEnds(t *testing.T, path string) Ends {
	t.Helper()
	ends, ok, err := ReadEnds(path, wire.HarnessClaude)
	if err != nil || !ok {
		t.Fatalf("ReadEnds: %v, %v", ok, err)
	}
	return ends
}

func TestReadEndsTakesTheFirstAndTheLastExchange(t *testing.T) {
	p := claudeLines(t,
		userRec("2026-12-20T00:00:00Z", "/model opus"),
		userRec("2026-12-20T00:00:01Z", "fix the login"),
		replyRec("looking"), toolRec("Read", rec{"file_path": "/a"}), replyRec("fixed the login"),
		userRec("2026-12-20T01:00:00Z", "middle"), replyRec("middle reply"),
		userRec("2026-12-20T02:00:00Z", "now the logout"),
		replyRec("starting"), toolRec("Bash", rec{"command": "make"}), replyRec("logout is half done"),
	)
	ends := readEnds(t, p)
	if ends.First != (Exchange{"/model opus\n\nfix the login", "fixed the login"}) {
		t.Errorf("first %+v", ends.First)
	}
	if ends.Last != (Exchange{"now the logout", "logout is half done"}) || ends.Single || ends.Question != "" {
		t.Errorf("last %+v single %v question %q", ends.Last, ends.Single, ends.Question)
	}
}

// A command the harness took itself is in no exchange and is no message of
// the user; one the agent worked on is.
func TestReadEndsCommands(t *testing.T) {
	command := func(at, name string) rec {
		return userRec(at, "<command-name>"+name+"</command-name>\n<command-args></command-args>")
	}
	talk := []any{
		command("2026-12-20T00:00:00Z", "/model"),
		userRec("2026-12-20T00:00:01Z", "fix it"), replyRec("fixed"),
		userRec("2026-12-20T00:00:02Z", "and the test"), replyRec("which one?"),
	}
	before := readEnds(t, claudeLines(t, talk...))
	if before.First != (Exchange{"fix it", "fixed"}) {
		t.Errorf("first %+v", before.First)
	}
	left := append(talk, command("2026-12-20T00:00:03Z", "/exit"))
	if ends := readEnds(t, claudeLines(t, left...)); ends != before {
		t.Errorf("after /exit %+v, want %+v", ends, before)
	}
	asked := append(talk, command("2026-12-20T00:00:03Z", "/review"), replyRec("looks good"))
	if ends := readEnds(t, claudeLines(t, asked...)); ends.Last != (Exchange{"/review", "looks good"}) || ends.LastUserKey == before.LastUserKey {
		t.Errorf("after /review %+v", ends)
	}
	if _, ok, _ := ReadEnds(claudeLines(t, command("2026-12-20T00:00:00Z", "/exit")), wire.HarnessClaude); ok {
		t.Error("a conversation of a command alone has an exchange")
	}
}

func TestReadEndsOfOneExchange(t *testing.T) {
	ends := readEnds(t, claudeLines(t, userRec("2026-12-20T00:00:00Z", "hi"), replyRec("hello")))
	if !ends.Single || ends.First != (Exchange{"hi", "hello"}) || ends.Last != ends.First {
		t.Errorf("%+v", ends)
	}
}

func TestReadEndsWithoutALastReply(t *testing.T) {
	ends := readEnds(t, claudeLines(t,
		userRec("2026-12-20T00:00:00Z", "a"), replyRec("b"),
		userRec("2026-12-20T00:01:00Z", "c"), toolRec("Bash", rec{"command": "make"})))
	if ends.Last != (Exchange{User: "c"}) || ends.First != (Exchange{"a", "b"}) {
		t.Errorf("%+v", ends)
	}
}

func TestReadEndsQuestion(t *testing.T) {
	ask := toolRec("AskUserQuestion", rec{"questions": []rec{{"question": "Which DB?", "options": []rec{{"label": "a"}}}}})
	open := []any{userRec("2026-12-20T00:00:00Z", "pick"), replyRec("one question"), ask}
	if ends := readEnds(t, claudeLines(t, open...)); ends.Question != "Which DB?" || ends.Last.Reply != "one question" {
		t.Errorf("open question: %+v", ends)
	}
	if ends := readEnds(t, claudeLines(t, append(open, replyRec("I chose a"))...)); ends.Question != "" {
		t.Errorf("a question the agent went on from still waits: %+v", ends)
	}
}

// The key changes when the user writes again, with the same words too, and
// not when the harness adds records of its own.
func TestReadEndsLastUserKey(t *testing.T) {
	base := []any{userRec("2026-12-20T00:00:00Z", "continue"), replyRec("ok")}
	first := readEnds(t, claudeLines(t, base...)).LastUserKey
	if got := readEnds(t, claudeLines(t, append(base, rec{"type": "ai-title", "aiTitle": "x"})...)).LastUserKey; got != first {
		t.Error("a title record changed the key")
	}
	if got := readEnds(t, claudeLines(t, append(base, userRec("2026-12-20T00:05:00Z", "continue"))...)).LastUserKey; got == first {
		t.Error("the same words sent again kept the key")
	}
}

// A pasted image makes a record far longer than one read.
func TestReadEndsWithALongRecord(t *testing.T) {
	img := rec{"type": "user", "timestamp": "2026-12-20T00:00:00Z", "message": rec{"content": []rec{
		{"type": "text", "text": "see this"},
		{"type": "image", "source": rec{"type": "base64", "media_type": "image/png", "data": strings.Repeat("A", 1<<20)}},
	}}}
	ends := readEnds(t, claudeLines(t, img, replyRec("seen")))
	if ends.First != (Exchange{"see this\n\n[image]", "seen"}) {
		t.Errorf("first %+v", ends.First)
	}
}

func TestReadEndsWithoutAUser(t *testing.T) {
	if _, ok, err := ReadEnds(claudeLines(t, replyRec("hello")), wire.HarnessClaude); ok || err != nil {
		t.Errorf("ok %v, err %v", ok, err)
	}
}

// Both ends of every harness's fixture are the first and the last thing the
// user wrote there.
func TestReadEndsOfEveryHarness(t *testing.T) {
	for h, want := range fixtureWant {
		ends, ok, err := ReadEnds(fixture(h), h)
		if err != nil || !ok {
			t.Errorf("%s: %v, %v", h, ok, err)
			continue
		}
		var users []string
		for _, m := range want {
			if m.role == RoleUser && m.text != "/model" {
				users = append(users, m.text)
			}
		}
		if first := users[0]; !strings.HasPrefix(ends.First.User, first) {
			t.Errorf("%s: first %q, want %q", h, ends.First.User, first)
		}
		if last := users[len(users)-1]; !strings.HasSuffix(ends.Last.User, last) {
			t.Errorf("%s: last %q, want %q", h, ends.Last.User, last)
		}
	}
}
