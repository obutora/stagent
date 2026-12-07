package detect

import (
	"encoding/base64"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/wire"
)

// programRecorder keeps what a detector reported about program status.
type programRecorder struct {
	states  []string
	status  *wire.ProgramStatus
	calls   int
	replies []string
}

func newProgramDetector(t *testing.T) (*Detector, *fakeClock, *programRecorder) {
	t.Helper()
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	r := &programRecorder{}
	d := New(Config{
		IdleAfter: 3 * time.Second,
		Clock:     clk,
		OnState:   func(state, source string) { r.states = append(r.states, state+"/"+source) },
		OnProgram: func(p *wire.ProgramStatus) { r.status, r.calls = p, r.calls+1 },
		Reply:     func(b []byte) { r.replies = append(r.replies, string(b)) },
	})
	t.Cleanup(d.Stop)
	return d, clk, r
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func osc7501(body string) string { return "\x1b]7501;" + body + "\x1b\\" }

func TestProgramStatesMapToSessionStates(t *testing.T) {
	cases := []struct {
		report string
		want   string
	}{
		{"state=blocked:kind=permission", "needs_approval/program"},
		{"state=blocked:kind=auth", "needs_approval/program"},
		{"state=blocked:kind=question", "waiting_input/program"},
		{"state=blocked", "waiting_input/program"},
		{"state=blocked:kind=telepathy", "waiting_input/program"},
		{"state=working", "working/program"},
		{"state=idle", "idle/program"},
		{"state=done", "idle/program"},
		{"state=error", "idle/program"},
	}
	for _, tc := range cases {
		t.Run(tc.report, func(t *testing.T) {
			d, _, _ := newProgramDetector(t)
			d.Feed([]byte(osc7501(tc.report)))
			if st, src := d.State(); st+"/"+src != tc.want {
				t.Fatalf("state = %s/%s, want %s", st, src, tc.want)
			}
		})
	}
}

// The program's word beats output activity and silence; once its records
// are cleared, output activity decides again.
func TestProgramStateBeatsActivityUntilCleared(t *testing.T) {
	d, clk, r := newProgramDetector(t)
	d.Feed([]byte(osc7501("state=blocked:kind=permission:app=terraform")))
	d.Feed([]byte("redraw"))
	clk.Advance(10 * time.Second)
	if st, src := d.State(); st != wire.StateNeedsApproval || src != wire.SourceProgram {
		t.Fatalf("state = %s/%s after output and silence, want needs_approval/program", st, src)
	}
	d.Feed([]byte(osc7501("state=clear")))
	if st, src := d.State(); st != wire.StateIdle || src != wire.SourceActivity {
		t.Fatalf("state = %s/%s after clear, want idle/activity", st, src)
	}
	if !r.status.Empty() {
		t.Fatalf("records after clear: %+v", r.status)
	}
	want := []string{"needs_approval/program", "idle/activity"}
	if !reflect.DeepEqual(r.states, want) {
		t.Fatalf("states = %v, want %v", r.states, want)
	}
}

func TestProgramRecordKeepsTheReportedKeys(t *testing.T) {
	d, clk, r := newProgramDetector(t)
	d.Feed([]byte(osc7501("state=working:app=deploy:msg=" + b64("Deploying v2.4.1"))))
	d.Feed([]byte(osc7501("state=working:id=us-east:title=" + b64("US East") + ":progress=40:msg=UHVzaGluZyBpbWFnZQ")))
	start := clk.Now().UnixMilli()
	clk.Advance(time.Second)
	// Same state again: the record keeps the time it entered it.
	d.Feed([]byte(osc7501("state=working:id=us-east:title=" + b64("US East") + ":progress=60")))
	clk.Advance(time.Second)
	d.Feed([]byte(osc7501("state=blocked:kind=permission:id=eu-west:progress=10:msg=" + b64("Approve deploy to eu-west?"))))
	later := clk.Now().UnixMilli()

	want := &wire.ProgramStatus{
		Root: &wire.StatusRecord{State: "working", App: "deploy", Msg: "Deploying v2.4.1", Since: start},
		Children: []wire.StatusRecord{
			{ID: "eu-west", State: "blocked", Kind: "permission", App: "deploy", Msg: "Approve deploy to eu-west?", Progress: new(10), Since: later},
			{ID: "us-east", State: "working", App: "deploy", Title: "US East", Progress: new(60), Since: start},
		},
	}
	if !reflect.DeepEqual(r.status, want) {
		t.Fatalf("status = %s\nwant %s", dump(r.status), dump(want))
	}
	// A blocked child makes the session need the user while the root works.
	if st, src := d.State(); st != wire.StateNeedsApproval || src != wire.SourceProgram {
		t.Fatalf("state = %s/%s, want needs_approval/program", st, src)
	}
}

// Keys that do not go with the state are dropped; a report replaces its
// record completely.
func TestProgramReportReplacesItsRecord(t *testing.T) {
	d, _, r := newProgramDetector(t)
	d.Feed([]byte(osc7501("state=blocked:kind=question:progress=50:app=brew:msg=" + b64("Password?"))))
	d.Feed([]byte(osc7501("state=done:kind=question:progress=100")))
	want := &wire.ProgramStatus{Root: &wire.StatusRecord{State: "done", Since: r.status.Root.Since}}
	if !reflect.DeepEqual(r.status, want) {
		t.Fatalf("status = %s, want %s", dump(r.status), dump(want))
	}
}

func TestProgramReportsOverLimitsOrWithControlCharactersAreDiscarded(t *testing.T) {
	cases := []struct {
		name string
		seq  string
	}{
		{"sequence over 4096 bytes", osc7501("state=working:x=" + strings.Repeat("a", 4096))},
		{"newline in msg", osc7501("state=working:msg=" + b64("line one\nline two"))},
		{"tab in title", osc7501("state=working:title=" + b64("a\tb"))},
		{"C1 control in msg", osc7501("state=working:msg=" + b64("a\u0085b"))},
		{"DEL in msg", osc7501("state=working:msg=" + b64("a\x7fb"))},
		{"msg over 2048 bytes decoded", osc7501("state=working:msg=" + b64(strings.Repeat("x", 2049)))},
		{"title over 192 bytes decoded", osc7501("state=working:title=" + b64(strings.Repeat("x", 193)))},
		{"msg not base64 alphabet but in value set", osc7501("state=working:msg=a")},
		{"invalid id", osc7501("state=working:id=a//b")},
		{"id segment too long", osc7501("state=working:id=" + strings.Repeat("a", 33))},
		{"id too deep", osc7501("state=working:id=a/b/c/d/e/f/g/h/i")},
		{"key too long", osc7501("state=working:abcdefghijklmnopq=1")},
		{"unknown state", osc7501("state=paused")},
		{"no state", osc7501("app=brew")},
		{"BEL-terminated too", "\x1b]7501;state=working:msg=" + b64("a\x1bb") + "\x07"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, _, r := newProgramDetector(t)
			d.Feed([]byte(osc7501("state=idle:app=keep")))
			before := dump(r.status)
			d.Feed([]byte(tc.seq))
			if got := dump(r.status); got != before {
				t.Fatalf("records changed to %s, want %s", got, before)
			}
			if st, _ := d.State(); st != wire.StateIdle {
				t.Fatalf("state = %s, want idle", st)
			}
		})
	}
}

