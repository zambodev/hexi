#!/usr/bin/env python3
"""Error-state tests for hexi: every command-bar error message and dismissal."""

from harness import (check, expect_error, run, error_in_last_frame, top_addr,
                     SMALL, setup_fixtures, summarize)


def test_errors():
    NOT_FOUND = "[" + " ".join(str(b) for b in b"zzzznomatch") + "] not found"
    cases = [
        ("error: bare ':'", [b":\r"], "no command"),
        ("error: unknown command :xyz", [b":xyz\r"], "unknown command: xyz"),
        ("error: unknown command :100", [b":100\r"], "unknown command: 100"),
        ("error: removed :write", [b":write\r"], "unknown command: write"),
        ("error: removed :save", [b":save\r"], "unknown command: save"),
        ("error: ': foo' -> unknown command: foo (Fields quirk)", [b": foo\r"], "unknown command: foo"),
        ("error: :w too few args", [b":w 0x1 0x2\r"],
         "usage: w <0x-addr> <0x-value> <0x-size> in hex"),
        ("error: :w address missing 0x", [b":w 100 0xab 0x2\r"],
         "address requires 0x prefix: 100"),
        ("error: :w value missing 0x", [b":w 0x100 ab 0x2\r"],
         "value requires 0x prefix: ab"),
        ("error: :w size missing 0x", [b":w 0x100 0xab 2\r"],
         "size requires 0x prefix: 2"),
        ("error: :w invalid hex address", [b":w 0xzz 0xab 0x2\r"],
         'invalid address: strconv.ParseInt: parsing "zz": invalid syntax'),
        ("error: :w out of bounds", [b":w 0xdeaddead 0x1 0x1\r"],
         "write out of bounds"),
        ("error: :w negative size", [b":w 0x0 0x1 0x-1\r"],
         "write out of bounds"),
        ("error: :w negative address", [b":w 0x-1 0x1 0x1\r"],
         "write out of bounds"),
        ("error: :w int64 overflow", [b":w 0x7fffffffffffffff 0x1 0x2\r"],
         "write out of bounds"),
        ("error: :w size > 8 (fill buffer)", [b":w 0x0 0x1 0x10\r"],
         "size too large: max 8 bytes"),
        ("error: goto bare :0x", [b":0x\r"],
         'invalid address: strconv.ParseInt: parsing "": invalid syntax'),
        ("error: goto negative", [b":0x-5\r"], "address out of bounds: 0x-5"),
        ("error: search bare '/'", [b"/\r"], "no keyword"),
        ("error: search invalid hex", [b"/0xzz\r"], 'invalid hex keyword: "0xzz"'),
        ("error: search odd-length hex", [b"/0xabc\r"], 'invalid hex keyword: "0xabc"'),
        # regression: bare /0x decodes to an EMPTY keyword; Search(data, [])
        # would loop forever (bytes.Index always returns 0) — fuzz found this
        ("error: search bare /0x (empty keyword hang)", [b"/0x\r"],
         'invalid hex keyword: "0x"'),
        ("error: search not found (%v on []byte quirk)", [b"/zzzznomatch\r"], NOT_FOUND),
    ]
    for name, keys, expected in cases:
        expect_error(name, keys, expected)
    # goto past EOF on a 40-byte file: row start 0x30 (48) holds no data.
    # NOTE: :0x20 used to error too (maxOffset was len-17); it is now accepted —
    # the final-row regression check lives in test_bugfixes.py
    expect_error("error: goto past EOF on small file", [b":0x30\r"],
                 "address out of bounds: 0x30", path=SMALL)

    # any keypress dismisses the error (and is consumed); the next key works
    out, st = run([b":xyz\r", b"j", b"j"])
    check("error: dismissed by keypress, then scroll works", st == 0
          and not error_in_last_frame(out) and top_addr(out) == "00000010")


def main():
    setup_fixtures()
    test_errors()
    summarize()


if __name__ == "__main__":
    main()