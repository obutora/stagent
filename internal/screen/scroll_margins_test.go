package screen

import (
	"fmt"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
)

// Output prepared for the old height can arrive after the screen shrank: its
// scroll region ends below the screen, and scrolling it must stay inside.
func TestScrollRegionForTheOldHeightAfterShrink(t *testing.T) {
	for _, alt := range []bool{false, true} {
		for _, split := range []bool{false, true} {
			t.Run(fmt.Sprintf("alt=%v/split=%v", alt, split), func(t *testing.T) {
				s := New(80, 40, nil)
				defer s.Close()
				if alt {
					s.Write([]byte("\x1b[?1049h"))
				}
				s.Resize(80, 24)
				s.Write([]byte("\x1b[Hmarker"))
				p := []byte("\x1b[1;40r\x1b[H\x1bM")
				if split {
					for _, b := range p {
						s.Write([]byte{b})
					}
				} else {
					s.Write(p)
				}
				if c := s.emu.CellAt(0, 1); c == nil || c.Content != "m" {
					t.Fatalf("marker did not scroll to row 2: %v", c)
				}
			})
		}
	}
}

// A bottom or right margin past the screen ends at its edge (the app's
// terminal does the same with the bottom one); a top margin past it leaves no
// region, so the request is ignored.
func TestMarginsPastTheScreen(t *testing.T) {
	// Before each request: region rows 2-20, cursor at row 5, column 6.
	before := uv.Rect(0, 1, 80, 19)
	for _, tc := range []struct {
		name, seq string
		region    uv.Rectangle
		cursor    uv.Position
	}{
		{"bottom past the screen", "\x1b[3;40r", uv.Rect(0, 2, 80, 22), uv.Pos(0, 0)},
		{"top and bottom past the screen", "\x1b[30;40r", before, uv.Pos(5, 4)},
		{"top past the screen", "\x1b[30r", before, uv.Pos(5, 4)},
		{"inside the screen", "\x1b[3;18r", uv.Rect(0, 2, 80, 16), uv.Pos(0, 0)},
		{"default", "\x1b[r", uv.Rect(0, 0, 80, 24), uv.Pos(0, 0)},
		{"right past the screen", "\x1b[?69h\x1b[3;200s", uv.Rect(2, 1, 78, 19), uv.Pos(0, 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := New(80, 24, nil)
			defer s.Close()
			s.Write([]byte("\x1b[2;20r\x1b[5;6H" + tc.seq))
			region := s.in.active().ScrollRegion()
			if region != tc.region {
				t.Errorf("scroll region %v, want %v", region, tc.region)
			}
			if p := s.emu.CursorPosition(); p != tc.cursor {
				t.Errorf("cursor %v, want %v", p, tc.cursor)
			}
			// Reverse index, insert and delete lines and cells at the top left
			// of the region must not panic.
			s.Write(fmt.Appendf(nil, "\x1b[%d;%dH\x1bM\x1b[L\x1b[M\x1b[@\x1b[P", region.Min.Y+1, region.Min.X+1))
		})
	}
}
