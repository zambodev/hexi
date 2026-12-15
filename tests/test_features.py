#!/usr/bin/env python3
"""Feature tests for hexi: scrolling, goto/b-e jumps, command-line editing, search, highlights, :w writes."""

import os
import shutil

import harness  # attribute access needed: setup_fixtures() sets MD5_START at runtime
from harness import (check, expect_error, run, last_frame, row_bytes, top_addr,
                     error_text, has_red_bg, has_white, md5,
                     BASE, SOURCE, SAVED, SMALL, EMPTY, EOF, SEP,
                     setup_fixtures, summarize)


def test_features():
    # ---- scrolling (j/k/arrows, clamps, maxOffset) ----
    out, st = run([b"j"])
    check("scroll: j -> 00000010", st == 0 and top_addr(out) == "00000010")
    out, st = run([b"j", b"j"])
    check("scroll: jj -> 00000020", st == 0 and top_addr(out) == "00000020")
    out, st = run([b"j"] * 10)
    check("scroll: ten j -> 000000a0", st == 0 and top_addr(out) == "000000a0")
    out, st = run([b"k"])
    check("scroll: k clamps at 0", st == 0 and top_addr(out) == "00000000")
    out, st = run([b"\x1b[B"])
    check("scroll: Down arrow", st == 0 and top_addr(out) == "00000010")
    out, st = run([b"\x1b[B", b"\x1b[A"])
    check("scroll: Up arrow back to 0", st == 0 and top_addr(out) == "00000000")
    # file smaller than one screen: already filled, j is a no-op (fill clamp)
    out, st = run([b"j"] * 10, path=SMALL)
    check("scroll: small file ignores j (screen already full)", st == 0
          and top_addr(out) == "00000000")
    out, st = run([b"j", b"j", b"k"], path=SMALL)
    check("scroll: small file down then up stays at 0", st == 0
          and top_addr(out) == "00000000")
    # fill clamp at the bottom: 1000-byte file, 24-row window -> full = 616
    out, st = run([b"j"] * 50, path=EOF)
    check("scroll: j clamps to fill bound (top 00000268, full screen)", st == 0
          and top_addr(out) == "00000268")
    out, st = run([b"j"] * 60, path=EOF)
    check("scroll: further j stays clamped", st == 0 and top_addr(out) == "00000268")
    out, st = run([b"\x1b[B"] * 50, path=EOF)
    check("scroll: Down arrow clamps to fill bound too", st == 0
          and top_addr(out) == "00000268")

    # ---- goto ----
    out, st = run([b":0x100\r"])
    check("goto: :0x100 -> top 00000100", st == 0 and top_addr(out) == "00000100")
    out, st = run([b":0x2\r"])
    check("goto: :0x2 snaps to row 0", st == 0 and top_addr(out) == "00000000")
    out, st = run([b":0x105\r"])
    check("goto: :0x105 snaps to 00000100", st == 0 and top_addr(out) == "00000100")
    out, st = run([b":0x17\r"], path=SMALL)
    check("goto: small :0x17 -> 00000010", st == 0 and top_addr(out) == "00000010")
    out, st = run([b":0x100\r", b"j"])
    check("goto: then scroll -> 00000110", st == 0 and top_addr(out) == "00000110")

    # ---- :e / :b (jump to end/beginning) ----
    out, st = run([b":e\r"], path=EOF)
    check("b/e: :e clamps to fill bound (top 00000268)", st == 0
          and top_addr(out) == "00000268" and error_text(out) is None)
    out, st = run([b":e\r", b"k"], path=EOF)
    check("b/e: k after :e steps back one row (top 00000258)", st == 0
          and top_addr(out) == "00000258")
    out, st = run([b":e\r", b"k", b":b\r"], path=EOF)
    check("b/e: :b returns to top after scrolling away", st == 0
          and top_addr(out) == "00000000")
    out, st = run([b":e\r"], path=SMALL)
    check("b/e: :e on small file stays at 0, no error", st == 0
          and top_addr(out) == "00000000" and error_text(out) is None)
    # empty file renders zero rows, so only assert clean exit + no error line
    out, st = run([b":e\r", b":b\r"], path=EMPTY)
    check("b/e: :e/:b on empty file: no error, quits cleanly", st == 0
          and error_text(out) is None)

    # ---- command-line editing (shared by Command and Search states) ----
    # prompts are single-byte (":" / "/") with no trailing space
    out, st = run([b":", b"x"])
    check("prompt: ':' renders without a trailing space", st == 0
          and b"\x1b[24;1H:x" in out)
    out, st = run([b"/", b"a"])
    check("prompt: '/' renders without a trailing space", st == 0
          and b"\x1b[24;1H/a" in out)
    out, st = run([b":", b"a", b"b", b"c", b"\x1b[D", b"\x1b[D", b"X", b"\r"])
    check("edit: insert at cursor -> aXbc", st == 0
          and error_text(out) == "unknown command: aXbc")
    out, st = run([b":", b"x"] + [b"\x7f"] * 5 + [b"\r"])
    check("edit: backspace guard keeps the 1-byte prompt", st == 0
          and error_text(out) == "no command")
    out, st = run([b":", b"a", b"x", b"b", b"\x1b[D", b"\x1b[3~", b"\r"])
    check("edit: delete at cursor -> ax", st == 0
          and error_text(out) == "unknown command: ax")
    out, st = run([b":", b"a", b"b"] + [b"\x1b[C"] * 5 + [b"z", b"\r"])
    check("edit: right clamp then insert -> abz", st == 0
          and error_text(out) == "unknown command: abz")
    out, st = run([b":", b"a", b"b"] + [b"\x1b[D"] * 5 + [b"z", b"\r"])
    check("edit: left clamp then insert -> zab", st == 0
          and error_text(out) == "unknown command: zab")
    out, st = run([b":", b"a", b"b", b"c", b"\x1b", b"j"])
    check("edit: ESC cancels, buffer cleared, scroll works", st == 0
          and top_addr(out) == "00000010")
    out, st = run([b":", b"q", b"\r"])
    check("quirk: q in Command state inserts (unknown command: q)", st == 0
          and error_text(out) == "unknown command: q")

    # ---- search ----
    # the focused item renders as one white run; a non-focused match stays red
    out, st = run([b"/the\r"])
    check("search: ASCII keyword renders red bg on non-focused in-view match",
          st == 0 and has_red_bg(out))
    # /ELF's only other occurrence (0x39e3c) is off-screen, so nothing red stays
    out, st = run([b"/ELF\r"])
    check("search: /ELF sole visible occurrence -> whole item white, no red", st == 0
          and has_white(out) and not has_red_bg(out))
    out, st = run([b"/0x7f454c46\r"])
    check("search: hex keyword /0x7f454c46 focuses item white", st == 0
          and has_white(out))
    out, st = run([b"/eLf\r"])
    got = error_text(out)
    check("search: case-sensitive (/eLf not found, map cleared)", st == 0
          and got is not None and got.endswith("not found") and not has_red_bg(out))
    out, st = run([b"/ELF\r", b"/zzzznomatch\r"])
    check("search: not-found clears previous highlights", st == 0
          and not has_red_bg(out))
    out, st = run([b"/ELF\r", b"/0xzz\r"])
    check("search: parse error keeps previous highlights", st == 0
          and has_white(out))
    out, st = run([b"/EL", b"\x1b"])
    check("search: ESC cancels, no highlights", st == 0 and not has_red_bg(out))
    # byte both changed and matched (and focused): yellow fg stacked on white bg
    out, st = run([b"/0x7f45\r", b":w 0x0 0x7f 0x1\r"])
    r = row_bytes(last_frame(out), "00000000")
    check("highlight: changed+matched stacks yellow-on-white (focus)", st == 0
          and r is not None and b"\x1b[47m" in r and b"\x1b[33m" in r)
    # group separator spaces (every 4th byte) must never inherit a highlight;
    # an opener must always be followed immediately by the hex pair
    out, st = run([b"/0x22\r"], path=SEP)
    check("highlight: no bg bleed onto separator space (white focus)", st == 0
          and b"\x1b[47m22" in out and b"\x1b[47m " not in out)
    out, st = run([b"/0x22\r", b"n"], path=SEP)
    check("highlight: no bg bleed onto separator space (red match)", st == 0
          and b"\x1b[41m22" in out and b"\x1b[41m " not in out)

    # ---- :w (writes go straight to the file; there is no save command) ----
    out, st = run([b":w 0x100 0xabab 0x2\r"])
    r = row_bytes(last_frame(out), "00000100")
    check(":w: written row turns yellow", st == 0
          and r is not None and b"\x1b[33m" in r)
    expect_error(":w size 0 errors (length rule catches it, no longer a no-op)",
                 [b":w 0x0 0x1 0x0\r"], "value needs 1 bytes but size is 0")
    L = os.path.getsize(BASE)
    out, st = run([(":w 0x%x 0x0102030405060708 0x8\r" % (L - 8)).encode()])
    check(":w exactly at EOF (addr=len-8, size=8) succeeds", st == 0
          and error_text(out) is None)
    expect_error(":w one past EOF (addr=len-7, size=8)",
                 [(":w 0x%x 0x1 0x8\r" % (L - 7)).encode()], "write out of bounds")

    # value/size length mismatch is rejected — no zero padding, no truncation;
    # a failed write touches neither the file nor the yellow highlight
    md5_before = md5(BASE)
    out, st = run([b":w 0x100 0xab 0x2\r"])
    check(":w: value shorter than size errors (no zero padding)", st == 0
          and error_text(out) == "value needs 1 bytes but size is 2"
          and md5(BASE) == md5_before and b"\x1b[33m" not in out)
    out, st = run([b":w 0x200 0x1234 0x1\r"])
    check(":w: value longer than size errors (no truncation)", st == 0
          and error_text(out) == "value needs 2 bytes but size is 1"
          and md5(BASE) == md5_before and b"\x1b[33m" not in out)

    out, st = run([b":w 0x100 0xabab 0x2\r"] + [b"j"] * 17 + [b"k"] * 17)
    r = row_bytes(last_frame(out), "00000100")
    check(":w: yellow survives scroll away and back", st == 0
          and top_addr(out) == "00000000"
          and r is not None and b"\x1b[33m" in r)

    expect_error(":s is removed (unknown command)", [b":s\r"],
                 "unknown command: s")

    # writes land on disk immediately — no save step exists
    shutil.copyfile(SOURCE, SAVED)
    out, st = run([b":0x200\r",
                   b":w 0x200 0x04030201 0x4\r",
                   b":w 0x300 0x0807060504030201 0x8\r",
                   b":w 0x400 0x00a0 0x2\r",
                   b":w 0x3e8 0x0000 0x2\r"], path=SAVED)
    saved = open(SAVED, "rb").read()
    check(":w: little-endian 4-byte fill on disk (no save)", st == 0
          and saved[0x200:0x204] == b"\x01\x02\x03\x04")
    check(":w: 8-byte fill on disk (no save)",
          saved[0x300:0x308] == b"\x01\x02\x03\x04\x05\x06\x07\x08")
    # explicit zeros are honored, not rejected (literal byte count = size)
    check(":w: 0x00a0 counts as its literal 2 bytes on disk", st == 0
          and saved[0x400:0x402] == b"\xa0\x00")
    src_at_3e8 = open(SOURCE, "rb").read()[0x3E8:0x3EA]
    check(":w: 0x0000 zero-fills on disk (source byte was non-zero)", st == 0
          and src_at_3e8 != b"\x00\x00"
          and saved[0x3E8:0x3EA] == b"\x00\x00")
    check(":w: file changed on disk without any save", md5(SAVED) != harness.MD5_START)
    r2 = row_bytes(last_frame(out), "00000200")
    r3 = row_bytes(last_frame(out), "00000300")
    check(":w: both written rows yellow in same session", st == 0
          and r2 is not None and b"\x1b[33m" in r2
          and r3 is not None and b"\x1b[33m" in r3)

    # zero-size file: opens with an empty view, :w errors, q quits cleanly
    out, st = run([b":w 0x0 0x1 0x1\r"], path=EMPTY)
    check(":w on empty file errors", st == 0
          and error_text(out) == "write out of bounds")
    out, st = run([b"q"], path=EMPTY)
    check("empty file: opens and quits cleanly", st == 0 and error_text(out) is None)


def main():
    setup_fixtures()
    test_features()
    summarize()


if __name__ == "__main__":
    main()