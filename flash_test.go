package main

import (
	"bytes"
	"testing"
	"time"
)

// The :0x goto flash: the target row renders whole-reversed (\x1b[7m ... \x1b[27m,
// per-byte search/changed highlights suppressed inside it) for one second after
// the goto lands, then plain rendering resumes. Checks are timing-based around
// flashDur (1 s): drain windows must leave room for the expiry frame to arrive.

// flashedRow returns the content between \x1b[7m and its \x1b[27m close in scope;
// ok is false when no open/close pair exists. Callers additionally count opens to
// prove a single flashed row per frame.
func flashedRow(scope []byte) ([]byte, bool) {
	open := bytes.Index(scope, sgrRev)
	if open < 0 {
		return nil, false
	}
	rest := scope[open+len(sgrRev):]
	end := bytes.Index(rest, sgrRevOff)
	if end < 0 {
		return nil, false
	}
	return rest[:end], true
}

func TestGotoFlash(t *testing.T) {
	setupFixtures(t)

	t.Run("flash: goto flashes the centered row, then it expires", func(t *testing.T) {
		s := spawnPty(t, []string{fixBase}, true)
		defer s.closeMaster()
		s.drainIn(initialRenderWait, defaultQuietGap) // startup frame at offset 0

		if err := s.write([]byte(":0x100\r")); err != nil {
			t.Fatalf("write: %v", err)
		}
		s.drainIn(keyWait, defaultQuietGap) // goto lands, flash frame renders
		frame := lastFrame(s.snapshot())
		line, found := flashedRow(frame)
		ok(t, "flash: row is reversed after goto", found && bytes.HasPrefix(line, []byte("00000100    ")) &&
			bytes.Count(frame, sgrRev) == 1) // flash marks the target row itself; exactly one flash

		s.drainIn(3*time.Second, 1500*time.Millisecond) // idle past the 1s expiry (gap > quiet ends the drain only after the expiry frame lands)
		frame = lastFrame(s.snapshot())
		_, stillFound := flashedRow(frame)
		ok(t, "flash: expires back to normal rendering", !stillFound && topAddr(s.snapshot()) == "00000050")

		_ = s.quitHexi(t)
	})

	t.Run("flash: suppresses search highlights inside its row", func(t *testing.T) {
		s := spawnPty(t, []string{fixBase}, true)
		defer s.closeMaster()
		s.drainIn(initialRenderWait, defaultQuietGap)

		for _, k := range [][]byte{[]byte("/Hello world!\r"), []byte(":0x2004\r")} {
			if err := s.write(k); err != nil {
				t.Fatalf("write: %v", err)
			}
			s.drainIn(keyWait, defaultQuietGap)
		}
		frame := lastFrame(s.snapshot())
		line, found := flashedRow(frame)
		// the goto re-centers on the already-focused match row (0x2004): white focus
		// and red hits inside it are suppressed for the flash's duration — frame is plain SGR-wise
		ok(t, "flash: white/red suppressed in flashed row", found && bytes.HasPrefix(line, []byte("00002000    ")) &&
			bytes.Count(frame, sgrRev) == 1 && !bytes.Contains(frame, sgrWhite) && !bytes.Contains(frame, sgrRed))

		_ = s.quitHexi(t)
	})

	t.Run("flash: a second goto moves the flash to its new row", func(t *testing.T) {
		s := spawnPty(t, []string{fixBase}, true)
		defer s.closeMaster()
		s.drainIn(initialRenderWait, defaultQuietGap)

		for _, k := range [][]byte{[]byte(":0x100\r"), []byte(":0x482\r")} {
			if err := s.write(k); err != nil {
				t.Fatalf("write: %v", err)
			}
			s.drainIn(keyWait, defaultQuietGap)
		}
		frame := lastFrame(s.snapshot())
		line, found := flashedRow(frame)
		ok(t, "flash: moves with the latest goto", found && bytes.HasPrefix(line, []byte("00000480    ")) &&
			bytes.Count(frame, sgrRev) == 1) // printf's row flashes; old flash gone

		_ = s.quitHexi(t)
	})
}
