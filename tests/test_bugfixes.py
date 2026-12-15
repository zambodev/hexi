#!/usr/bin/env python3
"""Regression tests for hexi: CLI usage, inert high bytes, signed operands, Ctrl-C handling."""

import subprocess

from harness import (BIN, check, expect_error, run, error_in_last_frame,
                     top_addr, run_single, setup_fixtures, summarize)


def test_bugfixes():
    # B1: no file argument -> usage on stderr, exit 1, no panic
    p = subprocess.run([BIN], capture_output=True, timeout=5)
    check("bugfix: no-arg prints usage and exits 1 (no panic)",
          p.returncode == 1 and b"usage" in p.stderr and b"panic" not in p.stderr)

    # B2: raw bytes 0x80-0x84 are inert (used to dispatch as keyUp..keyDelete)
    out, st = run([b"\x81", b"\x82", b"\x83", b"\x84"])
    check("bugfix: high bytes 0x81-0x84 cause no phantom motion", st == 0
          and top_addr(out) == "00000000")

    # B2: high bytes stay untypeable (deliberate) — /é still yields no keyword
    expect_error("bugfix: high bytes not inserted (/\xc3\xa9 -> no keyword)",
                 [b"/\xc3\xa9\r"], "no keyword")

    # B3: signed value operands are rejected
    expect_error("bugfix: :w negative value rejected", [b":w 0x0 0x-1 0x2\r"],
                 "value must be non-negative: 0x-1")
    expect_error("bugfix: :w positive-signed value rejected", [b":w 0x0 0x+5 0x1\r"],
                 "value must be non-negative: 0x+5")

    # B4: Ctrl-C quits from Normal state (no trailing q needed)
    check("bugfix: Ctrl-C quits from Normal", run_single([b"\x03"]) == 0)

    # B4: Ctrl-C cancels the mode in Command state ('j' then scrolls)
    out, st = run([b":", b"\x03", b"j"])
    check("bugfix: Ctrl-C cancels Command state (j scrolls after)", st == 0
          and not error_in_last_frame(out) and top_addr(out) == "00000010")

    # B4: Ctrl-C cancels the mode in Search state
    out, st = run([b"/", b"\x03", b"j"])
    check("bugfix: Ctrl-C cancels Search state (j scrolls after)", st == 0
          and not error_in_last_frame(out) and top_addr(out) == "00000010")


def main():
    setup_fixtures()
    test_bugfixes()
    summarize()


if __name__ == "__main__":
    main()