// A malformed pair is skipped; the rest of the report still applies.
func TestProgramMalformedPairIsSkipped(t *testing.T) {
	d, _, r := newProgramDetector(t)
	d.Feed([]byte(osc7501("noequals: Key=x : app=bad;app : state = working :app=make:app=cargo:progress=101")))
	want := &wire.ProgramStatus{Root: &wire.StatusRecord{State: "working", App: "cargo", Since: r.status.Root.Since}}
	if !reflect.DeepEqual(r.status, want) {
		t.Fatalf("status = %s, want %s", dump(r.status), dump(want))
	}
}

// Invisible formatting characters (text direction overrides) are taken
// out of text shown outside the terminal.
func TestProgramTextLosesInvisibleFormatting(t *testing.T) {
	d, _, r := newProgramDetector(t)
	d.Feed([]byte(osc7501("state=working:msg=" + b64("abc\u202edef\u200b"))))
	if got := r.status.Root.Msg; got != "abcdef" {
		t.Fatalf("msg = %q, want %q", got, "abcdef")
	}
}

func TestProgramRecordsAtPromptAndExit(t *testing.T) {
	setup := func(t *testing.T) (*Detector, *programRecorder) {
		d, _, r := newProgramDetector(t)
		for _, rep := range []string{
			"state=working",
			"state=blocked:id=b",
			"state=done:id=d",
			"state=error:id=e",
			"state=idle:id=i",
		} {
			d.Feed([]byte(osc7501(rep)))
		}
		return d, r
	}
	ids := func(p *wire.ProgramStatus) []string {
		var out []string
		if p.Root != nil {
			out = append(out, "(root)")
		}
		for _, c := range p.Children {
			out = append(out, c.ID)
		}
		return out
	}

	t.Run("prompt", func(t *testing.T) {
		d, r := setup(t)
		d.Feed([]byte("\x1b]133;A\x07$ "))
		if got, want := ids(r.status), []string{"e", "d"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("records after the prompt = %v, want %v", got, want)
		}
		if st, src := d.State(); st != wire.StateIdle || src != wire.SourceProgram {
			t.Fatalf("state = %s/%s, want idle/program", st, src)
		}
	})
	t.Run("exit", func(t *testing.T) {
		d, r := setup(t)
		d.Exited()
		if got, want := ids(r.status), []string{"e", "d"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("records after the exit = %v, want %v", got, want)
		}
		if st, _ := d.State(); st != wire.StateExited {
			t.Fatalf("state = %s, want exited", st)
		}
	})
	t.Run("seen", func(t *testing.T) {
		d, r := setup(t)
		d.Seen()
		if got, want := ids(r.status), []string{"(root)", "b", "i"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("records after a keystroke = %v, want %v", got, want)
		}
	})
}

