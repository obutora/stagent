package holder

import (
	"strings"
	"sync"
	"time"
	"unicode"
)

// An answer to a menu (session.input with menu) is keys that mean what the
// client's copy of the screen shows, which lags behind: the menu may have
// been answered elsewhere meanwhile, and claude shows the prompts of
// parallel tool calls one after the other, all of them answered with the
// same keys. The client sends the menu it answers along, as text read off
// its screen, and the answer is written only while the holder's screen
// shows that menu (PROTOCOL.md "Session", session.input's menu).

// menuAnsweredHold is how long an answered menu still on the screen takes
// no other answer: the program has not drawn what the first one led to.
// Shorter than the time after which an app takes its answer for lost and
// offers the menu again (4 s).
const menuAnsweredHold = 3 * time.Second

// menuAnswers checks the answers against the screen.
type menuAnswers struct {
	lines func() []string

	mu sync.Mutex
	// The latest input that may have answered a menu: the screen before it
	// and when.
	before []string
	at     time.Time
}

// takes reports whether an answer to menu may be written now: the screen
// shows it, and it is not one that input just went to.
func (a *menuAnswers) takes(menu string) bool {
	menu = menuText([]string{menu})
	lines := a.lines()
	if !strings.Contains(menuText(lines), menu) {
		return false
	}
	a.mu.Lock()
	before, at := a.before, a.at
	a.mu.Unlock()
	return time.Since(at) >= menuAnsweredHold ||
		screenLetters(before) != screenLetters(lines) ||
		!strings.Contains(menuText(before), menu)
}

// typed notes that keys are about to be written: an answer, or a person's
// typing, which answers whatever menu is on the screen.
func (a *menuAnswers) typed() {
	lines := a.lines()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.before, a.at = lines, time.Now()
}

// menuMarks are the marks a menu tells its state by: its cursor and its
// checkboxes.
const menuMarks = "❯›✓✔☐☑☒○◉"

// menuText is what terminals agree on of lines: letters, digits, ASCII
// signs and menuMarks. Blanks (wrapping), rules, frames, emoji (their
// width), combining marks and the Hangul letters that combine or draw
// nothing are left out.
func menuText(lines []string) string {
	var b strings.Builder
	for _, l := range lines {
		for _, r := range l {
			if r > ' ' && r < 0x7f || r > 0x7f && (unicode.IsLetter(r) || unicode.IsNumber(r)) && !unicode.Is(zeroWidthHangul, r) || strings.ContainsRune(menuMarks, r) {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

// zeroWidthHangul are the vowels and final consonants of a decomposed
// syllable, drawn into the cell of its leading consonant, and the fillers.
var zeroWidthHangul = &unicode.RangeTable{R16: []unicode.Range16{
	{Lo: 0x115f, Hi: 0x11ff, Stride: 1},
	{Lo: 0x3164, Hi: 0x3164, Stride: 1},
	{Lo: 0xd7b0, Hi: 0xd7ff, Stride: 1},
	{Lo: 0xffa0, Hi: 0xffa0, Stride: 1},
}}

// screenLetters is menuText of lines without the digits, which a running
// clock changes.
func screenLetters(lines []string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsNumber(r) {
			return -1
		}
		return r
	}, menuText(lines))
}
