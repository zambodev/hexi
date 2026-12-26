package main

// Tests for render_diff.go: unit tests drive screenModel directly, gated e2es run
// real PTY sessions. Never t.Parallel(): setupFixtures() shares /tmp state.

import (
	"bytes"
	"os"
	"testing"
	"time"
)

func diffEditor(size int) *Editor { return newEditor("diff-test", rangeBytes(size)) }

func TestRenderGate(t *testing.T) {
	for _, c := range []struct {
		mode         string
		diff, scroll bool
	}{
		{"", true, true},
		{"incremental", true, true},
		{"whatever", true, true},
		{"1", true, false},
		{"0", false, false},
		{"off", false, false},
	} {
		d, s := renderGate(c.mode)
		ok(t, "gate: HEXI_DIFF_RENDER="+c.mode, d == c.diff && s == c.scroll)
	}
}

// renderFrame renders into a fresh buffer — dumpPage's scratch would alias across calls.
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
	ok(t, "diff: changed byte rendered", bytes.Contains(out, []byte("ef21")))
	ok(t, "diff: exactly one row rewritten with erase-to-EOL", bytes.Count(out, []byte("\x1b[K")) == 1)
	ok(t, "diff: cache patched after partial update", m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state) == nil)
}

func TestDiffScrollFallsBackToFull(t *testing.T) {
	prev := scrollRender
	scrollRender = false // default-on: force diff-only for this fallback check
	defer func() { scrollRender = prev }()

	e := diffEditor(512)
	var m screenModel
	m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)

	e.offset += 16 // one-row scroll: the whole band differs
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

	// entering search swaps the empty bar into the freed last row in place — one dirty row
	e.state = SearchState
	out := m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)
	ok(t, "diff: entering search repaints only the bar row", out != nil && !bytes.Contains(out, []byte("\x1b[2J")) &&
		bytes.Count(out, []byte("\x1b[K")) == 1 && bytes.HasPrefix(out, []byte("\x1b[24;1H")))

	e.cmdBuff = append(e.cmdBuff, "foo"...) // typing dirties only the bar row
	out = m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)
	ok(t, "diff: command-bar keystroke is a partial update", out != nil && !bytes.Contains(out, []byte("\x1b[2J")))
	ok(t, "diff: bar row re-emitted at its absolute position", bytes.Contains(out, []byte("\x1b[24;1Hfoo")))

	// esc back to Normal: the freed row is the 23rd data line, address 16*22 = 0x160
	e.state = NormalState
	out = m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)
	ok(t, "diff: esc out of search repaints only the freed row", out != nil && !bytes.Contains(out, []byte("\x1b[2J")) &&
		bytes.Count(out, []byte("\x1b[K")) == 1 && bytes.Contains(out, []byte("\x1b[24;1H00000160")))

	ok(t, "diff: cache tracks state changes", m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state) == nil)
}

func TestDiffThresholdBoundary(t *testing.T) {
	// 6-row window: partial updates need dirty*4 < total, i.e. at most ONE dirty row.
	e := diffEditor(256)
	var m screenModel
	m.renderDiff(renderFrame(e, 6, 80), 6, 80, e.state)

	e.data[0x00] = 0xff // one dirty row vs the cached screen
	out := m.renderDiff(renderFrame(e, 6, 80), 6, 80, e.state)
	ok(t, "diff: 1/6 dirty rows stay partial (under 25%)", out != nil && !bytes.Contains(out, []byte("\x1b[2J")))

	e.data[0x20] = 0xdd // two fresh dirty rows -> full fallback
	e.data[0x30] = 0xee
	out = m.renderDiff(renderFrame(e, 6, 80), 6, 80, e.state)
	ok(t, "diff: 2/6 dirty rows fall back to full redraw", out != nil && bytes.Contains(out, []byte(framePrefix)))
}

func TestParseScreenRows(t *testing.T) {
	rows, okp := parseScreenRows([]byte(framePrefix + "hdr\r\n00000010    xx\r\x1b[9;1Hcmd"))
	ok(t, "parse: well-formed frame parses", okp)
	ok(t, "parse: row count and screens", len(rows) == 3 && rows[0].screen == 1 && rows[1].screen == 2 && rows[2].screen == 9)
	ok(t, "parse: command-bar content captured unterminated", string(rows[2].content) == "cmd")

	rows, okp = parseScreenRows([]byte(framePrefix + "h\r\nr\r\x1b[5;1H")) // empty trailing bar is still a row
	ok(t, "parse: empty trailing bar recorded", okp && len(rows) == 3 && rows[2].screen == 5 && len(rows[2].content) == 0)

	_, okp = parseScreenRows([]byte(framePrefix + "abc\r\x1b[31m! err")) // SGR where only \n / a seek may sit
	ok(t, "parse: stray escape at row boundary rejected", !okp)

	_, okp = parseScreenRows([]byte("abc\rdef\r")) // no clear+home prefix — not ours to split
	ok(t, "parse: frame without clear+home prefix rejected", !okp)
}

