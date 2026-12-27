package screen

import (
	"reflect"
	"unsafe"

	"charm.land/cvt"
	"github.com/charmbracelet/x/ansi"
)

// internals reaches two unexported fields of cvt.Emulator (version pinned in
// go.mod) that its API does not expose:
//
//   - scrs [2]cvt.Screen: the main and the alternate screen, for the cursor
//     pen and scroll region that a raw-mode snapshot must restore and for the
//     main screen while the alternate one is shown.
//   - parser *ansi.Parser: NewEmulator sizes its string-sequence buffer at
//     4 MiB per session; it is set back to the ansi default (64 KiB) through
//     the exported SetDataSize. Longer OSC/DCS payloads (large OSC 52
//     clipboard copies, inline images) are not interpreted by the screen
//     anyway; the raw stream still carries them.
//
// If a future cvt changes these fields, reach reports false and the screen
// degrades to the large parser buffer and snapshots without pen, scroll
// region and prompt marks; TestNoEmulatorScrollbackAccumulates fails loudly
// in that case.
type internals struct {
	scrs   *[2]cvt.Screen
	parser *ansi.Parser
	emu    *cvt.Emulator
}

func reach(e *cvt.Emulator) (internals, bool) {
	v := reflect.ValueOf(e).Elem()
	scrs := v.FieldByName("scrs")
	parser := v.FieldByName("parser")
	if !scrs.IsValid() || scrs.Type() != reflect.TypeFor[[2]cvt.Screen]() ||
		!parser.IsValid() || parser.Type() != reflect.TypeFor[*ansi.Parser]() {
		return internals{}, false
	}
	return internals{
		scrs:   (*[2]cvt.Screen)(unsafe.Pointer(scrs.UnsafeAddr())),
		parser: *(**ansi.Parser)(unsafe.Pointer(parser.UnsafeAddr())),
		emu:    e,
	}, true
}

func (in internals) ok() bool { return in.scrs != nil }

// active returns the active screen.
func (in internals) active() *cvt.Screen {
	if in.emu.IsAltScreen() {
		return &in.scrs[1]
	}
	return in.main()
}

// main returns the main (non-alternate) screen.
func (in internals) main() *cvt.Screen { return &in.scrs[0] }
