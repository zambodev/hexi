package main

import (
	"bytes"
	"math/rand"
	"strconv"
	"testing"
	"time"
)

// Ported from tests/test_fuzz.py — seeded random-input fuzz: no panics, clean
// exits. Note: Python seeded its own `random` module; Go's math/rand produces a
// different concrete keystroke stream for the same seed, so this is structural
// parity (same shapes/counts/invariants), not byte-identical sequences — the
// suite only ever asserts "no panic + exit 0" anyway.
func TestFuzz(t *testing.T) {
	setupFixtures(t)

	rng := rand.New(rand.NewSource(42)) // reproducible Go-side seed
	pool := [][]byte{
		[]byte("a"), []byte("b"), []byte("x"), []byte("z"), []byte("0"), []byte("1"),
		[]byte(" "), []byte(":"), []byte("/"), []byte("w"), []byte("s"), []byte("q"),
		[]byte("n"), []byte("p"), []byte("\r"), {0x1b}, {0x1b, '[', 'A'}, {0x1b, '[', 'B'},
		{0x1b, '[', 'C'}, {0x1b, '[', 'D'}, {0x1b, '[', '3', '~'}, {0x7f}, {0x08}, {'\t'},
		{0x00}, {0x0c}, {0xff}, {0x80},
	}

	// batches: each element is 1..spread tokens coalesced into ONE write, so the
	// app sees multi-byte reads (escape-sequence look-ahead paths included)
	batches := func(n, spread int) [][]byte {
		out := make([][]byte, n)
		for i := range out {
			var b []byte
			k := rng.Intn(spread) + 1 // Python randint(1, spread): inclusive both ends
			for j := 0; j < k; j++ {
				b = append(b, pool[rng.Intn(len(pool))]...)
			}
			out[i] = b
		}
		return out
	}

	// Invariants: no panic/goroutine dump, clean exit 0. (A session may quit
	// early if the fuzz presses `q` in Normal state — that is legitimate, so
	// frame counts are not enforced here.)
	t.Run("fuzz: 60 seeded sessions x 25 coalesced keys (no panic, exit 0)", func(t *testing.T) {
		const sessions = 60
		var bad []string
		for i := range sessions {
			out, st := hexiRunCfg(t, runConfig{quiet: 30 * time.Millisecond}, batches(25, 3))
			if bytes.Contains(out, []byte("panic:")) || bytes.Contains(out, []byte("goroutine")) || st != 0 {
				bad = append(bad, strconv.Itoa(i)+"/"+strconv.Itoa(st))
			}
		}
		ok(t, "fuzz: 60 seeded sessions x 25 coalesced keys (no panic, exit 0)", len(bad) == 0)
		if len(bad) > 5 {
			bad = bad[:5] // parity: Python printed the first 5 offenders
		}
		t.Logf("bad sessions: %v", bad)
	})

	t.Run("fuzz: chaos session (300 batches x 1-6 keys) on small file", func(t *testing.T) {
		out, st := hexiRunCfg(t, runConfig{path: fixSmall, quiet: 20 * time.Millisecond}, batches(300, 6))
		ok(t, "fuzz: chaos session (300 batches x 1-6 keys) on small file",
			st == 0 && !bytes.Contains(out, []byte("panic:")) && !bytes.Contains(out, []byte("goroutine")))
	})
}
