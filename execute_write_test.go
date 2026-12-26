package main

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// :w expands a hex value into bytes using the running CPU's native order, for
// files and live memory alike. The oracle below uses the same constant, so this
// stays correct on any architecture: LE hosts confirm little-endian layout,
// big-endian hosts would exercise the flipped path.
func TestWriteUsesNativeByteOrder(t *testing.T) {
	data := make([]byte, 64)
	e := newEditor("native", data)
	// Execute's :w branch ends with watch.Resync(), mirroring main()'s setup;
	// Stop joins the poll goroutine so nothing reads `data` past the test.
	e.watch = newWatcher(data, &e.dataMu, defaultWatchInterval)
	defer e.watch.Stop()

	if err := Execute([]byte(":w 0x2 0xabcd 0x2"), e); err != nil {
		t.Fatalf("execute :w: %v", err)
	}

	var want [8]byte
	binary.NativeEndian.PutUint64(want[:], 0xabcd)
	if got := data[2:4]; !bytes.Equal(got, want[:2]) {
		t.Errorf(":w wrote % x at 0x2, want native order % x", got, want[:2])
	}
	// written bytes must also be marked as changed for the renderer
	if e.session.changed[2] != data[2] || e.session.changed[3] != data[3] {
		t.Error(":w did not mark its bytes in session.changed")
	}
}
