package detect

import (
	"reflect"
	"testing"
	"time"
)

func newCommandDetector(t *testing.T) (*Detector, *fakeClock, *[]Command) {
	t.Helper()
	clk := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	var got []Command
	d := New(Config{Clock: clk, OnCommand: func(c Command) { got = append(got, c) }})
	t.Cleanup(d.Stop)
	return d, clk, &got
}

// OSC 133 C starts a shell command and D ends it with its exit code: the
// detector reports how long it ran.
func TestCommandEndReportsExitCodeAndDuration(t *testing.T) {
	d, clk, got := newCommandDetector(t)
	d.Feed([]byte("\x1b]133;A\x07$ \x1b]133;B\x07sleep 70; false\r\n\x1b]133;C\x07"))
	clk.Advance(70 * time.Second)
	// Split inside the sequence: the parser keeps its state across chunks.
	d.Feed([]byte("\x1b]133;D;"))
	d.Feed([]byte("1\x1b\\\x1b]133;A\x07$ "))
	want := []Command{{Exit: 1, HasExit: true, Duration: 70 * time.Second}}
	if !reflect.DeepEqual(*got, want) {
		t.Fatalf("commands = %+v, want %+v", *got, want)
	}
}

func TestCommandEndWithoutAStartReportsNothing(t *testing.T) {
	d, clk, got := newCommandDetector(t)
	// The first prompt of a shell: D for no command.
	d.Feed([]byte("\x1b]133;D;0\x07\x1b]133;A\x07$ "))
	// A prompt that comes without a D drops the command it ended.
	d.Feed([]byte("\x1b]133;C\x07"))
	clk.Advance(time.Minute)
	d.Feed([]byte("\x1b]133;A\x07$ \x1b]133;D;0\x07"))
	if len(*got) != 0 {
		t.Fatalf("commands = %+v, want none", *got)
	}
}

func TestCommandEndWithoutACodeHasNoExit(t *testing.T) {
	d, clk, got := newCommandDetector(t)
	for _, end := range []string{"\x1b]133;D\x07", "\x1b]133;D;x\x07", "\x1b]133;D;0;aid=7\x07"} {
		d.Feed([]byte("\x1b]133;C;cmdline=ls\x07"))
		clk.Advance(2 * time.Second)
		d.Feed([]byte(end))
	}
	want := []Command{
		{Duration: 2 * time.Second},
		{Duration: 2 * time.Second},
		{Exit: 0, HasExit: true, Duration: 2 * time.Second},
	}
	if !reflect.DeepEqual(*got, want) {
		t.Fatalf("commands = %+v, want %+v", *got, want)
	}
}

func TestCommandEndsWithTheProcessUnreported(t *testing.T) {
	d, clk, got := newCommandDetector(t)
	d.Feed([]byte("\x1b]133;C\x07"))
	clk.Advance(time.Minute)
	d.Exited()
	d.Feed([]byte("\x1b]133;D;0\x07"))
	if len(*got) != 0 {
		t.Fatalf("commands = %+v, want none", *got)
	}
}
