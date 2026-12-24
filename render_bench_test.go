package main

// Rendering benchmarks and byte-exactness golden tests for dumpPage.
//
//   go test -run '^$' -bench . -benchtime=0.3s          # benchmarks, no TTY needed
//   go test -run TestDumpPageMatchesReference .        # golden test
//
// referenceDump below is a naive baseline renderer (one fmt.Fprint per cell/segment): the golden tests pin dumpPage's exact output against it in every editor state; the benchmarks measure both shapes side by side.

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
)

// referenceDump renders one page via individual Fprintf calls — one Write per call.
func referenceDump(w io.Writer, e *Editor, height, width int) {
	termHeight := height
	maxLines := dataRows(height)
	if e.state != NormalState {
		maxLines--
	}

	fmt.Fprint(w, "\x1b[2J\x1b[H")

	colorOffset := e.offset
	addr := e.offset
	phys := int64(e.offset) + e.base // address column: physical in memory mode

	addrW := max(8, len(fmt.Sprintf("%08x", phys)))
	showReadout := e.revEndian && addrW+4+35+4+16+2+35 <= width

	fmt.Fprintf(w, "%-*s", addrW, headerLabel)
	fmt.Fprint(w, "    HEX"+strings.Repeat(" ", 32))
	fmt.Fprint(w, "    ASCII"+strings.Repeat(" ", 11))
	if showReadout {
		fmt.Fprint(w, "  "+endianLabel)
	}
	fmt.Fprint(w, "\r")
	if maxLines > 0 {
		fmt.Fprint(w, "\n")
	}

	for chunk := range slices.Chunk(e.data[e.offset:], 16) {
		if maxLines <= 0 {
			break
		}

		flash := e.flashRow == addr
		if flash {
			fmt.Fprint(w, "\x1b[7m")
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
			if !flash && e.session.search[colorOffset] {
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

			if _, ok := e.session.changed[colorOffset]; ok && !flash {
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
			if !flash && e.session.search[addr+idx] {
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

			if _, ok := e.session.changed[addr+idx]; ok && !flash {
				if !ayellowFg {
					fmt.Fprint(w, "\x1b[33m")
					ayellowFg = true
				}
			} else if ayellowFg {
				fmt.Fprint(w, "\x1b[39m")
				ayellowFg = false
			}

			if sub >= 32 && sub < 127 {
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

		if showReadout {
			n := min(16, len(chunk)) // clamp the word near end of mapping
			var rev [16]byte
			for i, b := range chunk[:n] {
				rev[n-1-i] = b
			}
			fmt.Fprint(w, "  ")
			rbg, ryellowFg := 0, false
			for i := range n {
				if i > 0 && i%4 == 0 {
					if rbg != 0 {
						fmt.Fprint(w, "\x1b[49m")
						rbg = 0
					}
					fmt.Fprint(w, " ") // separator: close open backgrounds first
				}
				off := addr + n - 1 - i
				want := 0
				if !flash && e.session.search[off] {
					want = 41
					if e.session.focused(off) {
						want = 47
					}
				}
				if want != rbg {
					switch want {
					case 47:
						fmt.Fprint(w, "\x1b[47m")
					case 41:
						fmt.Fprint(w, "\x1b[41m")
					default:
						fmt.Fprint(w, "\x1b[49m")
					}
					rbg = want
				}

				if _, ok := e.session.changed[off]; ok && !flash {
					if !ryellowFg {
						fmt.Fprint(w, "\x1b[33m")
						ryellowFg = true
					}
				} else if ryellowFg {
					fmt.Fprint(w, "\x1b[39m")
					ryellowFg = false
				}

				fmt.Fprintf(w, "%02x", rev[i])
			}
			if rbg != 0 {
				fmt.Fprint(w, "\x1b[49m")
			}
			if ryellowFg {
				fmt.Fprint(w, "\x1b[39m")
			}
		}

		if flash {
			fmt.Fprint(w, "\x1b[27m")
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

// countingWriter drops everything but counts bytes and Write calls (= write syscalls).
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
const benchWidth = 80      // no TTY here: a plain narrow width keeps frames steady-state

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
				buf = dumpPage(buf[:0], e, tc.height, benchWidth)
				total += len(buf)
			}
			b.ReportMetric(float64(total)/float64(b.N), "B/frame")
		})
	}
}

// BenchmarkReference measures the naive baseline renderer: writes and bytes per frame.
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
				referenceDump(&cw, e, tc.height, benchWidth)
				totalWrites += cw.writes
				totalBytes += cw.bytes
			}
			n := float64(b.N)
			b.ReportMetric(float64(totalWrites)/n, "writes/frame")
			b.ReportMetric(float64(totalBytes)/n, "B/frame")
		})
	}
}

