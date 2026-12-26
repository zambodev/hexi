package main

import (
	"hash/crc32"
	"sync"
	"time"
)

const defaultWatchInterval = 100 * time.Millisecond

// minWatchFreqMs bounds -f/--frequency: below it, per-tick CRC + redraw churn buys
// no visible refresh rate (typical terminals display at <=60 Hz anyway).
const minWatchFreqMs = 16

// Watcher polls the whole MAP_SHARED buffer on a ticker and signals the main
// loop when its contents change underneath (external writes from another process,
// DMA into /dev/mem, …). The mapping is shared, so changed bytes are already
// readable — no remap needed; the event just wakes the render loop.
//
// Concurrency rules:
//   - The goroutine ONLY reads w.data (under mu.RLock) and sends signals. It
//     never touches session maps or renders — all of that stays on the main
//     goroutine to avoid Go map races / interleaved stdout writes.
//   - mu is the same RWMutex Execute's :w branch locks while writing, so a
//     poll can't observe a torn write mid-loop.
type Watcher struct {
	data   []byte
	freq   time.Duration
	mu     *sync.RWMutex // guards data against :w writes (same lock as Execute)
	events chan struct{} // change notifications for the main loop (cap 1, non-blocking send: coalesces bursts)
	resync chan struct{} // re-baseline request after internal :w writes (non-blocking, cap 1)
	stop   chan struct{}
	done   chan struct{} // closed when run() has returned — Stop waits on it so munmap can't race a CRC pass
}

// newWatcher starts the polling goroutine unless the mapping is empty
// (zero-size files skip mmap — nothing to watch). freq <= 0 falls back to the
// default; mu must outlive the watcher.
func newWatcher(data []byte, mu *sync.RWMutex, freq time.Duration) *Watcher {
	if freq <= 0 {
		freq = defaultWatchInterval
	}
	w := &Watcher{
		data:   data,
		freq:   freq,
		mu:     mu,
		events: make(chan struct{}, 1),
		resync: make(chan struct{}, 1),
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
	}
	if len(data) > 0 {
		go w.run()
	} else {
		close(w.done) // no goroutine will ever run — unblock Stop right away
	}
	return w
}

func (w *Watcher) run() {
	defer close(w.done)
	last := w.hash()
	t := time.NewTicker(w.freq)
	defer t.Stop()

	for {
		select {
		case <-w.stop:
			return
		case <-w.resync:
			// our own :w writes must not generate events — re-baseline. (A write
			// landing mid-hash below can still slip one redundant event past us;
			// the cleanup pass finds matching values, so it only costs a repaint.)
			last = w.hash()
		case <-t.C:
			if h := w.hash(); h != last {
				last = h
				select {
				case w.events <- struct{}{}:
				default: // an event is already pending — the main loop will re-check anyway
				}
			}
		}
	}
}

// hash CRCs the whole mapped buffer under the shared read lock.
func (w *Watcher) hash() uint32 {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return crc32.ChecksumIEEE(w.data)
}

// Events returns the channel signaling an external data change.
func (w *Watcher) Events() <-chan struct{} { return w.events }

// Resync asks the watcher to re-baseline its hash without emitting an event;
// non-blocking, so it is safe even after Stop or on empty mappings.
func (w *Watcher) Resync() {
	select {
	case w.resync <- struct{}{}:
	default:
	}
}

// Stop ends the polling goroutine and waits for it to exit, so once Stop
// returns no read of w.data can still be in flight — munmap (cleanup) may
// safely run after it. Must be called before munmap.
func (w *Watcher) Stop() {
	close(w.stop)
	<-w.done
}
