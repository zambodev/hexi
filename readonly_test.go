package main

import (
	"bytes"
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

// Unwritable files still open for browsing; :w is refused. Skips under root.
func TestReadonly(t *testing.T) {
	setupFixtures(t)

	if !writeDenied() {
		t.Skipf("writes to %s are not denied (root?)", fixRO)
	}

	// opens and renders normally despite mode 0444
	out, st := hexiRunOn(t, fixRO, nil)
	ok(t, "readonly: read-only file opens and renders",
		st == 0 && topAddr(out) == "00000000" && errorText(out) == "")

	// :w is refused up front — even before operand parsing (bare `:w` gets the
	// same error, not the usage message)
	expectError(t, "readonly: bare :w reports read only file", runConfig{path: fixRO}, [][]byte{[]byte(":w\r")}, "read only file")
	expectError(t, "readonly: :w with operands reports read only file", runConfig{path: fixRO}, [][]byte{[]byte(":w 0x0 0xaa 0x1\r")}, "read only file")

	// and nothing was written: the fixture still holds its original bytes
	got, err := os.ReadFile(fixRO)
	if err != nil {
		t.Fatalf("read RO fixture: %v", err)
	}
	ok(t, "readonly: refused :w left the file untouched", bytes.Equal(got, rangeBytes(64)))
}

// writeDenied reports whether opening the RO fixture for writing actually fails here.
func writeDenied() bool {
	fd, err := unix.Open(fixRO, unix.O_WRONLY, 0)
	if err != nil {
		return true // denied
	}
	unix.Close(fd)
	return false
}