// TestDiffRenderGatedE2E: with the gate on, an external change must repaint as a
// single absolutely-positioned row update — no further clear-screen frames.
func TestDiffRenderGatedE2E(t *testing.T) {
	setupFixtures(t)
	t.Setenv("HEXI_DIFF_RENDER", "1") // inherited by the spawned child at startup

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
	time.Sleep(500 * time.Millisecond) // watcher polls every 100 ms
	s.drain(time.Second)
	out = s.snapshot()
	ok(t, "diff e2e: external-change repaint adds no clear-screen frame", frameCount(out) == 1)
	ok(t, "diff e2e: repaint seeks the changed row absolutely", bytes.Contains(out, []byte("\x1b[18;1H00000100"))) // 0x100 = data-row idx 16 -> screen row 18
	ok(t, "diff e2e: new bytes rendered", bytes.Contains(out, []byte("deadbeef")))

	st := s.quitHexi(t)
	ok(t, "diff e2e: session quits cleanly", st == 0)
}

// forceIncremental flips the scrollRender gate on for one unit test; returns the undo func.
func forceIncremental(t *testing.T) func() {
	t.Helper()
	prev := scrollRender
	scrollRender = true
	return func() { scrollRender = prev }
}

func TestDiffIncrScrollUpSingle(t *testing.T) { // j: band slides up, fresh row enters at the bottom
	restore := forceIncremental(t)
	defer restore()

	e := diffEditor(512)
	var m screenModel
	m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)

	e.offset += 16 // one-row scroll: the whole band shifts — pure-scroll territory
	out := m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)
	ok(t, "incr up: scroll never clears the screen", out != nil && !bytes.Contains(out, []byte("\x1b[2J")))
	ok(t, "incr up: data band confined to a DECSTBM region", bytes.HasPrefix(out, []byte("\x1b[2;24r")))
	ok(t, "incr up: cursor pinned at the bottom margin for line-feeds", bytes.Contains(out, []byte("\x1b[24;1H\n")))
	ok(t, "incr up: only the fresh row written, with erase-to-EOL", bytes.Count(out, []byte("\x1b[K")) == 1 &&
		bytes.Contains(out, []byte("\x1b[24;1H00000170"))) // new last data row = 0x10 + 16*22
	ok(t, "incr up: region reset to full screen at the end", bytes.HasSuffix(out, []byte("\x1b[r")))
	ok(t, "incr up: cache adopts the scrolled screen", m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state) == nil)
}

func TestDiffIncrScrollDownSingle(t *testing.T) { // k key: band slides down, fresh row enters at the top
	restore := forceIncremental(t)
	defer restore()

	e := diffEditor(512)
	var m screenModel
	e.offset = 32
	m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state) // prime the cache at 0x20

	e.offset -= 16 // scrollUp: band slides down, first data row freshly exposed
	out := m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)
	ok(t, "incr down: scroll never clears the screen", out != nil && !bytes.Contains(out, []byte("\x1b[2J")))
	ok(t, "incr down: reverse-index pinned at the region top", bytes.Contains(out, []byte("\x1b[2;1H\x1bM")))
	ok(t, "incr down: only the fresh top row written", bytes.Count(out, []byte("\x1b[K")) == 1 &&
		bytes.Contains(out, []byte("\x1b[2;1H00000010"))) // new first data row = offset 0x10
	ok(t, "incr down: cache adopts the scrolled screen", m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state) == nil)
}

func TestDiffIncrScrollMultiRow(t *testing.T) { // a goto-sized jump shifts the band several rows at once
	restore := forceIncremental(t)
	defer restore()

	e := diffEditor(512)
	var m screenModel
	m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)

	e.offset += 48 // three-row shift; rangeBytes rows are distinct -> unambiguous k
	out := m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)
	ok(t, "incr multi: three-row shift detected as one scroll", out != nil && !bytes.Contains(out, []byte(framePrefix)))
	ok(t, "incr multi: three line-feeds at the bottom margin", bytes.Contains(out, []byte("\x1b[24;1H\n\n\n")))
	ok(t, "incr multi: all three fresh rows written absolutely", bytes.Count(out, []byte("\x1b[K")) == 3 &&
		bytes.Contains(out, []byte("\x1b[22;1H00000170")) && // offsets 0x30 + 16*{20,21,22}
		bytes.Contains(out, []byte("\x1b[23;1H00000180")) &&
		bytes.Contains(out, []byte("\x1b[24;1H00000190")))
}

func TestDiffIncrScrollCommandBarState(t *testing.T) { // non-Normal: the band stops above the command bar
	restore := forceIncremental(t)
	defer restore()

	e := diffEditor(512)
	var m screenModel
	m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)
	e.state = SearchState // bar swaps into its row in place; a one-row partial update recaches this layout
	m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)

	e.offset += 16 // pure one-row scroll under an untouched command bar
	out := m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)
	ok(t, "incr bar: region stops above the command bar", bytes.HasPrefix(out, []byte("\x1b[2;23r")))
	ok(t, "incr bar: nothing written at or below the bar row", !bytes.Contains(out, []byte("\x1b[24;")) &&
		!bytes.Contains(out, []byte("\x1b[2J")))
	ok(t, "incr bar: fresh row lands on the band's last screen", bytes.Contains(out, []byte("\x1b[23;1H00000160"))) // 0x10 + 16*21
}

