package main

import (
	"bytes"
	"testing"
)

// The loop wakes on SIGWINCH and repaints with fresh dimensions — no keypress,
// no watcher event in sight.
func TestResize(t *testing.T) {
	setupFixtures(t)

	t.Run("resize: widening terminal grows the readout column back in", func(t *testing.T) {
		saved := windowCols
		windowCols = 80 // spawn narrow, below the addrW+96 gate
		defer func() { windowCols = saved }()
		s := spawnPty(t, []string{"-r", fixBase}, true) // flag on: only width gates repaints here
		s.drainIn(initialRenderWait, defaultQuietGap)

		ok(t, "resize: 80-col startup shows no readout",
			!bytes.Contains(lastFrame(s.snapshot()), []byte("  "+endianLabel)))

		mark := s.buf.Len()
		resizePty(t, s, 120, windowRows) // NO keys sent — repaint must be signal-driven
		s.drainIn(initialRenderWait, defaultQuietGap)
		tail := s.snapshot()[mark:]
		ok(t, "resize: widened repaint carries label + readout", frameCount(tail) >= 1 &&
			bytes.Contains(lastFrame(tail), []byte("  "+endianLabel)) &&
			bytes.Contains(tail, []byte("00010102 464c457f")))

		mark = s.buf.Len()
		resizePty(t, s, 80, windowRows) // back below the gate
		s.drainIn(initialRenderWait, defaultQuietGap)
		tail = s.snapshot()[mark:]
		ok(t, "resize: narrowing repaint drops the readout again", frameCount(tail) >= 1 &&
			!bytes.Contains(lastFrame(tail), []byte("  "+endianLabel)))

		code := s.quitHexi(t)
		ok(t, "resize: session exits cleanly after resizes", code == 0)
	})

	t.Run("resize: taller terminal shows more rows", func(t *testing.T) {
		savedRows := windowRows
		windowRows = 10 // spawn short
		defer func() { windowRows = savedRows }()
		s := spawnPty(t, []string{fixBase}, true)
		s.drainIn(initialRenderWait, defaultQuietGap)

		ok(t, "resize: 10-row startup draws 9 data rows", len(reTopAddr.FindAll(lastFrame(s.snapshot()), -1)) == 9)

		mark := s.buf.Len()
		resizePty(t, s, windowCols, 24) // no keys — height repaint is signal-driven too
		s.drainIn(initialRenderWait, defaultQuietGap)
		tail := s.snapshot()[mark:]
		ok(t, "resize: taller repaint shows 23 data rows", frameCount(tail) >= 1 &&
			len(reTopAddr.FindAll(lastFrame(tail), -1)) == 23)

		mark = s.buf.Len()
		resizePty(t, s, windowCols, 5) // shrink hard; header-only page must not break anything
		s.drainIn(initialRenderWait, defaultQuietGap)
		tail = s.snapshot()[mark:]
		ok(t, "resize: shrinking to rows=5 keeps the header", frameCount(tail) >= 1 &&
			bytes.HasPrefix(lastFrame(tail), []byte(headerLabel)))

		code := s.quitHexi(t)
		ok(t, "resize: session survives extreme shrink", code == 0)
	})
}
