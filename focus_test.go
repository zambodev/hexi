package main

import (
	"bytes"
	"testing"
)

// n/p match cycling and whole-item white highlight spans. Fixture facts (hello-world ELF, 0x3e50 bytes): "ELF" occurs only at 0x1; "printf" at 0x482/0x34cc; "__gmon_start__" at 0x4c6/0x34ec; the GLIBC pair sits inside row 0x490 (0x493, 0x49f); "Hello world!" sole @0x2004.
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

	runCheck("focus: n off-screen match -> scroll centers it (000034c0 at row 11 of 23)", [][]byte{[]byte("/printf\r"), []byte("n")}, func(out []byte, st int) {
		r, found := rowBytes(lastFrame(out), "000034c0")
		// zz-style: top lands 11 rows above the matched row (offset 0x3410);
		// match @0x34cc sits at idx 12 of it — 'prin' is one white run per pane,
		// 'tf' continues on the next row
		ok(t, "focus: n off-screen match scrolls centered", st == 0 && topAddr(out) == "00003410" && found &&
			bytes.Contains(r, []byte("\x1b[47m7072696e")) && // hex pane run (idx 12-15)
			bytes.Contains(r, []byte("\x1b[47mprin")) && // ascii pane run
			!bytes.Contains(r, []byte("\x1b[41m")))
	})

	runCheck("focus: n past last match wraps to first", [][]byte{[]byte("/ELF\r"), []byte("n"), []byte("n")}, func(out []byte, st int) {
		r, found := rowBytes(lastFrame(out), "00000000")
		ok(t, "focus: n past last match wraps to first", st == 0 && topAddr(out) == "00000000" && found && bytes.Contains(r, []byte("\x1b[47m")))
	})

	runCheck("focus: submit auto-centers the first match below window", [][]byte{[]byte("/Hello world!\r")}, func(out []byte, st int) {
		r, found := rowBytes(lastFrame(out), "00002000") // matched row sits 7 rows down after centering
		ok(t, "focus: submit auto-scrolls centered", st == 0 && topAddr(out) == "00001f50" && found && bytes.Contains(r, []byte("\x1b[47m")))
	})

	runCheck("focus: n in-window moves highlight without scrolling", [][]byte{[]byte("/GLIBC\r"), []byte("n")}, func(out []byte, st int) {
		r, found := rowBytes(lastFrame(out), "00000490") // submit centered to 0x3e0; the second match is in view already
		ok(t, "focus: n in-window no-scroll", st == 0 && topAddr(out) == "000003e0" && found && bytes.Contains(r, []byte("\x1b[47m")))
	})

	runCheck("focus: n without search is a silent no-op", [][]byte{[]byte("n")}, func(out []byte, st int) {
		ok(t, "focus: n without search no-op", st == 0 && topAddr(out) == "00000000" && !hasWhite(out) && errorText(out) == "")
	})

	runCheck("focus: 'n' stays typeable in SearchState (/n finds letter n)", [][]byte{[]byte("/n\r")}, func(out []byte, st int) {
		// white (focused match) is the found-proxy: where a lone letter's other
		// matches sit relative to the centered view varies with the data
		ok(t, "focus: /n finds letter n", st == 0 && errorText(out) == "" && hasWhite(out))
	})

	runCheck("focus: not-found clears focus (no white anywhere)", [][]byte{[]byte("/zzzznomatch\r")}, func(out []byte, st int) {
		// NB: whole-output scope here, not last-frame — ANY white run anywhere invalidates this check
		ok(t, "focus: not-found clears focus", st == 0 && !bytes.Contains(out, []byte("\x1b[47m")))
	})

	runCheck("focus: parse error keeps focus", [][]byte{[]byte("/ELF\r"), []byte("/0xzz\r")}, func(out []byte, st int) {
		r, found := rowBytes(lastFrame(out), "00000000")
		ok(t, "focus: parse error keeps focus", st == 0 && found && bytes.Contains(r, []byte("\x1b[47m")))
	})

	runCheck("focus: p from first match wraps to last (0x34cc centered)", [][]byte{[]byte("/printf\r"), []byte("p")}, func(out []byte, st int) {
		r, found := rowBytes(lastFrame(out), "000034c0")
		ok(t, "focus: p wraps to last", st == 0 && topAddr(out) == "00003410" && found && bytes.Contains(r, []byte("\x1b[47m")))
	})

	runCheck("focus: n then p round-trips back to the first match", [][]byte{[]byte("/ELF\r"), []byte("n"), []byte("p")}, func(out []byte, st int) {
		r, found := rowBytes(lastFrame(out), "00000000")
		ok(t, "focus: n then p round-trips", st == 0 && topAddr(out) == "00000000" && found && bytes.Contains(r, []byte("\x1b[47m")))
	})

	runCheck("focus: p from first '__gmon_start__' wraps to the last (0x34ec centered)", [][]byte{[]byte("/__gmon_start__\r"), []byte("p")}, func(out []byte, st int) {
		r, found := rowBytes(lastFrame(out), "000034e0")
		ok(t, "focus: p on '__gmon_start__' wraps to last", st == 0 && topAddr(out) == "00003430" && found && bytes.Contains(r, []byte("\x1b[47m")))
	})

	runCheck("focus: p without search is a silent no-op", [][]byte{[]byte("p")}, func(out []byte, st int) {
		ok(t, "focus: p without search no-op", st == 0 && topAddr(out) == "00000000" && !hasWhite(out) && errorText(out) == "")
	})

	runCheck("focus: 'p' stays typeable in SearchState (/p focuses first p at 0x482)", [][]byte{[]byte("/p\r")}, func(out []byte, st int) {
		r, found := rowBytes(lastFrame(out), "00000480")
		// next 'p' match (0x32c0) is below the window, so only the white focus shows
		ok(t, "focus: /p focuses first p", st == 0 && errorText(out) == "" && found && bytes.Contains(r, []byte("\x1b[47m70\x1b[49m")))
	})
}
