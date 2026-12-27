package screen

import (
	"bytes"
	"reflect"
	"testing"
)

// mk is a mark as the tests expect it, base left out.
func mk(row, col int, kind byte, exit string) promptMark {
	return promptMark{row: row, col: col, kind: kind, exit: exit}
}

func marksOf(s *Screen) []promptMark {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]promptMark, len(s.marks))
	for i, m := range s.marks {
		m.base = 0
		out[i] = m
	}
	return out
}

const (
	markA = "\x1b]133;A\x07"
	markB = "\x1b]133;B\x07"
	markC = "\x1b]133;C\x07"
)

// The screen remembers where each OSC 133 mark was written, with the exit
// code of D, and follows the marked lines as they scroll up; a mark whose
// line scrolled off the screen goes (the raw scrollback keeps it).
func TestMarksFollowTheirLinesAndLeaveWithThem(t *testing.T) {
	for _, split := range []bool{false, true} {
		s := New(20, 4, nil)
		feed := func(p string) {
			if split {
				for i := range len(p) {
					s.Write([]byte{p[i]})
				}
				return
			}
			s.Write([]byte(p))
		}
		feed(markA + "$ " + markB + "ls\r\n" + markC + "1\r\n2\r\n")
		if got, want := marksOf(s), []promptMark{mk(0, 0, 'A', ""), mk(0, 2, 'B', ""), mk(1, 0, 'C', "")}; !reflect.DeepEqual(got, want) {
			t.Fatalf("split=%v: marks %+v, want %+v", split, got, want)
		}
		// One more line scrolls the screen by one: the prompt's line is gone.
		feed("3\r\n4\x1b]133;D;1\x07")
		if got, want := marksOf(s), []promptMark{mk(0, 0, 'C', ""), mk(3, 1, 'D', "1")}; !reflect.DeepEqual(got, want) {
			t.Fatalf("split=%v: marks after scrolling %+v, want %+v", split, got, want)
		}
		if got := s.Lines(); !reflect.DeepEqual(got, []string{"1", "2", "3", "4"}) {
			t.Fatalf("split=%v: lines %q", split, got)
		}
		feed("\r\n\r\n\r\n")
		if got, want := marksOf(s), []promptMark{mk(0, 1, 'D', "1")}; !reflect.DeepEqual(got, want) {
			t.Fatalf("split=%v: marks %+v, want %+v", split, got, want)
		}
		// Scrolled past them, none is left.
		feed("\r\n" + markA + "$ ")
		if got, want := marksOf(s), []promptMark{mk(3, 0, 'A', "")}; !reflect.DeepEqual(got, want) {
			t.Fatalf("split=%v: marks %+v, want %+v", split, got, want)
		}
	}
}

// A shell redrawing its prompt marks the same line again: one mark of a
// kind per line.
func TestMarkOfAKindOncePerLine(t *testing.T) {
	s := New(20, 4, nil)
	s.Write([]byte(markA + "$ \r" + markA + "$ "))
	if got, want := marksOf(s), []promptMark{mk(0, 0, 'A', "")}; !reflect.DeepEqual(got, want) {
		t.Fatalf("marks %+v, want %+v", got, want)
	}
}

// Erasing the display erases the marks of the lines it clears; a full
// reset all of them.
func TestEraseAndResetDropMarks(t *testing.T) {
	s := New(20, 4, nil)
	s.Write([]byte(markA + "$ x\r\n" + markA + "$ y\r\n" + markA + "$ \x1b[2;1H\x1b[J"))
	if got, want := marksOf(s), []promptMark{mk(0, 0, 'A', ""), mk(1, 0, 'A', "")}; !reflect.DeepEqual(got, want) {
		t.Fatalf("after erasing below: marks %+v, want %+v", got, want)
	}
	s.Write([]byte("\x1b[H\x1b[2J"))
	if got := marksOf(s); len(got) != 0 {
		t.Fatalf("after clearing: marks %+v", got)
	}
	s.Write([]byte(markA + "$ \x1bc"))
	if got := marksOf(s); len(got) != 0 {
		t.Fatalf("after a reset: marks %+v", got)
	}
}

