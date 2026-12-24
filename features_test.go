package main

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"
)

// Order matters: later checks assert on file state that earlier :w writes mutate, so nothing here may be reordered or parallelized. On-disk value bytes use native byte order (README's "little-endian" wording is stale).
func TestFeatures(t *testing.T) {
	setupFixtures(t)

	// ---- scrolling (j/k/arrows, clamps, maxOffset) ----
	t.Run("scroll: j -> 00000010", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte("j")})
		ok(t, "scroll: j -> 00000010", st == 0 && topAddr(out) == "00000010")
	})
	t.Run("scroll: jj -> 00000020", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte("j"), []byte("j")})
		ok(t, "scroll: jj -> 00000020", st == 0 && topAddr(out) == "00000020")
	})
	t.Run("scroll: ten j -> 000000a0", func(t *testing.T) {
		keys := make([][]byte, 10)
		for i := range keys {
			keys[i] = []byte("j")
		}
		out, st := hexiRun(t, keys)
		ok(t, "scroll: ten j -> 000000a0", st == 0 && topAddr(out) == "000000a0")
	})
	t.Run("scroll: k clamps at 0", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte("k")})
		ok(t, "scroll: k clamps at 0", st == 0 && topAddr(out) == "00000000")
	})
	t.Run("scroll: Down arrow", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte("\x1b[B")})
		ok(t, "scroll: Down arrow", st == 0 && topAddr(out) == "00000010")
	})
	t.Run("scroll: Up arrow back to 0", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte("\x1b[B"), []byte("\x1b[A")})
		ok(t, "scroll: Up arrow back to 0", st == 0 && topAddr(out) == "00000000")
	})

	// file smaller than one screen: already filled, j is a no-op (fill clamp)
	t.Run("scroll: small file ignores j (screen already full)", func(t *testing.T) {
		keys := make([][]byte, 10)
		for i := range keys {
			keys[i] = []byte("j")
		}
		out, st := hexiRunOn(t, fixSmall, keys)
		ok(t, "scroll: small file ignores j", st == 0 && topAddr(out) == "00000000")
	})
	t.Run("scroll: small file down then up stays at 0", func(t *testing.T) {
		out, st := hexiRunOn(t, fixSmall, [][]byte{[]byte("j"), []byte("j"), []byte("k")})
		ok(t, "scroll: small file down then up", st == 0 && topAddr(out) == "00000000")
	})

	// fill clamp at the bottom: 1000-byte file, 24-row window -> header + 23 data rows, full = 632 (0x278)
	t.Run("scroll: j clamps to fill bound (top 00000278, full screen)", func(t *testing.T) {
		keys := make([][]byte, 50)
		for i := range keys {
			keys[i] = []byte("j")
		}
		out, st := hexiRunOn(t, fixEOF, keys)
		ok(t, "scroll: j clamps to fill bound", st == 0 && topAddr(out) == "00000278")
	})
	t.Run("scroll: further j stays clamped", func(t *testing.T) {
		keys := make([][]byte, 60)
		for i := range keys {
			keys[i] = []byte("j")
		}
		out, st := hexiRunOn(t, fixEOF, keys)
		ok(t, "scroll: further j stays clamped", st == 0 && topAddr(out) == "00000278")
	})
	t.Run("scroll: Down arrow clamps to fill bound too", func(t *testing.T) {
		keys := make([][]byte, 50)
		for i := range keys {
			keys[i] = []byte("\x1b[B")
		}
		out, st := hexiRunOn(t, fixEOF, keys)
		ok(t, "scroll: Down arrow clamps too", st == 0 && topAddr(out) == "00000278")
	})

	// ---- goto (zz-style centering; target row lands ~rows/2 down, clamped at the ends) ----
	t.Run("goto: :0x100 centers -> top 00000050", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte(":0x100\r")})
		ok(t, "goto: :0x100", st == 0 && topAddr(out) == "00000050" && errorText(out) == "")
	})
	t.Run("goto: :0x2 snaps to row 0 (centering can't scroll above the start)", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte(":0x2\r")})
		ok(t, "goto: :0x2 snaps to row 0", st == 0 && topAddr(out) == "00000000" && errorText(out) == "")
	})
	t.Run("goto: :0x105 snaps then centers -> top 00000050", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte(":0x105\r")})
		ok(t, "goto: :0x105 snaps", st == 0 && topAddr(out) == "00000050" && errorText(out) == "")
	})
	t.Run("goto: small :0x17 stays at row 0 (whole file fits)", func(t *testing.T) {
		out, st := hexiRunOn(t, fixSmall, [][]byte{[]byte(":0x17\r")})
		ok(t, "goto: small :0x17", st == 0 && topAddr(out) == "00000000" && errorText(out) == "")
	})
	t.Run("goto: then scroll -> 00000060", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte(":0x100\r"), []byte("j")})
		ok(t, "goto: then scroll", st == 0 && topAddr(out) == "00000060")
	})

	// ---- :e / :b (jump to end/beginning) ----
	t.Run("b/e: :e clamps to fill bound (top 00000278)", func(t *testing.T) {
		out, st := hexiRunOn(t, fixEOF, [][]byte{[]byte(":e\r")})
		ok(t, "b/e: :e clamps", st == 0 && topAddr(out) == "00000278" && errorText(out) == "")
	})
	t.Run("b/e: k after :e steps back one row (top 00000268)", func(t *testing.T) {
		out, st := hexiRunOn(t, fixEOF, [][]byte{[]byte(":e\r"), []byte("k")})
		ok(t, "b/e: k after :e", st == 0 && topAddr(out) == "00000268")
	})
	t.Run("b/e: :b returns to top after scrolling away", func(t *testing.T) {
		out, st := hexiRunOn(t, fixEOF, [][]byte{[]byte(":e\r"), []byte("k"), []byte(":b\r")})
		ok(t, "b/e: :b returns to top", st == 0 && topAddr(out) == "00000000")
	})
	t.Run("b/e: :e on small file stays at 0, no error", func(t *testing.T) {
		out, st := hexiRunOn(t, fixSmall, [][]byte{[]byte(":e\r")})
		ok(t, "b/e: :e on small file", st == 0 && topAddr(out) == "00000000" && errorText(out) == "")
	})
	// empty file renders zero rows, so only assert clean exit + no error line
	t.Run("b/e: :e/:b on empty file: no error, quits cleanly", func(t *testing.T) {
		out, st := hexiRunOn(t, fixEmpty, [][]byte{[]byte(":e\r"), []byte(":b\r")})
		ok(t, "b/e: empty file", st == 0 && errorText(out) == "")
	})

	// ---- command-line editing (shared by Command and Search states) ----
	// prompts are single-byte (":" / "/") with no trailing space
	t.Run("prompt: ':' renders without a trailing space", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{{':'}, []byte("x")})
		ok(t, "prompt: ':' no trailing space", st == 0 && bytes.Contains(out, []byte("\x1b[24;1H:x")))
	})
	t.Run("prompt: '/' renders without a trailing space", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{{'/'}, []byte("a")})
		ok(t, "prompt: '/' no trailing space", st == 0 && bytes.Contains(out, []byte("\x1b[24;1H/a")))
	})
	t.Run("edit: insert at cursor -> aXbc", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{{':'}, []byte("a"), []byte("b"), []byte("c"), []byte("\x1b[D"), []byte("\x1b[D"), []byte("X"), []byte("\r")})
		ok(t, "edit: insert at cursor -> aXbc", st == 0 && errorText(out) == "unknown command: aXbc")
	})
	t.Run("edit: backspace guard keeps the 1-byte prompt", func(t *testing.T) {
		keys := [][]byte{{':'}, []byte("x")}
		for i := 0; i < 5; i++ {
			keys = append(keys, []byte{0x7f})
		}
		keys = append(keys, []byte("\r"))
		out, st := hexiRun(t, keys)
		ok(t, "edit: backspace guard", st == 0 && errorText(out) == "no command")
	})
	t.Run("edit: delete at cursor -> ax", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{{':'}, []byte("a"), []byte("x"), []byte("b"), []byte("\x1b[D"), []byte("\x1b[3~"), []byte("\r")})
		ok(t, "edit: delete at cursor -> ax", st == 0 && errorText(out) == "unknown command: ax")
	})
	t.Run("edit: right clamp then insert -> abz", func(t *testing.T) {
		keys := [][]byte{{':'}, []byte("a"), []byte("b")}
		for i := 0; i < 5; i++ {
			keys = append(keys, []byte("\x1b[C"))
		}
		keys = append(keys, []byte("z"), []byte("\r"))
		out, st := hexiRun(t, keys)
		ok(t, "edit: right clamp -> abz", st == 0 && errorText(out) == "unknown command: abz")
	})
	t.Run("edit: left clamp then insert -> zab", func(t *testing.T) {
		keys := [][]byte{{':'}, []byte("a"), []byte("b")}
		for i := 0; i < 5; i++ {
			keys = append(keys, []byte("\x1b[D"))
		}
		keys = append(keys, []byte("z"), []byte("\r"))
		out, st := hexiRun(t, keys)
		ok(t, "edit: left clamp -> zab", st == 0 && errorText(out) == "unknown command: zab")
	})
	t.Run("edit: ESC cancels, buffer cleared, scroll works", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{{':'}, []byte("a"), []byte("b"), []byte("c"), {0x1b}, []byte("j")})
		ok(t, "edit: ESC cancels + scroll works", st == 0 && topAddr(out) == "00000010")
	})
	t.Run("quirk: q in Command state inserts (unknown command: q)", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{{':'}, []byte("q"), []byte("\r")})
		ok(t, "quirk: q inserts", st == 0 && errorText(out) == "unknown command: q")
	})

	// ---- search ----
	// the focused item renders as one white run; a non-focused match stays red
	// (the GLIBC pair @0x493/0x49f shares row 0x490, so both are in view)
	t.Run("search: ASCII keyword renders red bg on non-focused in-view match", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte("/GLIBC\r")})
		ok(t, "search: red bg on non-focused match", st == 0 && hasRedBg(out))
	})
	// this fixture's single ELF occurrence is the magic @0x1 — all white, no red
	t.Run("search: /ELF sole visible occurrence -> whole item white, no red", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte("/ELF\r")})
		ok(t, "search: /ELF white no red", st == 0 && hasWhite(out) && !hasRedBg(out))
	})
	t.Run("search: hex keyword /0x7f454c46 focuses item white", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte("/0x7f454c46\r")})
		ok(t, "search: hex keyword focus", st == 0 && hasWhite(out))
	})
	t.Run("search: case-sensitive (/eLf not found, map cleared)", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte("/eLf\r")})
		got := errorText(out)
		ok(t, "search: /eLf case-sensitive", st == 0 && strings.HasSuffix(got, "not found") && !hasRedBg(out))
	})
	t.Run("search: not-found clears previous highlights", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte("/ELF\r"), []byte("/zzzznomatch\r")})
		ok(t, "search: not-found clears highlights", st == 0 && !hasRedBg(out))
	})
	t.Run("search: parse error keeps previous highlights", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte("/ELF\r"), []byte("/0xzz\r")})
		ok(t, "search: parse error keeps highlights", st == 0 && hasWhite(out))
	})
	t.Run("search: ESC cancels, no highlights", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte("/EL"), {0x1b}})
		ok(t, "search: ESC cancels", st == 0 && !hasRedBg(out))
	})

	// byte both changed and matched (and focused): yellow fg stacked on white bg
	t.Run("highlight: changed+matched stacks yellow-on-white (focus)", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte("/0x7f45\r"), []byte(":w 0x0 0x7f 0x1\r")})
		r, found := rowBytes(lastFrame(out), "00000000")
		ok(t, "highlight: yellow-on-white stack", st == 0 && found && bytes.Contains(r, []byte("\x1b[47m")) && bytes.Contains(r, []byte("\x1b[33m")))
	})

	// group separator spaces (every 4th byte) must never inherit a highlight;
	// an opener must always be followed immediately by the hex pair
	t.Run("highlight: no bg bleed onto separator space (white focus)", func(t *testing.T) {
		out, st := hexiRunOn(t, fixSep, [][]byte{[]byte("/0x22\r")})
		ok(t, "highlight: no separator bleed (white)", st == 0 && bytes.Contains(out, []byte("\x1b[47m22")) && !bytes.Contains(out, []byte("\x1b[47m ")))
	})
	t.Run("highlight: no bg bleed onto separator space (red match)", func(t *testing.T) {
		out, st := hexiRunOn(t, fixSep, [][]byte{[]byte("/0x22\r"), []byte("n")})
		ok(t, "highlight: no separator bleed (red)", st == 0 && bytes.Contains(out, []byte("\x1b[41m22")) && !bytes.Contains(out, []byte("\x1b[41m ")))
	})

	// ---- :w (writes go straight to the file; there is no save command) ----
	t.Run(":w: written row turns yellow", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte(":w 0x100 0xabab 0x2\r")})
		r, found := rowBytes(lastFrame(out), "00000100")
		ok(t, ":w: written row yellow", st == 0 && found && bytes.Contains(r, []byte("\x1b[33m")))
	})
	expectError(t, ":w size 0 errors (length rule catches it)", runConfig{}, [][]byte{[]byte(":w 0x0 0x1 0x0\r")}, "value needs 1 bytes but size is 0")

	fi, err := os.Stat(fixBase)
	if err != nil {
		t.Fatalf("stat base fixture: %v", err)
	}
	l := fi.Size()
	t.Run(":w exactly at EOF (addr=len-8, size=8) succeeds", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte(fmt.Sprintf(":w 0x%x 0x0102030405060708 0x8\r", l-8))})
		ok(t, ":w exactly at EOF succeeds", st == 0 && errorText(out) == "")
	})
	expectError(t, ":w one past EOF (addr=len-7, size=8)", runConfig{}, [][]byte{[]byte(fmt.Sprintf(":w 0x%x 0x1 0x8\r", l-7))}, "write out of bounds")

	// value/size length mismatch is rejected — no zero padding, no truncation; a failed write touches neither the file nor the yellow highlight. md5Before snapshots AFTER the earlier successful :w writes above.
	md5Before := md5File(fixBase)
	t.Run(":w: value shorter than size errors (no zero padding)", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte(":w 0x100 0xab 0x2\r")})
		ok(t, ":w: short value errors", st == 0 && errorText(out) == "value needs 1 bytes but size is 2" &&
			md5File(fixBase) == md5Before && !bytes.Contains(out, []byte("\x1b[33m")))
	})
	t.Run(":w: value longer than size errors (no truncation)", func(t *testing.T) {
		out, st := hexiRun(t, [][]byte{[]byte(":w 0x200 0x1234 0x1\r")})
		ok(t, ":w: long value errors", st == 0 && errorText(out) == "value needs 2 bytes but size is 1" &&
			md5File(fixBase) == md5Before && !bytes.Contains(out, []byte("\x1b[33m")))
	})

	t.Run(":w: yellow survives scroll away and back", func(t *testing.T) {
		keys := [][]byte{[]byte(":w 0x100 0xabab 0x2\r")}
		for i := 0; i < 17; i++ {
			keys = append(keys, []byte("j"))
		}
		for i := 0; i < 17; i++ {
			keys = append(keys, []byte("k"))
		}
		out, st := hexiRun(t, keys)
		r, found := rowBytes(lastFrame(out), "00000100")
		ok(t, ":w: yellow survives scroll", st == 0 && topAddr(out) == "00000000" && found && bytes.Contains(r, []byte("\x1b[33m")))
	})

	expectError(t, ":s is removed (unknown command)", runConfig{}, [][]byte{[]byte(":s\r")}, "unknown command: s")

	// writes land on disk immediately — no save step exists. Fresh copy of the pristine source into fixSaved.
	// :0x2b0 centers to offset 0x200, keeping both checked rows (0x200/0x300) in one frame.
	copyFile(sourceBinary, fixSaved)
	var savedOut []byte
	t.Run(":w disk-write battery", func(t *testing.T) {
		out, st := hexiRunOn(t, fixSaved, [][]byte{
			[]byte(":0x2b0\r"),
			[]byte(":w 0x200 0x04030201 0x4\r"),
			[]byte(":w 0x300 0x0807060504030201 0x8\r"),
			[]byte(":w 0x400 0x00a0 0x2\r"),
			[]byte(":w 0x3e8 0x0000 0x2\r"),
		})
		savedOut = out
		ok(t, ":w: session exits cleanly", st == 0)
	})

	saved, err := os.ReadFile(fixSaved) // read after the write battery above
	if err != nil {
		t.Fatalf("read saved fixture: %v", err)
	}
	savedBytes := func(off, n int64) []byte { return saved[off : off+n] }

	t.Run(":w: little-endian 4-byte fill on disk (no save)", func(t *testing.T) {
		ok(t, ":w: 4-byte fill on disk", bytes.Equal(savedBytes(0x200, 4), []byte("\x01\x02\x03\x04")))
	})
	t.Run(":w: 8-byte fill on disk (no save)", func(t *testing.T) {
		ok(t, ":w: 8-byte fill on disk", bytes.Equal(savedBytes(0x300, 8), []byte("\x01\x02\x03\x04\x05\x06\x07\x08")))
	})
	// explicit zeros are honored, not rejected (literal byte count = size)
	t.Run(":w: 0x00a0 counts as its literal 2 bytes on disk", func(t *testing.T) {
		ok(t, ":w: literal zero-counted bytes", bytes.Equal(savedBytes(0x400, 2), []byte("\xa0\x00")))
	})
	t.Run(":w: 0x0000 zero-fills on disk (source byte was non-zero)", func(t *testing.T) {
		src, err := os.ReadFile(sourceBinary) // pre-state assertion reads the pristine source
		if err != nil {
			t.Fatalf("read source binary: %v", err)
		}
		srcAt3e8 := src[0x3E8:0x3EA]
		ok(t, ":w: zero-fill on disk", !bytes.Equal(srcAt3e8, []byte("\x00\x00")) && bytes.Equal(savedBytes(0x3E8, 2), []byte("\x00\x00")))
	})
	t.Run(":w: file changed on disk without any save", func(t *testing.T) {
		ok(t, ":w: file changed on disk", md5File(fixSaved) != md5Start)
	})
	t.Run(":w: both written rows yellow in same session", func(t *testing.T) {
		r2, f2 := rowBytes(lastFrame(savedOut), "00000200")
		r3, f3 := rowBytes(lastFrame(savedOut), "00000300")
		ok(t, ":w: both rows yellow", f2 && bytes.Contains(r2, []byte("\x1b[33m")) && f3 && bytes.Contains(r3, []byte("\x1b[33m")))
	})

	// zero-size file: opens with an empty view, :w errors, q quits cleanly
	t.Run(":w on empty file errors", func(t *testing.T) {
		out, st := hexiRunOn(t, fixEmpty, [][]byte{[]byte(":w 0x0 0x1 0x1\r")})
		ok(t, ":w on empty file errors", st == 0 && errorText(out) == "write out of bounds")
	})
	t.Run("empty file: opens and quits cleanly", func(t *testing.T) {
		out, st := hexiRunOn(t, fixEmpty, [][]byte{[]byte("q")})
		ok(t, "empty file: clean quit", st == 0 && errorText(out) == "")
	})
}
