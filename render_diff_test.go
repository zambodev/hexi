package main

// Tests for the gated flicker-free renderer (render_diff.go). The unit tests drive
// screenModel directly with dumpPage output — no PTY needed; TestDiffRenderGatedE2E
// proves the HEXI_DIFF_RENDER gate end-to-end through a real session. Never use
// t.Parallel(): setupFixtures() recreates shared /tmp fixtures between top-level tests.

import (
	"bytes"
	"os"
	"testing"
	"time"
)

// diffEditor builds an in-memory editor over deterministic synthetic data — no file IO.
func diffEditor(size int) *Editor {
	return newEditor("diff-test", rangeBytes(size))
}

// renderFrame renders e's page into a fresh buffer; dumpPage normally reuses the
// package scratch, but tests keep their own slices so models hold clones across calls.
func renderFrame(e *Editor, height, width int) []byte {
	return dumpPage(nil, e, height, width)
}

func TestDiffFirstFrameIsFull(t *testing.T) {
	e := diffEditor(512)
	var m screenModel
	f := renderFrame(e, 24, 80)
	out := m.renderDiff(f, 24, 80, e.state)
	ok(t, "diff: first frame writes the full frame verbatim", bytes.Equal(out, f))
	ok(t, "diff: model valid after first frame", m.valid)
	ok(t, "diff: model holds header + every data row", len(m.rows) == 1+dataRows(24))
}

func TestDiffSkipsIdenticalFrame(t *testing.T) {
	e := diffEditor(512)
	var m screenModel
	m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)
	ok(t, "diff: identical frame writes nothing", m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state) == nil)
}

func TestDiffSingleRowPartialUpdate(t *testing.T) {
	e := diffEditor(512)
	var m screenModel
	m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)

	e.data[0x20] = 0xef // data row idx 2 -> screen row 4 (header is row 1)
	out := m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)
	ok(t, "diff: partial update never clears the screen", out != nil && !bytes.Contains(out, []byte("\x1b[2J")))
	ok(t, "diff: partial update seeks exactly the changed row", bytes.Contains(out, []byte("\x1b[4;1H00000020")))
	ok(t, "diff: changed byte rendered", bytes.Contains(out, []byte("ef21"))) // 0xef replaces the 0x20 that rangeBytes put there
	ok(t, "diff: exactly one row rewritten with erase-to-EOL", bytes.Count(out, []byte("\x1b[K")) == 1)
	// The cache must now match the updated screen: an identical follow-up frame is skipped.
	ok(t, "diff: cache patched after partial update", m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state) == nil)
}

func TestDiffScrollFallsBackToFull(t *testing.T) {
	e := diffEditor(512)
	var m screenModel
	m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)

	e.offset += 16 // one-row scroll: every visible row changes — far past the 25% threshold
	f := renderFrame(e, 24, 80)
	out := m.renderDiff(f, 24, 80, e.state)
	ok(t, "diff: full-scroll repaint falls back to clear+redraw", out != nil && bytes.Contains(out, []byte(framePrefix)))
	ok(t, "diff: model rebuilt after fallback", m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state) == nil)
}

func TestDiffResizeForcesFullRedraw(t *testing.T) {
	e := diffEditor(512)
	var m screenModel
	m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)

	out := m.renderDiff(renderFrame(e, 30, 80), 30, 80, e.state)
	ok(t, "diff: taller window repaints in full", out != nil && bytes.Contains(out, []byte(framePrefix)))
	ok(t, "diff: new dims cached", m.renderDiff(renderFrame(e, 30, 80), 30, 80, e.state) == nil)

	out = m.renderDiff(renderFrame(e, 24, 100), 24, 100, e.state) // width-only change
	ok(t, "diff: wider window repaints in full", out != nil && bytes.Contains(out, []byte(framePrefix)))
}

func TestDiffStateChangeAndCommandBarTyping(t *testing.T) {
	e := diffEditor(512)
	var m screenModel
	m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)

	// Entering search reserves the command row: layout changes -> one full repaint.
	e.state = SearchState
	out := m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)
	ok(t, "diff: state change repaints in full", out != nil && bytes.Contains(out, []byte(framePrefix)))

	// Typing inside the command bar dirties exactly one row (the absolute-positioned bar).
	e.cmdBuff = append(e.cmdBuff, "foo"...)
	out = m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)
	ok(t, "diff: command-bar keystroke is a partial update", out != nil && !bytes.Contains(out, []byte("\x1b[2J")))
	ok(t, "diff: bar row re-emitted at its absolute position", bytes.Contains(out, []byte("\x1b[24;1Hfoo")))

	// Back to Normal: layout changes again -> full repaint.
	e.state = NormalState
	out = m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)
	ok(t, "diff: returning to Normal repaints in full", out != nil && bytes.Contains(out, []byte(framePrefix)))
}

