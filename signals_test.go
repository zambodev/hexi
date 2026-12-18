package main

import (
	"bytes"
	"syscall"
	"testing"
	"time"
)

// Ported from tests/test_signals.py — SIGINT/SIGTERM/SIGHUP and a stdin EOF
// (pty master closed underneath) must leave through the normal quit path — exit
// 0, deferred terminal restore ran — instead of dying abruptly in raw mode.
func TestSignals(t *testing.T) {
	setupFixtures(t)

	testSignal := func(sig syscall.Signal, name string) {
		t.Run("signals: "+name, func(t *testing.T) {
			s := spawnPty(t, []string{fixBase}, true)
			s.drain(500 * time.Millisecond) // initial frame (harness drain default maxwait)
			time.Sleep(singleSettle / 2)    // let startup defers settle (cursor hidden): 100ms parity
			if err := syscall.Kill(s.pid(), sig); err != nil {
				t.Fatalf("kill %s: %v", name, err)
			}
			s.drain(signalTailWait) // clean-exit tail: the deferred cursor restore
			s.closeMaster()         // parity: try/except-close then reap
			code, clean := s.reapWithin(reapTimeout)
			ok(t, "signals: "+name+" exits cleanly (status 0)", clean && code == 0)

			// Normal state hides the cursor at startup and only re-shows it on
			// exit — so seeing \x1b[?25h proves the deferred cleanup path ran
			out := s.snapshot()
			ok(t, "signals: "+name+" restores the cursor via defers", bytes.Contains(out, []byte("\x1b[?25h")))
		})
	}

	testSignal(syscall.SIGINT, "SIGINT")
	testSignal(syscall.SIGTERM, "SIGTERM")
	testSignal(syscall.SIGHUP, "SIGHUP")

	t.Run("signals: stdin EOF", func(t *testing.T) {
		// Closing the pty master makes hexi's stdin read fail (and the kernel
		// sends SIGHUP to its group); either way it must quit cleanly, not hang
		// or die with log.Fatal having skipped the restore defers.
		s := spawnPty(t, []string{fixBase}, true)
		s.drain(500 * time.Millisecond) // started up fine on a real pty
		s.closeMaster()                 // pull the rug: stdin EOF / SIGHUP
		code, clean := s.reapWithin(reapTimeout)
		ok(t, "signals: stdin EOF exits cleanly (status 0)", clean && code == 0)
	})
}
