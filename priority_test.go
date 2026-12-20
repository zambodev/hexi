package main

import "testing"

// Ported from tests/test_priority.py — ':'/'/' priority from ErrorState, fill
// priority near EOF, and Ctrl-C from the error state.
func TestPriority(t *testing.T) {
	setupFixtures(t)

	// fill-priority: focusing a match near EOF scrolls just enough to fill
	// the screen instead of top-aligning (616 = 1000 - 24*16... hex 0x268)
	t.Run("fill: near-EOF focus fills screen (top 00000268, match visible)", func(t *testing.T) {
		out, st := hexiRunOn(t, fixEOF, [][]byte{[]byte("/ZZEOFMARK\r")})
		ok(t, "fill: near-EOF focus fills screen", st == 0 && topAddr(out) == "00000268" && hasWhite(out) && !errorInLastFrame(out))
	})

	// error state: ':' switches straight into Command mode
	t.Run("priority: ':' from error enters Command (goto 0x20 works)", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte(":xyz\r"), []byte(":0x20\r")})
		ok(t, "priority: ':' from error enters Command", st == 0 && topAddr(out) == "00000020" && !errorInLastFrame(out))
	})

	// error state: '/' switches straight into Search mode
	t.Run("priority: '/' from error enters Search (search runs)", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte(":xyz\r"), []byte("/printf\r")})
		ok(t, "priority: '/' from error enters Search", st == 0 && hasWhite(out) && !errorInLastFrame(out))
	})

	// error state: Ctrl-C quits immediately (no trailing q needed)
	t.Run("priority: Ctrl-C from error quits", func(t *testing.T) {
		ok(t, "priority: Ctrl-C from error quits", hexiRunSingle(t, [][]byte{[]byte(":xyz\r"), []byte("\x03")}) == 0)
	})
}
