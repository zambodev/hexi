package main

// Gated flicker-free renderer (HEXI_DIFF_RENDER, read once at startup): frames
// matching the cached screen are skipped, few-dirty-row frames repaint only those
// rows via absolute addressing, and "incremental" turns a pure vertical scroll into
// a DECSTBM region scroll. Anything doubtful falls back to the untouched full
// clear+redraw frame; gate off means legacy bytes verbatim.

import (
	"bytes"
	"os"
	"strconv"
)

const framePrefix = "\x1b[2J\x1b[H" // every full frame opens with clear+home (dumpPage emits it)

var (
	diffMode     = os.Getenv("HEXI_DIFF_RENDER")
	diffRender   = diffMode == "1" || diffMode == "incremental" // row-diff layer on
	scrollRender = diffMode == "incremental"                    // + DECSTBM incremental-scroll fast path
)

// screenRow is one logical terminal row: absolute 1-based screen line + its bytes.
// Content aliases the frame's scratch buffer — clone before storing it.
type screenRow struct {
	screen  int
	content []byte
}

// parseScreenRows splits a dumpPage frame into rows (\r-separated lines plus an
// optional absolutely-addressed command-bar tail). ok=false on anything off-grammar
// so callers repaint in full instead of guessing.
func parseScreenRows(frame []byte) ([]screenRow, bool) {
	if !bytes.HasPrefix(frame, []byte(framePrefix)) {
		return nil, false
	}
	i := len(framePrefix)
	cur := 1
	var rows []screenRow
	afterSeek := false // bar seek consumed; a trailing segment belongs to that row
	for {
		j := bytes.IndexByte(frame[i:], '\r')
		if j < 0 {
			if i < len(frame) || afterSeek {
				rows = append(rows, screenRow{cur, frame[i:]})
			}
			return rows, true
		}
		rows = append(rows, screenRow{cur, frame[i : i+j]})
		i += j + 1 // past the \r
		afterSeek = false
		if i < len(frame) && frame[i] == '\n' {
			i++
			cur++
			continue
		}
		// Absolute reposition (command bar): \x1b[<digits>;1H — dumpPage emits no other seek.
		if i+2 < len(frame) && frame[i] == 0x1b && frame[i+1] == '[' {
			k := i + 2
			for k < len(frame) && frame[k] >= '0' && frame[k] <= '9' {
				k++
			}
			if k > i+2 && k+3 <= len(frame) && frame[k] == ';' && frame[k+1] == '1' && frame[k+2] == 'H' {
				n, err := strconv.Atoi(string(frame[i+2 : k]))
				if err != nil || n < 1 {
					return nil, false
				}
				cur = n
				i = k + 3
				afterSeek = true
				continue
			}
		}
		if i == len(frame) {
			return rows, true // clean end right after the last row's \r
		}
		return nil, false // unexpected bytes at a row boundary — don't trust this split
	}
}

// screenModel caches what the terminal shows. height/width are part of the cache
// key; editor state deliberately isn't — bar states swap content into the row they
// replace in place, which plain row-diffing already handles.
type screenModel struct {
	valid  bool
	height int
	width  int
	rows   []screenRow // clones; frame buffers are reused scratch
}

var (
	diffBuf   []byte // partial-repaint scratch
	scrollBuf []byte // incremental-scroll scratch
)

// renderDiff returns what to write for a freshly rendered frame: the full frame,
// a minimal row-update sequence, or nil when nothing changed. Any doubt resolves
// to a full frame — worst case is unchanged legacy behavior.
func (m *screenModel) renderDiff(frame []byte, height, width int, st State) []byte {
	if !m.valid || m.height != height || m.width != width {
		return m.rebuild(frame, height, width)
	}
	rows, ok := parseScreenRows(frame)
	if !ok || len(rows) != len(m.rows) {
		return m.rebuild(frame, height, width)
	}

	dirty := 0
	for i := range rows {
		if rows[i].screen != m.rows[i].screen || !bytes.Equal(rows[i].content, m.rows[i].content) {
			dirty++
		}
	}
	if dirty == 0 {
		return nil // nothing visibly changed — skip the write entirely
	}
	if dirty*4 >= len(rows) {
		// Most of the screen differs — stream it — unless it's one vertical shift the
		// terminal can perform itself (gated incremental mode).
		if scrollRender {
			if k, down, found := scrollShift(m.rows, rows, height, st); found {
				out := emitScroll(scrollBuf[:0], rows, st, k, down)
				m.cacheRows(rows)
				return out
			}
		}
		return m.rebuild(frame, height, width)
	}

	diffBuf = diffBuf[:0]
	for i := range rows {
		if rows[i].screen == m.rows[i].screen && bytes.Equal(rows[i].content, m.rows[i].content) {
			continue
		}
		diffBuf = append(diffBuf, "\x1b["...)
		diffBuf = strconv.AppendInt(diffBuf, int64(rows[i].screen), 10)
		diffBuf = append(diffBuf, ";1H"...) // absolute seek: no clear, no scroll side effects
		diffBuf = append(diffBuf, rows[i].content...)
		diffBuf = append(diffBuf, "\x1b[K"...) // erase-to-EOL: a shortened row must not leave residue
		m.rows[i] = screenRow{screen: rows[i].screen, content: bytes.Clone(rows[i].content)}
	}
	return diffBuf
}

