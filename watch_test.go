package main

import (
	"bytes"
	"os"
	"sync"
	"testing"
	"time"
)

// The watcher defaults to a 100 ms poll; the sleeps below span >=4 intervals, so no check races a poll cycle. A custom period is covered by TestWatchCustomFreq.
func TestWatch(t *testing.T) {
	setupFixtures(t)

	wfd, err := os.OpenFile(fixWatch, os.O_RDWR, 0) // shared by both sessions; closed only at the end
	if err != nil {
		t.Fatalf("open watch fixture: %v", err)
	}
	defer wfd.Close()

	// Phase 1: change the mapping from outside while NO key is ever sent —
	// the repaint must happen on its own.
	s := spawnPty(t, []string{fixWatch}, true)
	s.drain(initialRenderWait) // initial render (maxwait=2.0)
	before := frameCount(s.snapshot())

	// 0x100 is inside the initial view (24 rows x 16 = up to 0x17F); hexi
	// renders bytes as consecutive %02x pairs, spaces only after every 4th byte
	if _, err := wfd.WriteAt([]byte("\xde\xad\xbe\xef"), 0x100); err != nil { // visible row, no keys to hexi
		t.Fatalf("pwrite watch fixture: %v", err)
	}
	time.Sleep(500 * time.Millisecond)
	s.drain(time.Second) // maxwait=1.0
	after := s.snapshot()

	ok(t, "watch: external write repaints without any keypress", frameCount(after) > before)

	row, found := rowBytes(lastFrame(after), "00000100")
	ok(t, "watch: new bytes rendered in the dump", found && bytes.Contains(row, []byte("deadbeef")))

	st := s.quitHexi(t)
	ok(t, "watch: session quits cleanly after a watcher repaint", st == 0)

	// Phase 2: :w one byte (yellow), then overwrite that exact address
	// externally — the yellow must drop and the mmap byte must render.
	s2 := spawnPty(t, []string{fixWatch}, true)
	s2.drain(initialRenderWait)
	if err := s2.write([]byte(":w 0x80 0xaa 0x1\r")); err != nil { // visible row (row 8)
		t.Fatalf("write :w to watch session: %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	s2.drain(500 * time.Millisecond)
	ok(t, "watch: :w byte shows yellow", hasYellow(s2.snapshot()))

	if _, err := wfd.WriteAt([]byte("\xbb"), 0x80); err != nil { // external overwrite of the session-written byte
		t.Fatalf("pwrite overwrite watch fixture: %v", err)
	}
	time.Sleep(500 * time.Millisecond)
	s2.drain(time.Second)

	ok(t, "watch: overwritten :w byte loses its yellow highlight", !hasYellow(s2.snapshot()))

	frame := lastFrame(s2.snapshot())
	row, found = rowBytes(frame, "00000080")
	ok(t, "watch: mmap data is the source of truth after overwrite", found && bytes.HasPrefix(row, []byte("bb")))

	st = s2.quitHexi(t)
	ok(t, "watch: second session quits cleanly", st == 0)
}

// A custom poll period flows into the ticker: a buffer watched at minWatchFreqMs
// must notice an in-place change well inside any plausible default-interval window.
func TestWatchCustomFreq(t *testing.T) {
	var mu sync.RWMutex
	data := []byte("unchanged data")
	w := newWatcher(data, &mu, minWatchFreqMs*time.Millisecond)
	defer w.Stop()

	time.Sleep(2 * minWatchFreqMs * time.Millisecond) // let the baseline pass settle
	mu.Lock()
	data[0] = 'X'
	mu.Unlock()

	select {
	case <-w.Events():
		ok(t, "watch: custom frequency detects an in-place change", true)
	case <-time.After(500 * time.Millisecond):
		t.Error("watch: custom-frequency watcher missed the change")
	}
}
