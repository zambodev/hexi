#!/usr/bin/env python3
"""Error-state and fill-priority tests for hexi: ':'/'/' priority from ErrorState, Ctrl-C."""

from harness import (check, run, top_addr, has_white, error_in_last_frame,
                     run_single, EOF, setup_fixtures, summarize)


def test_priority():
    # fill-priority: focusing a match near EOF scrolls just enough to fill
    # the screen instead of top-aligning (616 = 1000 - 24*16)
    out, st = run([b"/ZZEOFMARK\r"], path=EOF)
    check("fill: near-EOF focus fills screen (top 00000268, match visible)",
          st == 0 and top_addr(out) == "00000268" and has_white(out)
          and not error_in_last_frame(out))

    # error state: ':' switches straight into Command mode
    out, st = run([b":xyz\r", b":0x20\r"])
    check("priority: ':' from error enters Command (goto 0x20 works)", st == 0
          and top_addr(out) == "00000020" and not error_in_last_frame(out))

    # error state: '/' switches straight into Search mode
    out, st = run([b":xyz\r", b"/the\r"])
    check("priority: '/' from error enters Search (search runs)", st == 0
          and has_white(out) and not error_in_last_frame(out))

    # error state: Ctrl-C quits immediately (no trailing q needed)
    check("priority: Ctrl-C from error quits", run_single([b":xyz\r", b"\x03"]) == 0)


def main():
    setup_fixtures()
    test_priority()
    summarize()


if __name__ == "__main__":
    main()
