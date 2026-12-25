package main

// Gated flicker-free rendering path, enabled by HEXI_DIFF_RENDER=1 (read once at
// startup into diffRender). On slow output paths — serial consoles, low-bandwidth
// links — PrintChunk's per-frame clear-screen flashes visibly whenever the buffer
// changes. This layer sits between dumpPage and stdout and keeps a model of what
// the terminal currently shows:
//
//   - a frame identical to the model is skipped entirely (no write at all);
//   - a screen with few changed rows repaints only those rows via absolute cursor
//     addressing, never clearing;
//   - everything else — first frame, resize, state change, >=25% dirty rows, any
//     parse doubt — falls back to the untouched full clear+redraw frame, so the
//     worst case is exactly today's behavior.
//
// With the gate off PrintChunk keeps writing dumpPage output directly: byte-for-
// byte identical to before this file existed.

import (
	"bytes"
	"os"
	"strconv"
)

const framePrefix = "\x1b[2J\x1b[H" // every full frame opens with clear+home (dumpPage emits it)

var diffRender = os.Getenv("HEXI_DIFF_RENDER") == "1"

// screenRow is one logical terminal row of a rendered frame: its absolute 1-based
// screen line and the exact bytes occupying it. Content aliases whichever buffer
// produced the frame; anything stored beyond that call must be cloned.
type screenRow struct {
	screen  int
	content []byte
}

// parseScreenRows splits a dumpPage frame into logical rows per its grammar: rows
// separated by \r (plus \n between them) and an optional command-bar segment
// addressed absolutely (\x1b[<row>;1H) with no terminator. Anything that doesn't
// fit the grammar — truncation, stray escapes at a row boundary — returns ok=false
// so callers fall back to a full repaint instead of guessing.
func parseScreenRows(frame []byte) ([]screenRow, bool) {
	if !bytes.HasPrefix(frame, []byte(framePrefix)) {
		return nil, false
	}
	i := len(framePrefix)
	cur := 1
	var rows []screenRow
	afterSeek := false // a command-bar seek was consumed: an (possibly empty) trailing segment belongs to it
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

// screenModel caches what the terminal currently shows so repaints can shrink to
// the rows that actually changed. height/width/state are part of the cache key:
// any of them moving shifts row counts or the command bar's presence, invalidating
// per-row diffing (the fallback full repaint re-establishes truth).
type screenModel struct {
	valid  bool // cache describes the real screen; otherwise the next frame repaints in full
	height int
	width  int
	state  State
	rows   []screenRow // content cloned — frame buffers are reused scratch
}

// diffBuf is partial-repaint scratch (gated path only).
var diffBuf []byte

// renderDiff decides what PrintChunk must write for a freshly rendered frame: the
// frame itself (full repaint), a minimal row-update sequence, or nil when the
// screen already shows exactly this content and nothing may be written. Any doubt
// resolves to a full frame — worst case is unchanged legacy behavior.
func (m *screenModel) renderDiff(frame []byte, height, width int, st State) []byte {
	if !m.valid || m.height != height || m.width != width || m.state != st {
		return m.rebuild(frame, height, width, st)
	}
	rows, ok := parseScreenRows(frame)
	if !ok || len(rows) != len(m.rows) {
		return m.rebuild(frame, height, width, st)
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
		// At least a quarter of the rows differ: per-row cursor addressing costs
		// more than streaming the page, so clear and redraw instead.
		return m.rebuild(frame, height, width, st)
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
func (m *screenModel) rebuild(frame []byte, height, width int, st State) []byte {
	m.height, m.width, m.state = height, width, st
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