func TestDiffIncrMixedEditFallsBack(t *testing.T) {
	restore := forceIncremental(t)
	defer restore()

	e := diffEditor(512)
	var m screenModel
	m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)

	e.offset += 16      // a pure scroll would qualify...
	e.data[0x30] = 0xff // ...but the edit rules out any consistent shift
	out := m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)
	ok(t, "incr mixed: edit mixed into a scroll falls back to full redraw", out != nil && bytes.Contains(out, []byte(framePrefix)))
}

func TestDiffIncrBarChangeFallsBack(t *testing.T) {
	restore := forceIncremental(t)
	defer restore()

	e := diffEditor(512)
	var m screenModel
	m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)
	e.state = SearchState
	m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)

	// pure band shift, but the bar (outside the region) changed too
	e.offset += 16
	e.cmdBuff = append(e.cmdBuff, 'x')
	out := m.renderDiff(renderFrame(e, 24, 80), 24, 80, e.state)
	ok(t, "incr bar: command-bar change alongside a scroll falls back", out != nil && bytes.Contains(out, []byte(framePrefix)))
}

// TestDiffIncrementalScrollE2E: with the incremental gate on, j scrolls must ride
// the DECSTBM fast path — zero additional clear-screen frames.
func TestDiffIncrementalScrollE2E(t *testing.T) {
	setupFixtures(t)
	t.Setenv("HEXI_DIFF_RENDER", "incremental") // inherited by the spawned child at startup

	s := spawnPty(t, []string{fixBase}, true)
	defer s.closeMaster()
	s.drain(initialRenderWait)
	ok(t, "incr e2e: startup emits exactly one full frame", frameCount(s.snapshot()) == 1)

	for i := 0; i < 3; i++ {
		if err := s.write([]byte("j")); err != nil {
			t.Fatalf("write j: %v", err)
		}
		s.drain(keyWait)
	}
	out := s.snapshot()
	ok(t, "incr e2e: three j scrolls add no clear-screen frames", frameCount(out) == 1)
	ok(t, "incr e2e: scroll rides a DECSTBM region around the data band", bytes.Contains(out, []byte("\x1b[2;24r")))
	ok(t, "incr e2e: scrolled-in rows render at absolute positions", bytes.Contains(out, []byte("\x1b[24;1H00000190"))) // offset 0x30 -> bottom row 0x190

	st := s.quitHexi(t)
	ok(t, "incr e2e: session quits cleanly", st == 0)
}

// TestDiffIncrSearchExitNoFlash reproduces the reported flicker: '/' into search and
// esc back out must not add a single clear-screen frame beyond startup's.
func TestDiffIncrSearchExitNoFlash(t *testing.T) {
	setupFixtures(t)
	t.Setenv("HEXI_DIFF_RENDER", "incremental") // inherited by the spawned child at startup

	s := spawnPty(t, []string{fixBase}, true)
	defer s.closeMaster()
	s.drain(initialRenderWait)
	ok(t, "search e2e: startup emits exactly one full frame", frameCount(s.snapshot()) == 1)

	if err := s.write([]byte("/foo")); err != nil { // '/' enters search; f o o dirty the bar row
		t.Fatalf("write /foo: %v", err)
	}
	s.drain(keyWait)
	if err := s.write([]byte{27}); err != nil { // esc exits back to Normal
		t.Fatalf("write esc: %v", err)
	}
	s.drain(keyWait)
	out := s.snapshot()
	ok(t, "search e2e: search entry and esc exit add no clear-screen frames", frameCount(out) == 1)
	ok(t, "search e2e: freed bar row repaints in place", bytes.Contains(out, []byte("\x1b[24;1H00000160"))) // offset stayed 0 -> address 0x160

	st := s.quitHexi(t)
	ok(t, "search e2e: session quits cleanly", st == 0)
}

// The shipped default (empty env) rides incremental scroll; overrides TestMain's "off".
func TestDiffDefaultEnvE2E(t *testing.T) {
	setupFixtures(t)
	t.Setenv("HEXI_DIFF_RENDER", "") // == unset for os.Getenv

	s := spawnPty(t, []string{fixBase}, true)
	defer s.closeMaster()
	s.drain(initialRenderWait)
	ok(t, "default e2e: startup emits exactly one full frame", frameCount(s.snapshot()) == 1)

	for i := 0; i < 3; i++ {
		if err := s.write([]byte("j")); err != nil {
			t.Fatalf("write j: %v", err)
		}
		s.drain(keyWait)
	}
	out := s.snapshot()
	ok(t, "default e2e: default env rides incremental scroll — no clear frames", frameCount(out) == 1 &&
		bytes.Contains(out, []byte("\x1b[2;24r")))

	st := s.quitHexi(t)
	ok(t, "default e2e: session quits cleanly", st == 0)
}