// A resize rewraps the text, and the marks stay at theirs: those of the
// lines a smaller screen lets go at the top go with them.
func TestMarksStayAtTheirTextAcrossAResize(t *testing.T) {
	const prompt = "\x1b]133;D;1\x07" + markA + "dir $ " + markB
	for _, tc := range []struct {
		name, out  string
		cols, rows int
		lines      []string
		marks      []promptMark
	}{
		{"shorter", markA + "$ x\r\n\r\n\r\n" + markA + "$ ", 20, 2,
			[]string{"", "$"}, []promptMark{mk(1, 0, 'A', "")}},
		{"narrower", "abcdefghijkl\r\n" + prompt + "ls", 10, 4,
			[]string{"abcdefghij", "kl", "dir $ ls", ""},
			[]promptMark{mk(2, 0, 'D', "1"), mk(2, 0, 'A', ""), mk(2, 6, 'B', "")}},
		{"narrower than the prompt", prompt + "ls", 4, 4,
			[]string{"dir", "$ ls", "", ""},
			[]promptMark{mk(0, 0, 'D', "1"), mk(0, 0, 'A', ""), mk(1, 2, 'B', "")}},
		{"wider", "abcdefghijklmnopqrstuvwx\r\n" + prompt, 30, 4,
			[]string{"abcdefghijklmnopqrstuvwx", "dir $", "", ""},
			[]promptMark{mk(1, 0, 'D', "1"), mk(1, 0, 'A', ""), mk(1, 6, 'B', "")}},
		{"behind the alternate screen", "abcdefghijkl\r\n" + prompt + "\x1b[?1049h", 10, 4,
			[]string{"", "", "", ""},
			[]promptMark{mk(2, 0, 'D', "1"), mk(2, 0, 'A', ""), mk(2, 6, 'B', "")}},
		{"on a blank row", "$ " + markB + "sleep 9\r\n" + markC, 20, 3,
			[]string{"$ sleep 9", "", ""}, []promptMark{mk(0, 2, 'B', ""), mk(1, 0, 'C', "")}},
		{"on a blank row, narrower", "$ " + markB + "sleep 9\r\n" + markC, 6, 4,
			[]string{"$ slee", "p 9", "", ""}, []promptMark{mk(0, 2, 'B', ""), mk(2, 0, 'C', "")}},
		{"on a wide character", "ab" + markB + "\u65e5\u672c", 3, 4,
			[]string{"ab", "\u65e5", "\u672c", ""}, []promptMark{mk(1, 0, 'B', "")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := New(20, 4, nil)
			defer s.Close()
			s.Write([]byte(tc.out))
			s.Resize(tc.cols, tc.rows)
			if got := s.Lines(); !reflect.DeepEqual(got, tc.lines) {
				t.Errorf("lines %q, want %q", got, tc.lines)
			}
			if got := marksOf(s); !reflect.DeepEqual(got, tc.marks) {
				t.Errorf("marks %+v, want %+v", got, tc.marks)
			}
		})
	}
}

// Moving a mark leaves the hyperlink of its cell as the program wrote it.
func TestMarkOnAHyperlinkKeepsTheLinkAcrossAResize(t *testing.T) {
	s := New(20, 4, nil)
	defer s.Close()
	s.Write([]byte(markA + "\x1b]8;id=1;http://x\x07dir\x1b]8;;\x07 $ "))
	s.Resize(30, 4)
	if snap := s.Snapshot(); !bytes.Contains(snap, []byte("\x1b]8;id=1;http://x\x07dir\x1b]8;;")) {
		t.Errorf("snapshot %q", snap)
	}
}

// A raw snapshot writes the marks where they are, so a client attaching
// later knows the prompts on the screen; a screen fed the snapshot has
// the same marks. Marks the alternate screen gets are not prompts of the
// main screen and are ignored.
func TestSnapshotCarriesTheMarks(t *testing.T) {
	s := New(20, 4, nil)
	s.Write([]byte("\x1b]133;D;0\x07" + markA + "$ " + markB + "ls\r\n" + markC + "a b\r\n\x1b]133;D;2\x07" + markA + "$ "))
	want := []promptMark{mk(0, 0, 'D', "0"), mk(0, 0, 'A', ""), mk(0, 2, 'B', ""), mk(1, 0, 'C', ""), mk(2, 0, 'D', "2"), mk(2, 0, 'A', "")}
	if got := marksOf(s); !reflect.DeepEqual(got, want) {
		t.Fatalf("marks %+v, want %+v", got, want)
	}
	snap := s.Snapshot()
	if !bytes.Contains(snap, []byte("\x1b[3;1H\x1b]133;D;2\x07\x1b[3;1H\x1b]133;A\x07")) {
		t.Fatalf("snapshot lacks the marks of the last prompt: %q", snap)
	}
	c := New(20, 4, nil)
	c.Write(snap)
	if got := marksOf(c); !reflect.DeepEqual(got, want) {
		t.Fatalf("marks from the snapshot %+v, want %+v", got, want)
	}

	s.Write([]byte("\x1b[?1049h" + markA + "vim"))
	if got := marksOf(s); !reflect.DeepEqual(got, want) {
		t.Fatalf("marks with the alternate screen %+v, want %+v", got, want)
	}
	c = New(20, 4, nil)
	c.Write(s.Snapshot())
	if got := marksOf(c); !reflect.DeepEqual(got, want) {
		t.Fatalf("marks from the snapshot of the alternate screen %+v, want %+v", got, want)
	}
}