// TestDumpPageMatchesReference pins dumpPage's output byte-for-byte against referenceDump across editor states.
func TestDumpPageMatchesReference(t *testing.T) {
	golden := benchData(2048) // 128 rows: taller than every test page below

	cases := []struct {
		name   string
		data   []byte // nil = golden fixture
		height int
		width  int
		setup  func(e *Editor)
	}{
		{"plain", nil, 6, 80, nil},
		{"page_taller_than_data", nil, 200, 80, nil}, // chunks run out before `lines` does
		{"wide_readout", nil, 6, 200, func(e *Editor) {
			e.revEndian = true                                // -r enables the readout; width alone no longer does
			applyChanged(e, golden, e.offset, e.offset+16, 3) // yellow on the readout row's bytes
		}},
		{"wide_readout_no_flag", nil, 5, 200, func(e *Editor) {
			// revEndian stays false: highlights and all, width alone never draws it
			applyHitRuns(e, e.offset, e.offset+5*16, 3, 8)
			applyChanged(e, golden, e.offset, e.offset+5*16, 2)
		}},
		{"wide_readout_highlights", nil, 5, 200, func(e *Editor) {
			e.revEndian = true
			// runs crossing word and group boundaries: worst-case SGR toggling in the readout column
			applyHitRuns(e, e.offset+8, e.offset+5*16, 3, 7)
			applyChanged(e, golden, e.offset+4, e.offset+5*16, 5)
		}},
		{"mixed_highlight", nil, 5, 80, func(e *Editor) {
			applyHitRuns(e, e.offset+32, e.offset+5*16, 4, 8)
			applyChanged(e, golden, e.offset, e.offset+5*16, 2)
		}},
		{"flash_row", nil, 5, 80, func(e *Editor) {
			// search hits + :w changes overlap the flash row: while it flashes the
			// whole row renders bare-reversed — every per-byte gate stays suppressed
			e.flashRow = e.offset + 16
			applyHitRuns(e, e.offset, e.offset+5*16, 3, 8)
			applyChanged(e, golden, e.offset, e.offset+5*16, 2)
		}},
		{"error_line_cursor_back", nil, 4, 80, func(e *Editor) {
			e.state = ErrorState
			e.cmdBuff = append(e.cmdBuff, "! write out of bounds"...)
			e.cursor = 0 // submitCommand leaves the cursor at 0 → exercises the D-back branch
		}},
		{"command_mid_buffer", nil, 4, 80, func(e *Editor) {
			e.state = CommandState
			e.cmdBuff = append(e.cmdBuff, ":w 0x100"...)
			e.cursor = 5 // mid-buffer → cursor-back sequence emitted
		}},
		{"command_cursor_end", nil, 4, 80, func(e *Editor) {
			e.state = SearchState
			e.cmdBuff = append(e.cmdBuff, "/abc"...)
			e.cursor = len(e.cmdBuff) // at end → no D sequence
		}},
		{"empty_data", []byte{}, 3, 80, nil},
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

			buf := dumpPage(make([]byte, 0, 1<<12), e, tc.height, tc.width)

			var sb strings.Builder
			referenceDump(&sb, e, tc.height, tc.width)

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
