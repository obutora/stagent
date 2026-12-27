package screen

import (
	"fmt"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/parser"
)

// The holder answers a program's queries for the terminals of the clients,
// which draw its raw output and encode its input. cvt also answers for what
// it can do itself and the phone app's terminal cannot (Sixel, the Kitty
// keyboard protocol, pixel mouse reports) or knows better (the palette, the
// color scheme, the size of a cell): a program told so sends output that is
// not drawn, or waits for keys in a form that never comes. answerAsTheClients
// leaves those queries unanswered, as terminals without the feature do, and
// keeps the modes from the emulator.

// primaryAttributes is the DA1 answer: a VT220 (62) with 132 columns (1),
// selective erase (6) and ANSI colors (22). No Sixel (4).
var primaryAttributes = ansi.PrimaryDeviceAttributes(62, 1, 6, 22)

// Private modes cvt has that x/ansi does not name.
const (
	modeSixelDisplay = ansi.DECMode(80)
	modeSixelPrivate = ansi.DECMode(1070)
)

// notInTheClients reports whether cvt has the mode and the phone app does not.
func notInTheClients(mode ansi.DECMode) bool {
	switch mode {
	case modeSixelDisplay, modeSixelPrivate, ansi.ModeMouseExtSgrPixel, ansi.ModeUnicodeCore, ansi.ModeLightDark:
		return true
	}
	return false
}

func (s *Screen) answerAsTheClients() {
	e := s.emu
	ignoreCsi := func(ansi.Params) bool { return true }
	for _, cmd := range []int{
		ansi.Command('>', 0, 'q'), // XTVERSION
		ansi.Command('?', 0, 'u'), // Kitty keyboard flags
		ansi.Command('?', 0, 'm'), // modifyOtherKeys (XTQMODKEYS)
		ansi.Command('?', 0, 'S'), // Sixel limits (XTSMGRAPHICS)
	} {
		e.RegisterCsiHandler(cmd, ignoreCsi)
	}
	for _, cmd := range []int{
		ansi.Command(0, '$', 'q'), // DECRQSS
		ansi.Command(0, '+', 'q'), // XTGETTCAP
		ansi.Command(0, 0, 'q'),   // a Sixel image
	} {
		e.RegisterDcsHandler(cmd, func(ansi.Params, []byte) bool { return true })
	}
	e.RegisterOscHandler(4, func([]byte) bool { return true }) // palette
	e.RegisterCsiHandler('c', func(params ansi.Params) bool {
		if n, _, _ := params.Param(0, 0); n == 0 {
			s.reply([]byte(primaryAttributes))
		}
		return true
	})
	e.RegisterCsiHandler(ansi.Command('?', 0, 'n'), func(params ansi.Params) bool {
		n, _, _ := params.Param(0, 0)
		return n == 996 // light or dark colors
	})
	e.RegisterCsiHandler('t', s.windowOp)
	e.RegisterCsiHandler(ansi.Command('?', 0, 'h'), func(p ansi.Params) bool { return s.modeHandler(p, true) })
	e.RegisterCsiHandler(ansi.Command('?', 0, 'l'), func(p ansi.Params) bool { return s.modeHandler(p, false) })
	e.RegisterCsiHandler(ansi.Command('?', '$', 'p'), s.requestMode)
}

// windowOp answers the XTWINOPS pixel size reports while the cell size is
// known: CSI 14 t (the text area) and CSI 16 t (a cell). s.mu held.
func (s *Screen) windowOp(params ansi.Params) bool {
	op, _, _ := params.Param(0, 0)
	switch {
	case s.cellW == 0:
	case op == 14:
		s.reply(fmt.Appendf(nil, "\x1b[4;%d;%dt", s.cellH*s.rows, s.cellW*s.cols))
	case op == 16:
		s.reply(fmt.Appendf(nil, "\x1b[6;%d;%dt", s.cellH, s.cellW))
	}
	return true
}

// modeHandler takes the modes the emulator must not see out of a DECSET or
// DECRST; its own handler skips a missing parameter and sets the others.
//
// Synchronized output (?2026) is the client terminal's to honour: the raw
// stream carries it. The emulator would show the frame from before it to
// whoever reads the screen, while a client that attaches meanwhile gets only
// the output that follows. Setting pixel mouse reports (?1016) would turn off
// the SGR ones (?1006) that the clients keep sending. Leaving the alternate
// screen (?1049) twice, as a program cleaning up may, does nothing the second
// time in the clients; the emulator would put the cursor back once more.
func (s *Screen) modeHandler(params ansi.Params, on bool) bool {
	for i, p := range params {
		mode := ansi.DECMode(p.Param(-1))
		if mode == ansi.ModeSynchronizedOutput {
			s.syncOutput = on
		}
		if mode == ansi.ModeSynchronizedOutput || notInTheClients(mode) ||
			mode == ansi.ModeAltScreenSaveCursor && !on && !s.emu.IsAltScreen() {
			params[i] = parser.MissingParam
		}
	}
	return false
}

// requestMode answers DECRQM for synchronized output and the modes the
// clients do not have. Synchronized output is supported: told it is not,
// omp drew its whole-transcript redraw on every resize (500+ KB) without it,
// and the app painted that redraw as it arrived, racing from the top of the
// transcript to its end.
func (s *Screen) requestMode(params ansi.Params) bool {
	n, _, _ := params.Param(0, 0)
	mode, setting := ansi.DECMode(n), ansi.ModeNotRecognized
	switch {
	case notInTheClients(mode):
	case mode != ansi.ModeSynchronizedOutput:
		return false
	case s.syncOutput:
		setting = ansi.ModeSet
	default:
		setting = ansi.ModeReset
	}
	s.reply([]byte(ansi.ReportMode(mode, setting)))
	return true
}
