package main

import (
	"bytes"
	"testing"
)

// Ported from tests/test_focus.py — n/p match cycling and whole-item white
// highlight spans. Fixture facts: "ELF" matches at 0x1 and 0x39e3c; "the" at
// 0x6ca0, 0x6cb2, ...
func TestFocus(t *testing.T) {
	setupFixtures(t)

	runCheck := func(name string, keys [][]byte, verify func(out []byte, st int)) {
		t.Run(name, func(t *testing.T) {
			out, st := hexiRun(t, keys)
			verify(out, st)
		})
	}

	runCheck("focus: /ELF from top focuses 0x1 (whole item white in both panes)", [][]byte{[]byte("/ELF\r")}, func(out []byte, st int) {
		r, found := rowBytes(lastFrame(out), "00000000")
		// the focused item spans ALL bytes of "ELF" @0x1-0x3: one white run in
		// each pane, and no red left anywhere in row 0 (its only match)
		ok(t, "focus: /ELF from top focuses 0x1", st == 0 && topAddr(out) == "00000000" && found &&
			bytes.Contains(r, []byte("\x1b[47m454c46\x1b[49m")) && // hex pane run
			bytes.Contains(r, []byte("\x1b[47mELF\x1b[49m")) && // ascii pane run
			!bytes.Contains(r, []byte("\x1b[41m")))
	})

	runCheck("focus: n off-screen match -> scroll, whole item white on top (00039e30)", [][]byte{[]byte("/ELF\r"), []byte("n")}, func(out []byte, st int) {
		r, found := rowBytes(lastFrame(out), "00039e30")
		// match @0x39e3c lands at idx 12 of this row: whole 3-byte item white
		ok(t, "focus: n off-screen match scrolls", st == 0 && topAddr(out) == "00039e30" && found &&
			bytes.Contains(r, []byte("\x1b[47m454c46")) && // hex pane run (idx 12-14)
			bytes.Contains(r, []byte("\x1b[47mELF")) && // ascii pane run
			!bytes.Contains(r, []byte("\x1b[41m")))
	})

	runCheck("focus: n past last match wraps to first", [][]byte{[]byte("/ELF\r"), []byte("n"), []byte("n")}, func(out []byte, st int) {
		r, found := rowBytes(lastFrame(out), "00000000")
		ok(t, "focus: n past last match wraps to first", st == 0 && topAddr(out) == "00000000" && found && bytes.Contains(r, []byte("\x1b[47m")))
	})

	runCheck("focus: submit auto-scrolls to first match below window", [][]byte{[]byte("/the\r")}, func(out []byte, st int) {
		r, found := rowBytes(lastFrame(out), "00006ca0")
		ok(t, "focus: submit auto-scrolls", st == 0 && topAddr(out) == "00006ca0" && found && bytes.Contains(r, []byte("\x1b[47m")))
	})

	runCheck("focus: n in-window moves highlight without scrolling", [][]byte{[]byte("/the\r"), []byte("n")}, func(out []byte, st int) {
		r, found := rowBytes(lastFrame(out), "00006cb0")
		ok(t, "focus: n in-window no-scroll", st == 0 && topAddr(out) == "00006ca0" && found && bytes.Contains(r, []byte("\x1b[47m")))
	})

	runCheck("focus: n without search is a silent no-op", [][]byte{[]byte("n")}, func(out []byte, st int) {
		ok(t, "focus: n without search no-op", st == 0 && topAddr(out) == "00000000" && !hasWhite(out) && errorText(out) == "")
	})

	runCheck("focus: 'n' stays typeable in SearchState (/n finds letter n)", [][]byte{[]byte("/n\r")}, func(out []byte, st int) {
		ok(t, "focus: /n finds letter n", st == 0 && errorText(out) == "" && hasRedBg(out))
	})

	runCheck("focus: not-found clears focus (no white anywhere)", [][]byte{[]byte("/zzzznomatch\r")}, func(out []byte, st int) {
		// NB: whole-output scope here (parity), not last-frame — ANY white run
		// anywhere in the session invalidates this check
		ok(t, "focus: not-found clears focus", st == 0 && !bytes.Contains(out, []byte("\x1b[47m")))
	})

	runCheck("focus: parse error keeps focus", [][]byte{[]byte("/ELF\r"), []byte("/0xzz\r")}, func(out []byte, st int) {
		r, found := rowBytes(lastFrame(out), "00000000")
		ok(t, "focus: parse error keeps focus", st == 0 && found && bytes.Contains(r, []byte("\x1b[47m")))
	})

	runCheck("focus: p from first match wraps to last (0x39e3c, row on top)", [][]byte{[]byte("/ELF\r"), []byte("p")}, func(out []byte, st int) {
		r, found := rowBytes(lastFrame(out), "00039e30")
		ok(t, "focus: p wraps to last", st == 0 && topAddr(out) == "00039e30" && found && bytes.Contains(r, []byte("\x1b[47m")))
	})

	runCheck("focus: n then p round-trips back to the first match", [][]byte{[]byte("/ELF\r"), []byte("n"), []byte("p")}, func(out []byte, st int) {
		r, found := rowBytes(lastFrame(out), "00000000")
		ok(t, "focus: n then p round-trips", st == 0 && topAddr(out) == "00000000" && found && bytes.Contains(r, []byte("\x1b[47m")))
	})

	runCheck("focus: p from first 'the' match wraps to the last (0x485ea9)", [][]byte{[]byte("/the\r"), []byte("p")}, func(out []byte, st int) {
		r, found := rowBytes(lastFrame(out), "00485ea0")
		ok(t, "focus: p on 'the' wraps to last", st == 0 && topAddr(out) == "00485ea0" && found && bytes.Contains(r, []byte("\x1b[47m")))
	})

	runCheck("focus: p without search is a silent no-op", [][]byte{[]byte("p")}, func(out []byte, st int) {
		ok(t, "focus: p without search no-op", st == 0 && topAddr(out) == "00000000" && !hasWhite(out) && errorText(out) == "")
	})

	runCheck("focus: 'p' stays typeable in SearchState (/p focuses first p at 0xa60)", [][]byte{[]byte("/p\r")}, func(out []byte, st int) {
		r, found := rowBytes(lastFrame(out), "00000a60")
		// next 'p' match (0xc07) is below the window, so only the white focus shows
		ok(t, "focus: /p focuses first p", st == 0 && errorText(out) == "" && found && bytes.Contains(r, []byte("\x1b[47m70\x1b[49m")))
	})
}
