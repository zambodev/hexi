#!/usr/bin/env python3
"""Help tests for hexi: CLI -h/--help pages and the in-app :h popup."""

import re
import subprocess

from harness import (BIN, check, run, error_text, top_addr,
                     has_white, run_single, setup_fixtures, summarize)


def test_help():
    # CLI: -h/--help anywhere in the args -> page on stdout, exit 0 (no TTY
    # or existing file needed; the scan runs before any file handling)
    def cli_ok(r):
        return (r.returncode == 0 and b"usage: hexi" in r.stdout
                and b":w <0xaddr>" in r.stdout and b"panic" not in r.stderr)

    for flag in ("-h", "--help"):
        check("cli: %s alone prints the help page, exits 0" % flag,
              cli_ok(subprocess.run([BIN, flag], capture_output=True, timeout=5)))
        check("cli: %s after a bogus file arg still helps (anywhere)" % flag,
              cli_ok(subprocess.run(
                  [BIN, "/nonexistent/definitely/not/here", flag],
                  capture_output=True, timeout=5)))

    # :h opens the popup listing modes and commands inside a bordered box.
    # The harness's trailing ESC closes it again before quit (dump returns),
    # so locate the popup frame in the whole output, not just the last one.
    out, st = run([b":h\r"])
    popup = next((f for f in out.split(b"\x1b[2J\x1b[H")
                  if b"vim-like hex editor" in f), None)
    check("help: :h opens popup with reference content", st == 0
          and popup is not None
          and b"Modes:" in popup and b":w <0xaddr>" in popup
          and re.search(rb"\+-{3,}\+", popup) is not None
          and error_text(out) is None)

    # any key closes the popup; the dump beneath returns with search intact
    out, st = run([b"/ELF\r", b":h\r", b"x"])
    check("help: any key closes popup, dump + highlight intact", st == 0
          and top_addr(out) == "00000000" and has_white(out))

    # Ctrl-C from the popup quits immediately (exit 0, no trailing q needed)
    check("help: Ctrl-C from popup quits", run_single([b":h\r", b"\x03"]) == 0)


def main():
    setup_fixtures()
    test_help()
    summarize()


if __name__ == "__main__":
    main()
