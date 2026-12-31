package holder

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The answered menu takes another answer once the rest of the screen moved
// on (the next prompt of the very same call), not when only a clock did,
// and after a while (an answer the program lost).
func TestAnsweredMenuIsHeld(t *testing.T) {
	const menu = "touch a\n❯ 1. Yes"
	above := "⎿ Running… (3s)"
	a := menuAnswers{lines: func() []string { return []string{above, " touch a", "❯ 1. Yes"} }}
	if !a.takes(menu) {
		t.Fatal("the menu on the screen takes no answer")
	}
	a.typed()
	above = "⎿ Running… (4s)"
	if a.takes(menu) {
		t.Error("answered twice while a clock ran")
	}
	above = "⎿ Done"
	if !a.takes(menu) {
		t.Error("the next prompt of the same call takes no answer")
	}
	above = "⎿ Running… (5s)"
	a.at = time.Now().Add(-menuAnsweredHold)
	if !a.takes(menu) {
		t.Error("a lost answer cannot be given again")
	}
}

// The screen is looked at again when the answer's turn comes: a menu that
// came up meanwhile gets none of it.
func TestAnswerIsCheckedWhenItIsWritten(t *testing.T) {
	var w ptyRecorder
	q := newInputQueue(&w)
	var shown atomic.Value
	var typed atomic.Int32
	shown.Store("a")
	q.menuTakes = func(menu string) bool { return menu == shown.Load() }
	q.menuTyped = func() { typed.Add(1) }
	go q.run()
	defer q.close()
	send := func(menu, text string) bool {
		sent, err := q.pushAnswer(t.Context(), []inputChunk{{data: []byte(text)}}, menu)
		if err != nil {
			t.Fatal(err)
		}
		return <-sent
	}
	if !send("a", "1") || typed.Load() != 1 {
		t.Fatal("the answer was not written")
	}
	shown.Store("b")
	if send("a", "x") || typed.Load() != 1 || w.String() != "1" {
		t.Fatalf("written on another menu: %q", w.String())
	}
}

// The menu one app answered is held for every other client, whose copy of
// the same rows has other blanks: the desktop app trims them, the phone
// keeps their indent. The next prompt, one digit away, is not held.
func TestAnsweredMenuIsHeldForOtherClients(t *testing.T) {
	const phone = " Bash command\n   touch a1.txt\n ❯ 1. Yes\n   2. No"
	const desktop = "Bash command\ntouch a1.txt\n❯ 1. Yes\n2. No"
	for _, c := range [][2]string{{desktop, phone}, {phone, desktop}} {
		rows := []string{"────", " Bash command", "   touch a1.txt", " ❯ 1. Yes", "   2. No"}
		var w ptyRecorder
		q := newInputQueue(&w)
		a := &menuAnswers{lines: func() []string { return rows }}
		q.menuTakes, q.menuTyped = a.takes, a.typed
		go q.run()
		defer q.close()
		send := func(menu string) bool {
			sent, err := q.pushAnswer(t.Context(), []inputChunk{{data: []byte("1")}}, menu)
			if err != nil {
				t.Fatal(err)
			}
			return <-sent
		}
		if !send(c[0]) {
			t.Fatal("the answer was refused")
		}
		if send(c[1]) {
			t.Errorf("answered again as %q", c[1])
		}
		rows = slices.Clone(rows)
		rows[2] = "   touch a2.txt"
		if !send(strings.Replace(c[1], "a1", "a2", 1)) {
			t.Error("the next prompt takes no answer")
		}
	}
}

// Keys typed at a terminal (or sent by an app that names no menu) answer
// the menu on the screen too: they are always written, and the menu is held
// for the answers that name it. Focus reports answer nothing.
func TestTypedKeysHoldTheMenu(t *testing.T) {
	const menu = "touch a\n❯ 1. Yes"
	var w ptyRecorder
	q := newInputQueue(&w)
	a := &menuAnswers{lines: func() []string { return []string{" touch a", "❯ 1. Yes"} }}
	q.menuTakes, q.menuTyped = a.takes, a.typed
	go q.run()
	defer q.close()
	push := func(text string) {
		if err := q.push(t.Context(), []inputChunk{{data: []byte(text)}}); err != nil {
			t.Fatal(err)
		}
		w.waitWritten(t, text)
	}
	push("\x1b[I")
	if !a.takes(menu) {
		t.Error("a focus report holds the menu")
	}
	push("1")
	if a.takes(menu) {
		t.Error("the menu answered at the terminal takes another answer")
	}
	push("2")
}

// Terminals do not agree on what draws nothing: the desktop app's copy of
// a decomposed Korean name (NFD) has its leading consonants only. A
// checkbox OpenCode ticks (✓) is another state of the menu.
func TestMenuText(t *testing.T) {
	a := menuAnswers{lines: func() []string { return []string{"rm \u1112\u1161\u11ab\u1100\u1173\u11af", "❯ 1. Yes"} }}
	if !a.takes("rm \u1112\u1100\n❯ 1. Yes") {
		t.Error("a menu with a decomposed name is not found")
	}
	if menuText([]string{"1. [✓] A"}) == menuText([]string{"1. [ ] A"}) {
		t.Error("a ticked option reads as the unticked one")
	}
}

// testdata/menu_text.json: the menu each app sends along with an answer on
// a captured screen (the apps' tests check that they do). The holder finds
// it on its own copy of the same screen.
func TestMenusAsTheAppsReadThem(t *testing.T) {
	b, err := os.ReadFile("testdata/menu_text.json")
	if err != nil {
		t.Fatal(err)
	}
	var menus map[string]struct{ Harness, Menu string }
	if err := json.Unmarshal(b, &menus); err != nil {
		t.Fatal(err)
	}
	// Another capture under the same name.
	delete(menus, "codex_question_60x30")
	found := 0
	for name, m := range menus {
		if _, err := os.Stat("testdata/" + name + ".ansi"); err != nil {
			continue
		}
		found++
		a := menuAnswers{lines: func() []string { return fixtureText(t, name) }}
		if !a.takes(m.Menu) {
			t.Errorf("%s: %q is not on the screen %q", name, m.Menu, menuText(fixtureText(t, name)))
		}
	}
	if found < 15 {
		t.Fatalf("only %d captured screens", found)
	}
}