// rebuild caches frame's rows as the new screen truth and returns frame for a full write.
func (m *screenModel) rebuild(frame []byte, height, width int) []byte {
	m.height, m.width = height, width
	rows, ok := parseScreenRows(frame)
	if !ok {
		m.valid, m.rows = false, nil
		return frame
	}
	for i := range rows {
		rows[i].content = bytes.Clone(rows[i].content)
	}
	m.rows, m.valid = rows, true
	return frame
}

// cacheRows adopts rows as the cached truth; only valid when height/width match m.
// Clones because the slice aliases the reusable frame scratch buffers.
func (m *screenModel) cacheRows(rows []screenRow) {
	for i := range rows {
		rows[i].content = bytes.Clone(rows[i].content)
	}
	m.rows, m.valid = rows, true
}

// appendCup appends a CUP landing on row's first column.
func appendCup(dst []byte, row int) []byte {
	dst = append(dst, "\x1b["...)
	dst = strconv.AppendInt(dst, int64(row), 10)
	return append(dst, ";1H"...)
}

// scrollShift reports whether cur is old shifted by exactly k data rows and nothing
// else: header (and bar, when present) byte-identical, every preserved row equal to
// its neighbour k away in one consistent direction. down=true means fresh rows
// entered at the band top (k key); false at the bottom (j). Any doubt yields
// found=false; an ambiguous k is fine — emitScroll writes fresh rows verbatim from
// cur, so any consistent pair produces the same final screen.
func scrollShift(old, cur []screenRow, height int, st State) (k int, down bool, found bool) {
	if len(cur) != len(old) || len(cur) < 2 {
		return 0, false, false
	}
	dataLast := len(cur) - 1 // header sits at index 0
	if st != NormalState {
		dataLast--
		bar, oldBar := cur[len(cur)-1], old[len(cur)-1]
		if bar.screen != height || oldBar.screen != height || !bytes.Equal(bar.content, oldBar.content) {
			return 0, false, false
		}
	}
	if !bytes.Equal(old[0].content, cur[0].content) {
		return 0, false, false // header unchanged
	}
	for kk := 1; kk < dataLast; kk++ { // a zero-preserved shift is a redraw, not a scroll
		downMatch := true // cur[i] == old[i-kk]: fresh rows enter at the top
		for i := kk + 1; i <= dataLast && downMatch; i++ {
			if !bytes.Equal(old[i-kk].content, cur[i].content) {
				downMatch = false
			}
		}
		if downMatch {
			return kk, true, true
		}
		upMatch := true // cur[i] == old[i+kk]: fresh rows enter at the bottom
		for i := 1; i <= dataLast-kk && upMatch; i++ {
			if !bytes.Equal(old[i+kk].content, cur[i].content) {
				upMatch = false
			}
		}
		if upMatch {
			return kk, false, true
		}
	}
	return 0, false, false
}

// emitScroll appends the incremental-scroll update for a certified pure ±k shift:
// DECSTBM confines scrolling to the data band (header and bar stay outside it),
// k LFs at the bottom margin slide the band up / k reverse-indexes at the top
// margin slide it down, then only the fresh rows are written verbatim (CUP +
// content + EL). No clear-screen byte anywhere; the closing \x1b[r reset homes the
// cursor, which hexi hides all session.
func emitScroll(dst []byte, cur []screenRow, st State, k int, down bool) []byte {
	dataFirst := 1 // band starts below the header
	dataLast := len(cur) - 2
	if st == NormalState {
		dataLast = len(cur) - 1
	}
	top, bottom := cur[dataFirst].screen, cur[dataLast].screen

	dst = append(dst, "\x1b["...) // DECSTBM: scroll region = the data band only
	dst = strconv.AppendInt(dst, int64(top), 10)
	dst = append(dst, ';')
	dst = strconv.AppendInt(dst, int64(bottom), 10)
	dst = append(dst, 'r')

	if down { // RI at the top margin pushes the band down, blank entering on top
		dst = appendCup(dst, top)
		for j := 0; j < k; j++ {
			dst = append(dst, "\x1bM"...)
		}
	} else { // LF at the bottom margin slides the band up
		dst = appendCup(dst, bottom)
		for j := 0; j < k; j++ {
			dst = append(dst, '\n')
		}
	}

	dataRows := dataLast - dataFirst + 1
	for i := dataFirst; i <= dataLast; i++ {
		p := i - dataFirst
		if (down && p >= k) || (!down && p < dataRows-k) {
			continue // preserved row: LF/RI already slid it into place
		}
		dst = appendCup(dst, cur[i].screen) // fresh row over the blank
		dst = append(dst, cur[i].content...)
		dst = append(dst, "\x1b[K"...) // EL so a shortened row leaves no residue
	}
	return append(dst, "\x1b[r"...) // reset region (homes the hidden cursor)
}
