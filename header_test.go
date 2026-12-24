package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The fixed header row labels every pane; the -r endianness readout carries
// each row's reversed bytes (with both panes' highlights) under its own label,
// only with the flag on and the full line fitting the width.
func TestHeader(t *testing.T) {
	setupFixtures(t)

	headerPrefix := []byte("ADDRESS     HEX") // ADDRESS padded to 8 cols + 4-col gap, then HEX
	t.Run("header: present at top of every frame", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte(":")})
		frame := lastFrame(out)
		ok(t, "header: ':' frame keeps header + command line",
			st == 0 && bytes.HasPrefix(frame, headerPrefix) && errorText(out) == "")

		out, st = hexiRun(t, nil) // fresh session, Normal state
		frame = lastFrame(out)
		ok(t, "header: startup frame starts with labels",
			st == 0 && bytes.HasPrefix(frame, headerPrefix) &&
				bytes.Contains(frame, []byte("ASCII")) && topAddr(out) == "00000000")
	})

	t.Run("header: -r gates the readout column", func(t *testing.T) {
		out, st := hexiRunCfg(t, runConfig{cols: 120}, nil) // wide, but no flag
		frame := lastFrame(out)
		ok(t, "header: without -r width alone never shows the readout",
			st == 0 && bytes.HasPrefix(frame, headerPrefix) &&
				!bytes.Contains(frame, []byte("  "+endianLabel)) &&
				!bytes.Contains(frame, []byte("464c457f")))

		out, st = hexiRunCfg(t, runConfig{cols: 103, reverse: true}, nil) // one col short of the gate (addrW+96)
		frame = lastFrame(out)
		ok(t, "header: -r at cols=103 still hides the readout",
			st == 0 && !bytes.Contains(frame, []byte("  "+endianLabel)))

		out, st = hexiRunCfg(t, runConfig{cols: 104, reverse: true}, nil) // exactly the full line width
		frame = lastFrame(out)
		ok(t, "header: -r at cols=104 shows endian label + readout",
			st == 0 && bytes.Contains(frame, []byte("  "+endianLabel)) &&
				bytes.Contains(frame, []byte("00010102 464c457f")))
	})

	t.Run("readout: highlights mirror both panes in the column", func(t *testing.T) {
		// search hit on the ELF magic (offsets 0-3, focused span covers all four):
		// the readout shows them reversed as its LAST group, so a white-bg SGR
		// directly before that text can only come from the readout's own state machine.
		out, st := hexiRunCfg(t, runConfig{cols: 120, reverse: true}, [][]byte{[]byte("/0x7f454c46\r")})
		frame := lastFrame(out)
		ok(t, "readout: focused match paints white bg on the column's word",
			st == 0 && topAddr(out) == "00000000" && errorText(out) == "" &&
				bytes.Contains(frame, []byte("\x1b[47m464c457f")))

		// :w over offsets 12-15 (value 0x2a2a2a2a): the readout's FIRST group is
		// those bytes reversed — yellow fg opens exactly there and, like the hex
		// pane, carries across the separator to close at the next changed-free byte.
		out, st = hexiRunCfg(t, runConfig{path: fixSaved, cols: 120, reverse: true},
			[][]byte{[]byte(":w 0xc 0x2a2a2a2a 0x4\r")})
		frame = lastFrame(out)
		pane, found := rowBytes(frame, "00000000")
		ok(t, "readout: changed bytes paint yellow fg on the column's word",
			st == 0 && found && errorText(out) == "" &&
				strings.HasSuffix(string(pane), "\x1b[33m2a2a2a2a \x1b[39m00000000 00010102 464c457f"))
	})

	t.Run("readout: every visible row carries its reversed line", func(t *testing.T) {
		out, st := hexiRunCfg(t, runConfig{cols: 120, reverse: true}, nil)
		frame := lastFrame(out)
		pane, found := rowBytes(frame, "00000000")
		ok(t, "readout: top row shows its full reversed line",
			st == 0 && found && strings.Contains(string(pane), ".ELF") &&
				strings.HasSuffix(string(pane), "  00000000 00000000 00010102 464c457f"))

		out, st = hexiRunCfg(t, runConfig{cols: 120, reverse: true}, [][]byte{[]byte("j")})
		frame = lastFrame(out)
		pane, found = rowBytes(frame, "00000010") // next screenful's top row has its own word
		ok(t, "readout: follows the scroll to every row", st == 0 && topAddr(out) == "00000010" &&
			found && strings.HasSuffix(string(pane), "  00000000 00001060 00000001 003e0003"))
	})

	t.Run("readout: clamps to remaining bytes near EOF", func(t *testing.T) {
		short := filepath.Join(os.TempDir(), "hexi_suite_hdrshort.bin")
		if err := os.WriteFile(short, rangeBytes(19), 0o644); err != nil { // last row = 3 bytes
			t.Fatal(err)
		}
		out, st := hexiRunCfg(t, runConfig{path: short, cols: 120, reverse: true}, [][]byte{[]byte(":0x17\r")})
		frame := lastFrame(out)
		// whole file fits; centering clamps offset to 0. The row still carries its
		// :0x flash close (\x1b[27m) — expiry itself is pinned by TestGotoFlash.
		pane, found := rowBytes(frame, "00000010")
		ok(t, "readout: partial word near EOF", st == 0 && topAddr(out) == "00000000" &&
			found && strings.HasSuffix(string(pane), "  121110\x1b[27m"))
	})
}
