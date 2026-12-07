package progstatus

import (
	"bytes"
	"testing"

	"github.com/obutora/stagent/internal/detect"
	"github.com/obutora/stagent/internal/wire"
)

func runStatus(args ...string) (code int, out, errOut string) {
	var o, e bytes.Buffer
	code = run(args, &o, &e)
	return code, o.String(), e.String()
}

func TestStatusWritesTheReport(t *testing.T) {
	code, out, errOut := runStatus("--kind", "permission", "--app", "terraform", "blocked", "Apply?")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	// "Apply?" in standard base64 is QXBwbHk/.
	if want := "\x1b]7501;state=blocked:kind=permission:app=terraform:msg=QXBwbHk/\x1b\\"; out != want {
		t.Fatalf("wrote %q, want %q", out, want)
	}
}

// What it writes is what a terminal keeping the records reads back.
func TestStatusReportReadsBack(t *testing.T) {
	code, out, errOut := runStatus("--id", "build/test", "--progress", "40", "--title", "テスト", "working", "3 / 10 件")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	var got *wire.ProgramStatus
	d := detect.New(detect.Config{OnProgram: func(p *wire.ProgramStatus) { got = p }})
	defer d.Stop()
	d.Feed([]byte(out))
	if got == nil || len(got.Children) != 1 {
		t.Fatalf("records = %+v", got)
	}
	c := got.Children[0]
	if c.ID != "build/test" || c.State != "working" || c.Title != "テスト" || c.Msg != "3 / 10 件" || c.Progress == nil || *c.Progress != 40 {
		t.Fatalf("record = %+v", c)
	}
}

func TestStatusRefusesWhatTerminalsDiscard(t *testing.T) {
	cases := [][]string{
		{},
		{"paused"},
		{"working", "two\nlines"},
		{"--title", "a\tb", "working"},
		{"--app", "has space", "working"},
		{"--id", "a//b", "working"},
		{"--progress", "101", "working"},
		{"--kind", "telepathy", "blocked"},
		{"--kind", "permission", "working"},
		{"working", "a", "b"},
	}
	for _, args := range cases {
		code, out, errOut := runStatus(args...)
		if code != 2 || out != "" || errOut == "" {
			t.Errorf("%q: exit %d, wrote %q, error %q; want exit 2, nothing written, an error", args, code, out, errOut)
		}
	}
}
