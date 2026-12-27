package screen

import (
	"bytes"
	"slices"
	"strconv"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// Prompt marks (OSC 133, the shell's FinalTerm marks: A a prompt starts, B
// the command line, C the command's output, D ; code its end). The screen
// remembers where on the main screen each was written and writes them
// again into a raw snapshot, so that a client attaching later knows the
// prompts on the screen as well as those in the scrollback (whose raw
// bytes carry them). A mark follows its line as the screen scrolls up or
// rewraps to a new size and goes once the line leaves the screen; erasing
// the display drops the marks of the lines it clears, a full reset all of
// them. Lines moved by insert/delete line elsewhere than at the top of the
// screen keep their marks where they were. Marks written on the alternate
// screen are not the shell's and are ignored.

// promptMark is one mark: its kind ('A' 'B' 'C' 'D'), the cell it was
// written at and D's exit code ("" none). row counts from the top of the
// screen as of base lines scrolled off during the Write in progress.
type promptMark struct {
	row, col int
	kind     byte
	exit     string
	base     int
}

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
	s.settleMarks()
	m.base = s.scrolled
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
	kept := s.marks[:0]
	for _, m := range s.marks {
		m.row -= s.scrolled - m.base
		m.base = s.scrolled
		if m.row >= 0 {
			kept = append(kept, m)
		}
	}
	s.marks = kept
}

// endMarks settles the marks after a Write: the counter starts again from 0.
func (s *Screen) endMarks() {
	s.settleMarks()
	for i := range s.marks {
		s.marks[i].base = 0
	}
	s.scrolled = 0
}

// carryMarks runs resize, which rewraps the main screen, and moves the marks
// with the text they are at. The emulator does not say where a cell went, so
// each mark's cell (the last one with text before it, when it is past the
// text of its row) is tagged through its link parameters meanwhile.
func (s *Screen) carryMarks(resize func()) {
	if len(s.marks) == 0 {
		resize()
		s.scrolled = 0
		return
	}
	const tag = "\x00mark"
	type cell struct {
		at     uv.Position
		params string // the cell's own link parameters
		moved  bool
	}
	main := s.in.main()
	cells := make([]cell, 0, len(s.marks))
	cellOf := make([]int, len(s.marks)) // index in cells
	past := make([]int, len(s.marks))   // columns from the cell to the mark
	for i, m := range s.marks {
		at := uv.Pos(max(lastCell(main, m.row, m.col+1), 0), m.row)
		past[i] = m.col - at.X
		cellOf[i] = slices.IndexFunc(cells, func(c cell) bool { return c.at == at })
		if cellOf[i] < 0 {
			cellOf[i] = len(cells)
			c := *main.CellAt(at.X, at.Y)
			cells = append(cells, cell{at: at, params: c.Link.Params})
			c.Link.Params = tag + strconv.Itoa(cellOf[i])
			main.SetCell(at.X, at.Y, &c) // in place, a blank row would not be carried
		}
	}
	resize()
	s.scrolled = 0
	for y := range s.rows {
		for x := range s.cols {
			c := main.CellAt(x, y)
			n, ok := strings.CutPrefix(c.Link.Params, tag)
			if !ok {
				continue
			}
			i, _ := strconv.Atoi(n)
			c.Link.Params = cells[i].params
			cells[i].at, cells[i].moved = uv.Pos(x, y), true
		}
	}
	kept := s.marks[:0]
	for i, m := range s.marks {
		if c := cells[cellOf[i]]; c.moved {
			m.row, m.col = c.at.Y, min(c.at.X+past[i], s.cols-1)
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
