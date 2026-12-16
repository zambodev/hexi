package main

// Rendering benchmarks and byte-exactness golden tests for dumpPage.
//
// Run the benchmarks (no TTY needed — they call dumpPage directly):
//   go test -run '^$' -bench . -benchtime=0.3s
// The golden tests run with plain `go test ./...` or via run_all-style CI:
//   go test -run TestDumpPageMatchesReference
//
// referenceDump below is a verbatim transcription of the old fmt.Printf-based
// page renderer (the code PrintChunk used before dumpPage existed). It serves
// two purposes:
//  1. Golden tests prove dumpPage's output is byte-identical to it, in every
//     editor state (plain, highlighted, error line, command line, empty data).
//  2. Benchmarked side by side with dumpPage, it measures what the old path
//     cost: fmt formatting CPU plus one Write per Printf — which in production
//     was one unbuffered syscall each (~6–8k syscalls trickling out per
//     64-row frame after \x1b[2J had already cleared the screen: the flicker).

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
)

// referenceDump reproduces the pre-dumpPage renderer exactly. Every Fprintf
// call here corresponds to one fmt.Printf in the old code = one write syscall.
func referenceDump(w io.Writer, e *Editor, height int) {
	termHeight := height
	maxLines := height
	if e.state != NormalState {
		maxLines--
	}

	fmt.Fprint(w, "\x1b[2J\x1b[H")

	colorOffset := e.offset
	addr := e.offset
	phys := int64(e.offset) + e.base // address column: physical in memory mode

	for chunk := range slices.Chunk(e.data[e.offset:], 16) {
		if maxLines <= 0 {
			break
		}

		fmt.Fprintf(w, "%08x    ", phys)
		// bg state machine: 0 = none, 41 = red (match), 47 = white (current
		// match, overrides red; only while the address is still a match)
		bg, yellowFg := 0, false
		for idx, sub := range chunk {
			if idx > 0 && idx%4 == 0 {
				if bg != 0 {
					fmt.Fprint(w, "\x1b[49m")
					bg = 0
				}
				fmt.Fprint(w, " ")
			}
			want := 0
			if e.session.search[colorOffset] {
				want = 41
				if e.session.focused(colorOffset) {
					want = 47
				}
			}
			if want != bg {
				switch want {
				case 47:
					fmt.Fprint(w, "\x1b[47m")
				case 41:
					fmt.Fprint(w, "\x1b[41m")
				default:
					fmt.Fprint(w, "\x1b[49m")
				}
				bg = want
			}

			if _, ok := e.session.changed[colorOffset]; ok {
				if !yellowFg {
					fmt.Fprint(w, "\x1b[33m")
					yellowFg = true
				}
			} else if yellowFg {
				fmt.Fprint(w, "\x1b[39m")
				yellowFg = false
			}

			fmt.Fprintf(w, "%02x", sub)

			colorOffset++
		}
		if bg != 0 {
			fmt.Fprint(w, "\x1b[49m")
		}
		if yellowFg {
			fmt.Fprint(w, "\x1b[39m")
		}
		fmt.Fprint(w, "    ")
		abg, ayellowFg := 0, false
		for idx, sub := range chunk {
			want := 0
			if e.session.search[addr+idx] {
				want = 41
				if e.session.focused(addr + idx) {
					want = 47
				}
			}
			if want != abg {
				switch want {
				case 47:
					fmt.Fprint(w, "\x1b[47m")
				case 41:
					fmt.Fprint(w, "\x1b[41m")
				default:
					fmt.Fprint(w, "\x1b[49m")
				}
				abg = want
			}

			if _, ok := e.session.changed[addr+idx]; ok {
				if !ayellowFg {
					fmt.Fprint(w, "\x1b[33m")
					ayellowFg = true
				}
			} else if ayellowFg {
				fmt.Fprint(w, "\x1b[39m")
				ayellowFg = false
			}

			if sub >= 32 && sub <= 127 {
				fmt.Fprintf(w, "%c", sub)
			} else {
				fmt.Fprint(w, ".")
			}
		}
		if abg != 0 {
			fmt.Fprint(w, "\x1b[49m")
		}
		if ayellowFg {
			fmt.Fprint(w, "\x1b[39m")
		}
		fmt.Fprint(w, "\r")

		if maxLines > 1 {
			fmt.Fprint(w, "\n")
		}

		maxLines--
		addr += 16
		phys += 16
	}

	if e.state != NormalState {
		if e.state == ErrorState {
			fmt.Fprintf(w, "\x1b[%d;1H\x1b[31m! %s\x1b[39m", termHeight, e.cmdBuff)
		} else {
			fmt.Fprintf(w, "\x1b[%d;1H%s", termHeight, e.cmdBuff)
			// reposition the cursor if it sits inside the buffer
			if e.cursor < len(e.cmdBuff) {
				fmt.Fprintf(w, "\x1b[%dD", len(e.cmdBuff)-e.cursor)
			}
		}
	}
}