func TestProgramClearRemovesTheRecordAndItsChildren(t *testing.T) {
	d, _, r := newProgramDetector(t)
	for _, rep := range []string{"state=working", "state=working:id=build", "state=working:id=build/test", "state=working:id=builder"} {
		d.Feed([]byte(osc7501(rep)))
	}
	d.Feed([]byte(osc7501("state=clear:id=build")))
	if r.status.Root == nil || len(r.status.Children) != 1 || r.status.Children[0].ID != "builder" {
		t.Fatalf("status after clearing build = %s, want the root and builder", dump(r.status))
	}
	d.Feed([]byte("\x1bc")) // full reset
	if !r.status.Empty() {
		t.Fatalf("records after a full reset: %s", dump(r.status))
	}
}

// Past 256 records the least recently updated one goes.
func TestProgramRecordsAreCapped(t *testing.T) {
	d, _, _ := newProgramDetector(t)
	for i := range 256 {
		d.Feed([]byte(osc7501(fmt.Sprintf("state=working:id=r%d", i))))
	}
	d.Feed([]byte(osc7501("state=blocked:kind=permission:id=r0"))) // r0 updated: r1 is the oldest now
	d.Feed([]byte(osc7501("state=working:id=new")))
	got := d.programIDs()
	if len(got) != 256 {
		t.Fatalf("%d records, want 256", len(got))
	}
	if got["r1"] || !got["r0"] || !got["new"] {
		t.Fatalf("r0 kept %v, r1 kept %v, new kept %v; want r1 evicted", got["r0"], got["r1"], got["new"])
	}
}

