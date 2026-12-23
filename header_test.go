package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The fixed header row labels every pane; the endianness readout sits on the
// first data row under its own label when the full line fits the width.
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

	t.Run("header: narrow terminal hides the readout column", func(t *testing.T) {
		out, st := hexiRunCfg(t, runConfig{cols: 85}, nil) // well short of the gate
		frame := lastFrame(out)
		ok(t, "header: cols=85 shows no endian label or readout",
			st == 0 && bytes.HasPrefix(frame, headerPrefix) &&
				!bytes.Contains(frame, []byte("  "+endianLabel)) &&
				!bytes.Contains(frame, []byte("464c457f")))

		out, st = hexiRunCfg(t, runConfig{cols: 103}, nil) // one col short of the gate (addrW+96)
		frame = lastFrame(out)
		ok(t, "header: cols=103 still hides the readout",
			st == 0 && !bytes.Contains(frame, []byte("  "+endianLabel)))

		out, st = hexiRunCfg(t, runConfig{cols: 104}, nil) // exactly the full line width
		frame = lastFrame(out)
		ok(t, "header: cols=104 shows endian label + readout",
			st == 0 && bytes.Contains(frame, []byte("  "+endianLabel)) &&
				bytes.Contains(frame, []byte("00010102 464c457f")))
	})

	t.Run("readout: every visible row carries its reversed line", func(t *testing.T) {
		out, st := hexiRunCfg(t, runConfig{cols: 120}, nil)
		frame := lastFrame(out)
		pane, found := rowBytes(frame, "00000000")
		ok(t, "readout: top row shows its full reversed line",
			st == 0 && found && strings.Contains(string(pane), ".ELF") &&
				strings.HasSuffix(string(pane), "  00000000 00000000 00010102 464c457f"))

		out, st = hexiRunCfg(t, runConfig{cols: 120}, [][]byte{[]byte("j")})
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
		out, st := hexiRunCfg(t, runConfig{path: short, cols: 120}, [][]byte{[]byte(":0x17\r")})
		frame := lastFrame(out)
		pane, found := rowBytes(frame, "00000010")
		ok(t, "readout: partial word near EOF", st == 0 && topAddr(out) == "00000010" &&
			found && strings.HasSuffix(string(pane), "  121110"))
	})
}
