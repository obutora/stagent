package screen

import (
	"strings"
	"testing"
	"time"
)

// answersTo returns what the holder sends a program for out, in order.
func answersTo(t *testing.T, s *Screen, out string) string {
	t.Helper()
	replies := make(chan string, 64)
	s.SetResponder(func(b []byte) { replies <- string(b) })
	const end = "\x1b[?0n" // the emulator's answer to CSI 5 n, asked last
	s.Write([]byte(out + "\x1b[5n"))
	var got strings.Builder
	for !strings.HasSuffix(got.String(), end) {
		select {
		case r := <-replies:
			got.WriteString(r)
		case <-time.After(2 * time.Second):
			t.Fatalf("no answer to the status query after %q", got.String())
		}
	}
	return strings.TrimSuffix(got.String(), end)
}

// The holder answers for the clients' terminals: it must not claim what the
// app cannot do, nor a palette and pixel sizes it does not know.
func TestAnswersOnlyForWhatTheClientsDo(t *testing.T) {
	for _, tc := range []struct{ name, query, want string }{
		{"DA1 without Sixel", "\x1b[c", "\x1b[?62;1;6;22c"},
		{"cursor position", "\x1b[2;3H\x1b[6n", "\x1b[2;3R"},
		{"Kitty keyboard", "\x1b[>1u\x1b[?u", ""},
		{"modifyOtherKeys", "\x1b[>4;2m\x1b[?4m", ""},
		{"XTVERSION", "\x1b[>q", ""},
		{"XTGETTCAP", "\x1bP+q544e\x1b\\", ""},
		{"DECRQSS", "\x1bP$qm\x1b\\", ""},
		{"Sixel limits", "\x1b[?1;1;0S", ""},
		{"palette", "\x1b]4;1;?\x07", ""},
		{"color scheme", "\x1b[?996n\x1b[?2031h\x1b]11;#ffffff\x07", ""},
		{"window reports", "\x1b[11t\x1b[13t\x1b[14t\x1b[15t\x1b[16t\x1b[18t\x1b[19t", ""},
		{"clipboard", "\x1b]52;c;?\x07", ""},
		{"Sixel and pixel mouse modes", "\x1b[?80$p\x1b[?1070$p\x1b[?1016h\x1b[?1016$p",
			"\x1b[?80;0$y\x1b[?1070;0$y\x1b[?1016;0$y"},
		{"grapheme and color scheme modes", "\x1b[?2027$p\x1b[?2031h\x1b[?2031$p", "\x1b[?2027;0$y\x1b[?2031;0$y"},
		{"in-band resize without pixels", "\x1b[?2048h", "\x1b[48;5;20;0;0t"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := New(20, 5, nil)
			defer s.Close()
			if got := answersTo(t, s, tc.query); got != tc.want {
				t.Errorf("answered %q, want %q", got, tc.want)
			}
		})
	}
}

// Pixel mouse reports are not sent by the clients, so asking for them leaves
// the SGR reports the program also asked for on.
func TestPixelMouseModeLeavesSGRReportsOn(t *testing.T) {
	s := New(20, 5, nil)
	defer s.Close()
	s.Write([]byte("\x1b[?1002;1006;1016h"))
	got := clientModes(t, s.Snapshot())
	if !got[1002] || !got[1006] {
		t.Errorf("after the snapshot ?1002 is %v and ?1006 %v, want both set", got[1002], got[1006])
	}
}

// Leaving the alternate screen a second time leaves the cursor where it is, as
// the clients do.
func TestLeavingTheAlternateScreenTwiceKeepsTheCursor(t *testing.T) {
	s := New(20, 3, nil)
	defer s.Close()
	s.Write([]byte("$ tui\x1b[?1049htui\x1b[?1049l\r\nbye\x1b[?1049l!"))
	if got := s.Lines(); got[0] != "$ tui" || got[1] != "bye!" {
		t.Errorf("lines %q", got)
	}
}

// A client that attaches while a program is inside synchronized output gets
// the screen as of the last byte: the bytes before are not sent again.
func TestSnapshotDuringSynchronizedOutputIsCurrent(t *testing.T) {
	s := New(20, 3, nil)
	defer s.Close()
	s.Write([]byte("old\x1b[?25;2026h\x1b[Hnew\r\nframe"))
	if got := s.Lines(); got[0] != "new" || got[1] != "frame" {
		t.Errorf("lines %q", got)
	}
	c := newClient(t, 20, 3)
	c.write(s.Snapshot())
	assertSame(t, "attached inside the frame", s, c)
	rest := []byte(" end\x1b[?2026l")
	s.Write(rest)
	c.write(rest)
	assertSame(t, "after the frame", s, c)
}

// In-band resize reports carry no pixels, whatever the cell size: one report
// for a new size, and none when only the cell size changes.
func TestInBandResizeReportsOncePerSize(t *testing.T) {
	replies := make(chan string, 8)
	s := New(20, 5, func(b []byte) { replies <- string(b) })
	defer s.Close()
	s.SetCellSize(9, 18)
	s.Write([]byte("\x1b[?2048h"))
	s.Resize(30, 6)
	s.SetCellSize(5, 10)
	s.Write([]byte("\x1b[5n"))
	for _, want := range []string{"\x1b[48;5;20;0;0t", "\x1b[48;6;30;0;0t", "\x1b[?0n"} {
		select {
		case got := <-replies:
			if got != want {
				t.Fatalf("answered %q, want %q", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("no answer, want %q", want)
		}
	}
}

// The emulator would gather a Sixel image that starts with the 8-bit DCS up
// to 64 MiB. Like the clients, which read UTF-8, the screen takes no 8-bit
// DCS; the same byte inside a character stays.
func TestEightBitDCSIsNotTaken(t *testing.T) {
	for _, split := range []bool{false, true} {
		s := New(20, 5, nil)
		defer s.Close()
		p := []byte("\x90q~~\r\n\u5410\u3010 \U0001f410") // 吐【 🐐: each has a byte 0x90
		if split {
			for i := range p {
				s.Write(p[i : i+1])
			}
		} else {
			s.Write(p)
		}
		if got := s.Lines(); got[0] != "q~~" || got[1] != "\u5410\u3010 \U0001f410" {
			t.Errorf("split=%v: lines %q", split, got)
		}
	}
}

// A Sixel image is not drawn by the app, nor kept here: it moves nothing.
func TestSixelImageIsNotKept(t *testing.T) {
	s := New(20, 5, nil)
	defer s.Close()
	s.Write([]byte("a\x1bPq#0;2;0;0;0#0~~@@vv@@~~@@~~$-\x1b\\b"))
	if n := len(s.emu.Images()); n != 0 {
		t.Errorf("%d images kept", n)
	}
	if got := s.Lines()[0]; got != "ab" {
		t.Errorf("line %q, want %q", got, "ab")
	}
}