// The session shows the children that need the user first.
func TestProgramChildrenShownAreBounded(t *testing.T) {
	d, _, r := newProgramDetector(t)
	for i := range 32 + 5 {
		d.Feed([]byte(osc7501(fmt.Sprintf("state=working:id=w%02d", i))))
	}
	d.Feed([]byte(osc7501("state=blocked:kind=question:id=zz")))
	if n := len(r.status.Children); n != 32 {
		t.Fatalf("%d children shown, want 32", n)
	}
	if r.status.Children[0].ID != "zz" {
		t.Fatalf("first child shown = %s, want the blocked zz", r.status.Children[0].ID)
	}
}

func TestProgramFeatureQueryIsAnswered(t *testing.T) {
	d, _, r := newProgramDetector(t)
	d.Feed([]byte("\x1b]7501;?\x07"))
	want := []string{"\x1b]7501;?:states=idle,working,done,blocked,error:kinds=permission,question,auth\x1b\\"}
	if !reflect.DeepEqual(r.replies, want) {
		t.Fatalf("replies = %q, want %q", r.replies, want)
	}
	if r.calls != 0 {
		t.Fatalf("a query changed the records")
	}
}

// OSC 9;4 progress fills the root record until the program reports with
// OSC 7501; it shows progress but leaves the state to the other sources.
func TestConEmuProgressMapsToTheRootUntilAReport(t *testing.T) {
	d, _, r := newProgramDetector(t)
	d.Feed([]byte("\x1b]9;4;1;30\x07"))
	if r.status.Root == nil || r.status.Root.State != "working" || !reflect.DeepEqual(r.status.Root.Progress, new(30)) {
		t.Fatalf("root after 9;4;1;30 = %s, want working 30%%", dump(r.status))
	}
	if _, src := d.State(); src == wire.SourceProgram {
		t.Fatalf("OSC 9;4 set the state from the program")
	}
	// An error from 9;4 is no error record: that would notify.
	d.Feed([]byte("\x1b]9;4;2\x07"))
	if r.status.Root == nil || r.status.Root.State != "working" || r.status.Root.Progress != nil {
		t.Fatalf("root after 9;4;2 = %s, want working without progress", dump(r.status))
	}
	d.Feed([]byte("\x1b]9;4;3\x07"))
	if r.status.Root.Progress != nil {
		t.Fatalf("indeterminate progress = %v, want none", *r.status.Root.Progress)
	}
	d.Feed([]byte("\x1b]9;4;0\x07"))
	if !r.status.Empty() {
		t.Fatalf("records after 9;4;0: %s", dump(r.status))
	}

	d.Feed([]byte(osc7501("state=working:id=job")))
	d.Feed([]byte("\x1b]9;4;1;80\x07"))
	if r.status.Root != nil {
		t.Fatalf("OSC 9;4 mapped after an OSC 7501 report: %s", dump(r.status))
	}
	d.Feed([]byte("\x1bc\x1b]9;4;1;5\x07")) // a full reset maps it again
	if r.status.Root == nil {
		t.Fatalf("OSC 9;4 not mapped after a full reset")
	}
}

func dump(p *wire.ProgramStatus) string {
	if p == nil {
		return "<nil>"
	}
	var b strings.Builder
	if p.Root != nil {
		fmt.Fprintf(&b, "root=%+v", *p.Root)
		if p.Root.Progress != nil {
			fmt.Fprintf(&b, "(%d%%)", *p.Root.Progress)
		}
	}
	for _, c := range p.Children {
		fmt.Fprintf(&b, " child=%+v", c)
		if c.Progress != nil {
			fmt.Fprintf(&b, "(%d%%)", *c.Progress)
		}
	}
	return b.String()
}

// programIDs is every record the detector holds, shown or not.
func (d *Detector) programIDs() map[string]bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := map[string]bool{}
	for id := range d.prog.m {
		out[id] = true
	}
	return out
}
