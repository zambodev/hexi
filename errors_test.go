package main

import (
	"strconv"
	"strings"
	"testing"
)

// Ported from tests/test_errors.py — every command-bar error message and dismissal.
func TestErrors(t *testing.T) {
	setupFixtures(t)

	// Python: "[" + " ".join(str(b) for b in b"zzzznomatch") + "] not found"
	nm := []byte("zzzznomatch")
	parts := make([]string, len(nm))
	for i, b := range nm {
		parts[i] = strconv.Itoa(int(b))
	}
	notFound := "[" + strings.Join(parts, " ") + "] not found"

	cases := []struct {
		name     string
		keys     [][]byte
		expected string
		path     string
	}{
		{"error: bare ':'", [][]byte{[]byte(":\r")}, "no command", ""},
		{"error: unknown command :xyz", [][]byte{[]byte(":xyz\r")}, "unknown command: xyz", ""},
		{"error: unknown command :100", [][]byte{[]byte(":100\r")}, "unknown command: 100", ""},
		{"error: removed :write", [][]byte{[]byte(":write\r")}, "unknown command: write", ""},
		{"error: removed :save", [][]byte{[]byte(":save\r")}, "unknown command: save", ""},
		{"error: ': foo' -> unknown command: foo (Fields quirk)", [][]byte{[]byte(": foo\r")}, "unknown command: foo", ""},
		{"error: :w too few args", [][]byte{[]byte(":w 0x1 0x2\r")}, "usage: w <0x-addr> <0x-value> <0x-size> in hex", ""},
		{"error: :w address missing 0x", [][]byte{[]byte(":w 100 0xab 0x2\r")}, "address requires 0x prefix: 100", ""},
		{"error: :w value missing 0x", [][]byte{[]byte(":w 0x100 ab 0x2\r")}, "value requires 0x prefix: ab", ""},
		{"error: :w size missing 0x", [][]byte{[]byte(":w 0x100 0xab 2\r")}, "size requires 0x prefix: 2", ""},
		{"error: :w invalid hex address", [][]byte{[]byte(":w 0xzz 0xab 0x2\r")}, `invalid address: strconv.ParseInt: parsing "zz": invalid syntax`, ""},
		{"error: :w out of bounds", [][]byte{[]byte(":w 0xdeaddead 0x1 0x1\r")}, "write out of bounds", ""},
		{"error: :w negative size", [][]byte{[]byte(":w 0x0 0x1 0x-1\r")}, "write out of bounds", ""},
		{"error: :w negative address", [][]byte{[]byte(":w 0x-1 0x1 0x1\r")}, "write out of bounds", ""},
		{"error: :w int64 overflow", [][]byte{[]byte(":w 0x7fffffffffffffff 0x1 0x2\r")}, "write out of bounds", ""},
		{"error: :w size > 8 (fill buffer)", [][]byte{[]byte(":w 0x0 0x1 0x10\r")}, "size too large: max 8 bytes", ""},
		{"error: goto bare :0x", [][]byte{[]byte(":0x\r")}, `invalid address: strconv.ParseInt: parsing "": invalid syntax`, ""},
		{"error: goto negative", [][]byte{[]byte(":0x-5\r")}, "address out of bounds: 0x-5", ""},
		{"error: search bare '/'", [][]byte{[]byte("/\r")}, "no keyword", ""},
		{"error: search invalid hex", [][]byte{[]byte("/0xzz\r")}, `invalid hex keyword: "0xzz"`, ""},
		{"error: search odd-length hex", [][]byte{[]byte("/0xabc\r")}, `invalid hex keyword: "0xabc"`, ""},
		// regression: bare /0x decodes to an EMPTY keyword; Search(data, []) would
		// loop forever (bytes.Index always returns 0) — fuzz found this
		{"error: search bare /0x (empty keyword hang)", [][]byte{[]byte("/0x\r")}, `invalid hex keyword: "0x"`, ""},
		{"error: search not found (%v on []byte quirk)", [][]byte{[]byte("/zzzznomatch\r")}, notFound, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { expectError(t, c.name, runConfig{path: c.path}, c.keys, c.expected) })
	}

	// goto past EOF on a 40-byte file: row start 0x30 (48) holds no data.
	// NOTE: :0x20 used to error too (maxOffset was len-17); it is now accepted —
	// the final-row regression check lives in test_bugfixes.go
	t.Run("error: goto past EOF on small file", func(t *testing.T) {
		expectError(t, "error: goto past EOF on small file", runConfig{path: fixSmall}, [][]byte{[]byte(":0x30\r")}, "address out of bounds: 0x30")
	})

	// any keypress dismisses the error (and is consumed); the next key works
	out, st := hexiRun(t, [][]byte{[]byte(":xyz\r"), []byte("j"), []byte("j")})
	ok(t, "error: dismissed by keypress, then scroll works",
		st == 0 && !errorInLastFrame(out) && topAddr(out) == "00000010")
}