// countingWriter drops everything but counts bytes and Write calls (≈ Printf
// calls in the old renderer = syscalls per frame).
type countingWriter struct {
	bytes  int
	writes int
}

func (c *countingWriter) Write(p []byte) (int, error) {
	c.bytes += len(p)
	c.writes++
	return len(p), nil
}

// benchData builds deterministic fill bytes mixing printable and non-printable
// values so the ASCII pane exercises both branches.
func benchData(size int) []byte {
	d := make([]byte, size)
	for i := range d {
		d[i] = byte(i*31 + (i >> 5))
	}
	return d
}

var sharedData = benchData(1 << 16) // bigger than any rendered page

const benchOffset = 0x1A40 // mid-file, so the address column shows real values

// applyHitRuns marks runLen-byte search hits every `period` bytes over [from,to),
// plus a white focus span on the first run — worst-case SGR toggle pattern for
// the bg state machine. (matches stays unset: rendering never reads it.)
func applyHitRuns(e *Editor, from, to, runLen, period int) {
	if from+runLen > to {
		return
	}
	for a := from; a+runLen <= to; a += period {
		for i := range runLen {
			e.session.search[a+i] = true
		}
	}
	e.session.focus = from
	e.session.focusLen = runLen
}

// applyChanged marks every `every`-th byte in [from,to) as :w-written — every=2
// toggles yellow on every single byte, the worst case for the fg state machine.
func applyChanged(e *Editor, data []byte, from, to, every int) {
	for a := from; a < to; a += every {
		e.session.changed[a] = data[a]
	}
}

// benchEditor builds an editor parked at benchOffset with the scenario applied.
func benchEditor(setup func(e *Editor)) *Editor {
	e := newEditor("bench", sharedData)
	e.offset = benchOffset
	if setup != nil {
		setup(e)
	}
	return e
}

var (
	scenPlain  = func(*Editor) {}
	scenSearch = func(e *Editor) { applyHitRuns(e, benchOffset, benchOffset+64*16, 3, 8) }
	scenChg    = func(e *Editor) { applyChanged(e, sharedData, benchOffset, benchOffset+64*16, 2) }
	scenMixed  = func(e *Editor) {
		applyHitRuns(e, benchOffset, benchOffset+64*16, 4, 8)
		applyChanged(e, sharedData, benchOffset, benchOffset+64*16, 4)
	}
)

// BenchmarkDumpPage benchmarks the current renderer: full page into a reused
// buffer (the production shape — PrintChunk then does ONE os.Stdout.Write).
func BenchmarkDumpPage(b *testing.B) {
	for _, tc := range []struct {
		name   string
		height int
		setup  func(*Editor)
	}{
		{"plain/64", 64, scenPlain},
		{"search/64", 64, scenSearch},
		{"changed/64", 64, scenChg},
		{"mixed/64", 64, scenMixed},
		{"plain/24", 24, scenPlain},
		{"mixed/24", 24, scenMixed},
	} {
		b.Run(tc.name, func(b *testing.B) {
			e := benchEditor(tc.setup)
			buf := make([]byte, 0, 1<<16) // warm capacity, like renderBuf after the first frame
			total := 0
			b.ReportAllocs()
			for range b.N {
				buf = dumpPage(buf[:0], e, tc.height)
				total += len(buf)
			}
			b.ReportMetric(float64(total)/float64(b.N), "B/frame")
		})
	}
}

