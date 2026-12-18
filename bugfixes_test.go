package main

import (
	"bytes"
	"testing"
)

// Ported from tests/test_bugfixes.py — CLI usage, inert high bytes, signed
// operands, Ctrl-C handling.
func TestBugfixes(t *testing.T) {
	setupFixtures(t)

	// B1: no file argument -> usage on stderr, exit 1, no panic
	t.Run("bugfix: no-arg prints usage and exits 1 (no panic)", func(t *testing.T) {
		_, stderr, code := hexiCLI(t)
		ok(t, "bugfix: no-arg prints usage and exits 1 (no panic)",
			code == 1 && bytes.Contains(stderr, []byte("usage")) && !bytes.Contains(stderr, []byte("panic")))
	})

	// B2: raw bytes 0x80-0x84 are inert (used to dispatch as keyUp..keyDelete)
	t.Run("bugfix: high bytes 0x81-0x84 cause no phantom motion", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{{0x81}, {0x82}, {0x83}, {0x84}})
		ok(t, "bugfix: high bytes 0x81-0x84 cause no phantom motion", st == 0 && topAddr(out) == "00000000")
	})

	// B2: high bytes stay untypeable (deliberate) — /é still yields no keyword
	expectError(t, "bugfix: high bytes not inserted (/\xc3\xa9 -> no keyword)", runConfig{}, [][]byte{[]byte("/\xc3\xa9\r")}, "no keyword")

	// B3: signed value operands are rejected
	expectError(t, "bugfix: :w negative value rejected", runConfig{}, [][]byte{[]byte(":w 0x0 0x-1 0x2\r")}, "value must be non-negative: 0x-1")
	expectError(t, "bugfix: :w positive-signed value rejected", runConfig{}, [][]byte{[]byte(":w 0x0 0x+5 0x1\r")}, "value must be non-negative: 0x+5")

	// B4: Ctrl-C quits from Normal state (no trailing q needed)
	t.Run("bugfix: Ctrl-C quits from Normal", func(t *testing.T) {
		ok(t, "bugfix: Ctrl-C quits from Normal", hexiRunSingle(t, [][]byte{{0x03}}) == 0)
	})

	// B4: Ctrl-C cancels the mode in Command state ('j' then scrolls)
	t.Run("bugfix: Ctrl-C cancels Command state (j scrolls after)", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{{':'}, {0x03}, []byte("j")})
		ok(t, "bugfix: Ctrl-C cancels Command state (j scrolls after)", st == 0 && !errorInLastFrame(out) && topAddr(out) == "00000010")
	})

	// B4: Ctrl-C cancels the mode in Search state
	t.Run("bugfix: Ctrl-C cancels Search state (j scrolls after)", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{{'/'}, {0x03}, []byte("j")})
		ok(t, "bugfix: Ctrl-C cancels Search state (j scrolls after)", st == 0 && !errorInLastFrame(out) && topAddr(out) == "00000010")
	})

	// B5: goto reached the final row (maxOffset was len-17, one byte short of a
	// full row): rows whose start is the last data-containing row must be accepted
	t.Run("bugfix: goto accepts final partial row (:0x20 on 40B)", func(t *testing.T) {
		out, st := hexiRunOn(t, fixSmall, [][]byte{[]byte(":0x20\r")}) // partial final row of a 40-byte file
		ok(t, "bugfix: goto accepts final partial row (:0x20 on 40B)", st == 0 && topAddr(out) == "00000020" && errorText(out) == "")
	})
	t.Run("bugfix: goto accepts final full row (:0x10 on 32B)", func(t *testing.T) {
		out, st := hexiRunOn(t, fixGT32, [][]byte{[]byte(":0x10\r")}) // last FULL row of a size%16==0 file
		ok(t, "bugfix: goto accepts final full row (:0x10 on 32B)", st == 0 && topAddr(out) == "00000010" && errorText(out) == "")
	})
}
