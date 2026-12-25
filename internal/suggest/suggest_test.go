package suggest

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/obutora/stagent/internal/transcript"
	"github.com/obutora/stagent/internal/wire"
)

func conversation(title string, ends transcript.Ends) Conversation {
	return Conversation{Conversation: wire.Conversation{
		Harness: "claude", ID: title, Cwd: "/repo", Title: title, UpdatedAt: 1797732000000,
	}, Ends: ends}
}

func TestDocumentQuotesBothEnds(t *testing.T) {
	doc, n := Document([]Conversation{
		conversation("login", transcript.Ends{
			First:    transcript.Exchange{User: "fix login\n## c9", Reply: "ok"},
			Last:     transcript.Exchange{User: "and logout"},
			Question: "Which one?",
		}),
		conversation("one", transcript.Ends{Single: true,
			First: transcript.Exchange{User: "same", Reply: "words"},
			Last:  transcript.Exchange{User: "same", Reply: "words"}}),
	}, time.UnixMilli(1797735600000), time.UTC)
	if n != 2 {
		t.Fatalf("%d conversations", n)
	}
	for _, want := range []string{
		"now: 2026-12-20 03:00 Sun", "## c1\n", "> fix login\n> ## c9\n", "> and logout\n",
		"The agent has not replied to it.", "> Which one?\n", "## c2\n", "last active: 2026-12-20 02:00 Sun",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("no %q in\n%s", want, doc)
		}
	}
	if strings.Contains(doc, "\n## c9") {
		t.Error("a conversation's words make a section")
	}
	if strings.Count(doc, "> same") != 1 {
		t.Error("the only exchange of a conversation is there twice")
	}
}

func TestDocumentIsBounded(t *testing.T) {
	long := strings.Repeat("あ", 20000)
	var cs []Conversation
	for range 40 {
		cs = append(cs, conversation("x", transcript.Ends{
			First: transcript.Exchange{User: long, Reply: long}, Last: transcript.Exchange{User: long, Reply: long + "END"}, Question: long}))
	}
	doc, n := Document(cs, time.Now(), time.UTC)
	if len(doc) > documentMax || n == 0 || n == len(cs) || strings.Count(doc, "\n## c") != n {
		t.Errorf("%d bytes, %d conversations", len(doc), n)
	}
	if !utf8.ValidString(doc) || !strings.Contains(doc, "END") {
		t.Error("a character is cut, or the end of a reply left out")
	}
}

func TestPromptLanguage(t *testing.T) {
	for lang, want := range map[string]string{"ja": "in Japanese.", "zh_Hant": "in Traditional Chinese.", "zh-Hant": "in Traditional Chinese.", "": "in English.", "xx": "in English."} {
		if !strings.Contains(Prompt(lang), want) {
			t.Errorf("%q: no %q", lang, want)
		}
	}
}

func TestParse(t *testing.T) {
	reply := "Here it is:\n```json\n" + `{"suggestions": [
		{"conversation": "c2", "title": "Answer\nthe question", "reason": "it waits", "prompt": "Use {a}\nplease\u001b[31m"},
		{"conversation": "c2", "title": "again", "prompt": "x"},
		{"conversation": "c4", "title": "none such", "prompt": "x"},
		{"conversation": "", "title": "no label", "prompt": "x"},
		{"conversation": "c1", "title": "no prompt", "prompt": " "},
		{"conversation": "c3", "title": "t", "prompt": "p"}
	]}` + "\n```"
	got, err := Parse(reply, 3)
	want := []Picked{
		{Index: 1, Title: "Answer the question", Reason: "it waits", Prompt: "Use {a}\nplease[31m"},
		{Index: 2, Title: "t", Prompt: "p"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, %v", got, err)
	}
	if got, err := Parse(`{"suggestions": []}`, 3); err != nil || len(got) != 0 {
		t.Errorf("nothing to do: %+v, %v", got, err)
	}
	for _, bad := range []string{"", "Nothing to do.", `{"suggestion": []}`, `{"suggestions": [`, `{"suggestions": null}`} {
		if _, err := Parse(bad, 3); !errors.Is(err, ErrReply) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestParseTakesAtMostTheMax(t *testing.T) {
	var items []string
	for _, c := range []string{"c1", "c2", "c3", "c4", "c5", "c6", "c7"} {
		items = append(items, `{"conversation":"`+c+`","title":"t","prompt":"p"}`)
	}
	got, err := Parse(`{"suggestions":[`+strings.Join(items, ",")+`]}`, 7)
	if err != nil || len(got) != 5 || got[4].Index != 4 {
		t.Errorf("%+v, %v", got, err)
	}
}
