package screen

import (
	"bytes"
	"strconv"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
)

// Prompt marks (OSC 133, the shell's FinalTerm marks: A a prompt starts, B
// the command line, C the command's output, D ; code its end). The screen
// remembers where on the main screen each was written and writes them
// again into a raw snapshot, so that a client attaching later knows the
// prompts on the screen as well as those in the scrollback (whose raw
// bytes carry them). A mark follows its line as the screen scrolls up and
// goes once the line leaves the screen; erasing the display drops the
// marks of the lines it clears, a full reset all of them. Lines moved by
// insert/delete line elsewhere than at the top of the screen keep their
// marks where they were. Marks written on the alternate screen are not
// the shell's and are ignored.

// promptMark is one mark: its kind ('A' 'B' 'C' 'D'), the cell it was
// written at and D's exit code ("" none). row counts from the top of the
// screen as of base lines scrolled off during the Write in progress.
type promptMark struct {
	row, col int
	kind     byte
	exit     string
	base     int
}

// scrollCount is the maximum the line counter holds: more lines than one
// Write can scroll (a 32 KiB chunk holds at most that many line feeds).
const scrollCount = 1 << 20

// markHandler records an OSC 133 mark (s.mu held, inside emu.Write).
func (s *Screen) markHandler(data []byte) bool {
	_, rest, _ := bytes.Cut(data, []byte{';'})
	kind, params, _ := bytes.Cut(rest, []byte{';'})
	if len(kind) != 1 || kind[0] < 'A' || kind[0] > 'D' || s.emu.IsAltScreen() {
		return true
	}
	m := promptMark{kind: kind[0]}
	if m.kind == 'D' {
		code, _, _ := bytes.Cut(params, []byte{';'})
		if n, err := strconv.Atoi(string(code)); err == nil {
			m.exit = strconv.Itoa(n)
		}
	}
	m.col, m.row = s.in.main().CursorPosition()
	if s.scrolled == nil {
		// Count the lines that scroll off from now on (only while marks
		// are on the screen: the counter copies each line).
		s.scrolled = vt.NewScrollback(scrollCount)
		s.in.main().SetScrollback(s.scrolled)
	}
	s.settleMarks()
	m.base = s.scrolled.Len()
	kept := s.marks[:0]
	for _, o := range s.marks {
		if o.row != m.row || o.kind != m.kind {
			kept = append(kept, o)
		}
	}
	s.marks = append(kept, m)
	return true
}

// eraseHandler drops the marks of the lines ED clears; the emulator's own
// handler erases the cells (s.mu held, inside emu.Write).
func (s *Screen) eraseHandler(params ansi.Params) bool {
	if s.emu.IsAltScreen() || len(s.marks) == 0 {
		return false
	}
	s.settleMarks()
	_, y := s.in.main().CursorPosition()
	n, _, _ := params.Param(0, 0)
	kept := s.marks[:0]
	for _, m := range s.marks {
		switch {
		case n == 0 && m.row > y, n == 1 && m.row < y, n == 2, n == 3:
		default:
			kept = append(kept, m)
		}
	}
	s.marks = kept
	return false
}

// settleMarks moves the marks up by the lines scrolled off since they were
// placed and drops those that left the screen.
func (s *Screen) settleMarks() {
	if s.scrolled == nil {
		return
	}
	n := s.scrolled.Len()
	kept := s.marks[:0]
	for _, m := range s.marks {
		m.row -= n - m.base
		m.base = n
		if m.row >= 0 {
			kept = append(kept, m)
		}
	}
	s.marks = kept
}

// endMarks settles the marks after a Write: the counter starts again from
// 0, and stops while no mark is left.
func (s *Screen) endMarks() {
	if s.scrolled == nil {
		return
	}
	s.settleMarks()
	for i := range s.marks {
		s.marks[i].base = 0
	}
	clear(s.scrolled.Lines()) // let the copied lines go
	s.scrolled.Clear()
	if len(s.marks) == 0 {
		s.in.main().SetScrollback(nil)
		s.scrolled = nil
	}
}

// fitMarks drops the marks below a screen that got shorter (it keeps its
// top lines) and moves those right of a narrower one to its last column.
func (s *Screen) fitMarks() {
	kept := s.marks[:0]
	for _, m := range s.marks {
		if m.row < s.rows {
			m.col = min(m.col, s.cols-1)
			kept = append(kept, m)
		}
	}
	s.marks = kept
}

// dropMarks forgets every mark (full reset).
func (s *Screen) dropMarks() {
	s.marks = s.marks[:0]
}

// writeMarks writes the marks at their cells.
func (s *Screen) writeMarks(b *bytes.Buffer) {
	for _, m := range s.marks {
		cup(b, m.row, m.col)
		b.WriteString("\x1b]133;")
		b.WriteByte(m.kind)
		if m.exit != "" {
			b.WriteByte(';')
			b.WriteString(m.exit)
		}
		b.WriteByte(0x07)
	}
}
