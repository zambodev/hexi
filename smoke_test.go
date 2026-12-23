package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestSmoke(t *testing.T) {
	setupFixtures(t)

	out, st := hexiRun(t, nil)
	ok(t, "smoke: q quits with exit 0", st == 0)
	ok(t, "smoke: renders a frame", frameCount(out) >= 1)
	ok(t, "smoke: first row is 00000000", topAddr(out) == "00000000")
	ok(t, "smoke: startup enters the alternate screen buffer", bytes.Contains(out[:24], []byte("\x1b[?1049h")))
	ok(t, "smoke: exit leaves the alt buffer and clears the main one",
		strings.HasSuffix(string(out), "\x1b[?25h\x1b[?1049l\x1b[2J\x1b[3J\x1b[H"))

	_, st = hexiRunStartup(t, "/nonexistent/definitely/not/here")
	ok(t, "smoke: missing file exits non-zero", st != 0)
}
