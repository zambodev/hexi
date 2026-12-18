package main

import "testing"

// Ported from tests/test_smoke.py — startup render, quit, missing-file exit.
func TestSmoke(t *testing.T) {
	setupFixtures(t)

	out, st := hexiRun(t, nil)
	ok(t, "smoke: q quits with exit 0", st == 0)
	ok(t, "smoke: renders a frame", frameCount(out) >= 1)
	ok(t, "smoke: first row is 00000000", topAddr(out) == "00000000")

	_, st = hexiRunStartup(t, "/nonexistent/definitely/not/here")
	ok(t, "smoke: missing file exits non-zero", st != 0)
}