func TestDiffThresholdBoundary(t *testing.T) {
	// 6-row window: header + 5 data rows. Partial updates need dirty*4 < total,
	// i.e. at most ONE dirty row; two or more must fall back to the full frame.
	e := diffEditor(256)
	var m screenModel
	m.renderDiff(renderFrame(e, 6, 80), 6, 80, e.state)

	e.data[0x00] = 0xff // one dirty row (vs the cached screen)
	out := m.renderDiff(renderFrame(e, 6, 80), 6, 80, e.state)
	ok(t, "diff: 1/6 dirty rows stay partial (under 25%)", out != nil && !bytes.Contains(out, []byte("\x1b[2J")))

	// Dirty counts are vs the cached screen (the previous patch updated row 0's
	// cache entry), so two fresh rows must change between renders: -> 2*4 >= 6.
	e.data[0x20] = 0xdd
	e.data[0x30] = 0xee
	out = m.renderDiff(renderFrame(e, 6, 80), 6, 80, e.state)
	ok(t, "diff: 2/6 dirty rows fall back to full redraw", out != nil && bytes.Contains(out, []byte(framePrefix)))
}

func TestParseScreenRows(t *testing.T) {
	rows, okp := parseScreenRows([]byte(framePrefix + "hdr\r\n00000010    xx\r\x1b[9;1Hcmd"))
	ok(t, "parse: well-formed frame parses", okp)
	ok(t, "parse: row count and screens", len(rows) == 3 && rows[0].screen == 1 && rows[1].screen == 2 && rows[2].screen == 9)
	ok(t, "parse: command-bar content captured unterminated", string(rows[2].content) == "cmd")

	// An empty command bar (seek with nothing after it) is still a row.
	rows, okp = parseScreenRows([]byte(framePrefix + "h\r\nr\r\x1b[5;1H"))
	ok(t, "parse: empty trailing bar recorded", okp && len(rows) == 3 && rows[2].screen == 5 && len(rows[2].content) == 0)

	// Garbage at a row boundary (an SGR sequence where only \n / a seek may sit) must be rejected.
	_, okp = parseScreenRows([]byte(framePrefix + "abc\r\x1b[31m! err"))
	ok(t, "parse: stray escape at row boundary rejected", !okp)

	// Missing frame prefix is not ours to split.
	_, okp = parseScreenRows([]byte("abc\rdef\r"))
	ok(t, "parse: frame without clear+home prefix rejected", !okp)
}

// TestDiffRenderGatedE2E runs a real session with the gate on: startup emits one
// full frame, then an external change to a visible row must repaint as an absolutely
// positioned single-row update — no further clear-screen frames.
func TestDiffRenderGatedE2E(t *testing.T) {
	setupFixtures(t)
	t.Setenv("HEXI_DIFF_RENDER", "1") // inherited by the spawned child at startup; restored after the test

	wfd, err := os.OpenFile(fixWatch, os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open watch fixture: %v", err)
	}
	defer wfd.Close()

	s := spawnPty(t, []string{fixWatch}, true)
	s.drain(initialRenderWait)
	out := s.snapshot()
	ok(t, "diff e2e: startup emits exactly one full frame", frameCount(out) == 1)

	if _, err := wfd.WriteAt([]byte("\xde\xad\xbe\xef"), 0x100); err != nil { // visible row, no keys to hexi
		t.Fatalf("pwrite watch fixture: %v", err)
	}
	time.Sleep(500 * time.Millisecond) // the watcher polls every 100 ms
	s.drain(time.Second)
	out = s.snapshot()
	ok(t, "diff e2e: external-change repaint adds no clear-screen frame", frameCount(out) == 1)
	// 0x100 is data-row idx 16 -> screen row 18 (header is row 1): the repaint must
	// seek straight to it and re-emit the row.
	ok(t, "diff e2e: repaint seeks the changed row absolutely", bytes.Contains(out, []byte("\x1b[18;1H00000100")))
	ok(t, "diff e2e: new bytes rendered", bytes.Contains(out, []byte("deadbeef")))

	st := s.quitHexi(t)
	ok(t, "diff e2e: session quits cleanly", st == 0)
}