// BenchmarkReference benchmarks the old fmt.Printf renderer shape (into a
// counting sink): reports syscalls-equivalent writes per frame alongside bytes.
func BenchmarkReference(b *testing.B) {
	for _, tc := range []struct {
		name   string
		height int
		setup  func(*Editor)
	}{
		{"plain/64", 64, scenPlain},
		{"search/64", 64, scenSearch},
		{"changed/64", 64, scenChg},
		{"mixed/64", 64, scenMixed},
	} {
		b.Run(tc.name, func(b *testing.B) {
			e := benchEditor(tc.setup)
			var cw countingWriter
			totalWrites, totalBytes := 0, 0
			b.ReportAllocs()
			for range b.N {
				cw = countingWriter{}
				referenceDump(&cw, e, tc.height)
				totalWrites += cw.writes
				totalBytes += cw.bytes
			}
			n := float64(b.N)
			b.ReportMetric(float64(totalWrites)/n, "writes/frame")
			b.ReportMetric(float64(totalBytes)/n, "B/frame")
		})
	}
}

// TestDumpPageMatchesReference proves dumpPage is byte-identical to the old
// renderer across editor states — the refactor must not shift a single byte.
func TestDumpPageMatchesReference(t *testing.T) {
	golden := benchData(2048) // 128 rows: taller than every test page below

	cases := []struct {
		name   string
		data   []byte // nil = golden fixture
		height int
		setup  func(e *Editor)
	}{
		{"plain", nil, 6, nil},
		{"page_taller_than_data", nil, 200, nil}, // chunks run out before `lines` does
		{"mixed_highlight", nil, 5, func(e *Editor) {
			applyHitRuns(e, e.offset+32, e.offset+5*16, 4, 8)
			applyChanged(e, golden, e.offset, e.offset+5*16, 2)
		}},
		{"error_line_cursor_back", nil, 4, func(e *Editor) {
			e.state = ErrorState
			e.cmdBuff = append(e.cmdBuff, "! write out of bounds"...)
			e.cursor = 0 // submitCommand leaves the cursor at 0 → exercises the D-back branch
		}},
		{"command_mid_buffer", nil, 4, func(e *Editor) {
			e.state = CommandState
			e.cmdBuff = append(e.cmdBuff, ":w 0x100"...)
			e.cursor = 5 // mid-buffer → cursor-back sequence emitted
		}},
		{"command_cursor_end", nil, 4, func(e *Editor) {
			e.state = SearchState
			e.cmdBuff = append(e.cmdBuff, "/abc"...)
			e.cursor = len(e.cmdBuff) // at end → no D sequence
		}},
		{"empty_data", []byte{}, 3, nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := golden
			if tc.data != nil {
				data = tc.data
			}
			e := newEditor("golden", data)
			e.offset = min(64, e.maxOffset) // non-zero offset, row-aligned-ish
			if tc.setup != nil {
				tc.setup(e)
			}

			buf := dumpPage(make([]byte, 0, 1<<12), e, tc.height)

			var sb strings.Builder
			referenceDump(&sb, e, tc.height)

			if string(buf) != sb.String() {
				got, want := string(buf), sb.String()
				i := 0
				for i < min(len(got), len(want)) && got[i] == want[i] {
					i++
				}
				lo := max(0, i-24)
				t.Errorf("output differs at byte %d\n got:  ...%q...\n want: ...%q...",
					i, got[lo:min(len(got), i+24)], want[lo:min(len(want), i+24)])
			}
		})
	}
}
