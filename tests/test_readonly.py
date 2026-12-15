#!/usr/bin/env python3
"""Read-only file tests: a file we may not write still opens for browsing,
and `:w` is refused with the red `! read only file` error (nothing lands on
disk). Skipped gracefully when running as root — permission bits don't bind."""

import os

from harness import (RO, check, error_text, expect_error, run, setup_fixtures,
                     summarize, top_addr)


def write_denied():
    """True iff opening the RO fixture for writing actually fails here."""
    try:
        fd = os.open(RO, os.O_WRONLY)
        os.close(fd)
        return False
    except PermissionError:
        return True


def test_readonly():
    # opens and renders normally despite mode 0444
    out, st = run([], path=RO)
    check("readonly: read-only file opens and renders", st == 0
          and top_addr(out) == "00000000" and error_text(out) is None)

    # :w is refused up front — even before operand parsing (bare `:w` gets the
    # same error, not the usage message)
    expect_error("readonly: bare :w reports read only file", [b":w\r"],
                 "read only file", path=RO)
    expect_error("readonly: :w with operands reports read only file",
                 [b":w 0x0 0xaa 0x1\r"], "read only file", path=RO)

    # and nothing was written: the fixture still holds its original bytes
    with open(RO, "rb") as f:
        check("readonly: refused :w left the file untouched",
              f.read() == bytes(range(64)))


def main():
    setup_fixtures()
    if not write_denied():
        print("SKIP readonly checks: writes to %s are not denied (root?)" % RO)
        summarize()
    test_readonly()
    summarize()


if __name__ == "__main__":
    main()