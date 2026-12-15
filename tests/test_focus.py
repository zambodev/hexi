#!/usr/bin/env python3
"""Focus/navigation tests for hexi: n/p match cycling, whole-item white highlight spans."""

from harness import (check, run, last_frame, row_bytes, top_addr,
                     error_text, has_red_bg, has_white,
                     setup_fixtures, summarize)


def test_focus():
    # fixture facts: "ELF" matches at 0x1 and 0x39e3c; "the" at 0x6ca0, 0x6cb2, ...
    out, st = run([b"/ELF\r"])
    r = row_bytes(last_frame(out), "00000000")
    # the focused item spans ALL bytes of "ELF" @0x1-0x3: one white run in
    # each pane, and no red left anywhere in row 0 (its only match)
    check("focus: /ELF from top focuses 0x1 (whole item white in both panes)", st == 0
          and top_addr(out) == "00000000"
          and r is not None and b"\x1b[47m454c46\x1b[49m" in r   # hex pane run
          and b"\x1b[47mELF\x1b[49m" in r                        # ascii pane run
          and b"\x1b[41m" not in r)

    out, st = run([b"/ELF\r", b"n"])
    r = row_bytes(last_frame(out), "00039e30")
    # match @0x39e3c lands at idx 12 of this row: whole 3-byte item white
    check("focus: n off-screen match -> scroll, whole item white on top (00039e30)", st == 0
          and top_addr(out) == "00039e30"
          and r is not None and b"\x1b[47m454c46" in r   # hex pane run (idx 12-14)
          and b"\x1b[47mELF" in r                        # ascii pane run
          and b"\x1b[41m" not in r)

    out, st = run([b"/ELF\r", b"n", b"n"])
    r = row_bytes(last_frame(out), "00000000")
    check("focus: n past last match wraps to first", st == 0
          and top_addr(out) == "00000000"
          and r is not None and b"\x1b[47m" in r)

    out, st = run([b"/the\r"])
    r = row_bytes(last_frame(out), "00006ca0")
    check("focus: submit auto-scrolls to first match below window", st == 0
          and top_addr(out) == "00006ca0"
          and r is not None and b"\x1b[47m" in r)

    out, st = run([b"/the\r", b"n"])
    r = row_bytes(last_frame(out), "00006cb0")
    check("focus: n in-window moves highlight without scrolling", st == 0
          and top_addr(out) == "00006ca0"
          and r is not None and b"\x1b[47m" in r)

    out, st = run([b"n"])
    check("focus: n without search is a silent no-op", st == 0
          and top_addr(out) == "00000000" and not has_white(out)
          and error_text(out) is None)

    out, st = run([b"/n\r"])
    check("focus: 'n' stays typeable in SearchState (/n finds letter n)", st == 0
          and error_text(out) is None and has_red_bg(out))

    out, st = run([b"/zzzznomatch\r"])
    check("focus: not-found clears focus (no white anywhere)", st == 0
          and b"\x1b[47m" not in out)

    out, st = run([b"/ELF\r", b"/0xzz\r"])
    r = row_bytes(last_frame(out), "00000000")
    check("focus: parse error keeps focus", st == 0
          and r is not None and b"\x1b[47m" in r)

    out, st = run([b"/ELF\r", b"p"])
    r = row_bytes(last_frame(out), "00039e30")
    check("focus: p from first match wraps to last (0x39e3c, row on top)", st == 0
          and top_addr(out) == "00039e30"
          and r is not None and b"\x1b[47m" in r)

    out, st = run([b"/ELF\r", b"n", b"p"])
    r = row_bytes(last_frame(out), "00000000")
    check("focus: n then p round-trips back to the first match", st == 0
          and top_addr(out) == "00000000"
          and r is not None and b"\x1b[47m" in r)

    out, st = run([b"/the\r", b"p"])
    r = row_bytes(last_frame(out), "00485ea0")
    check("focus: p from first 'the' match wraps to the last (0x485ea9)", st == 0
          and top_addr(out) == "00485ea0"
          and r is not None and b"\x1b[47m" in r)

    out, st = run([b"p"])
    check("focus: p without search is a silent no-op", st == 0
          and top_addr(out) == "00000000" and not has_white(out)
          and error_text(out) is None)

    out, st = run([b"/p\r"])
    r = row_bytes(last_frame(out), "00000a60")
    # next 'p' match (0xc07) is below the window, so only the white focus shows
    check("focus: 'p' stays typeable in SearchState (/p focuses first p at 0xa60)", st == 0
          and error_text(out) is None
          and r is not None and b"\x1b[47m70\x1b[49m" in r)


def main():
    setup_fixtures()
    test_focus()
    summarize()


if __name__ == "__main__":
    main()
