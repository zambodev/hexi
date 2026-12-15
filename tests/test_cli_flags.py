#!/usr/bin/env python3
"""CLI flag tests for hexi: -m/--memory and -s/--size validation errors."""

import subprocess

from harness import (BIN, check, SMALL,
                     setup_fixtures, summarize)


def test_cli_flags():
    # -m/--memory + -s/--size memory-mode arg validation runs before any
    # file/TTY//dev/mem handling, so every misuse is testable without root.
    def cli_err(args, needle):
        r = subprocess.run([BIN] + args, capture_output=True, timeout=5)
        check("cli: %s -> exit 1 + %r on stderr" % (" ".join(args), needle.decode()),
              r.returncode == 1 and needle in r.stderr and b"panic" not in r.stderr)

    cli_err(["-m", "0x1000"], b"usage")                      # -s required
    cli_err(["--memory=0x1000"], b"usage")                   # = form, same rule
    cli_err(["-s", "0x10"], b"-s requires -m")               # -m required
    cli_err(["--size=0x10"], b"-s requires -m")
    cli_err(["-m", "0x1000", "-s", "0x10", SMALL], b"cannot combine")  # file + -m
    cli_err(["-m"], b"missing value for -m")                 # dangling flag
    cli_err(["-m", "xyz", "-s", "0x10"], b"requires 0x prefix")
    cli_err(["--memory=abc", "--size=0x10"], b"address requires 0x prefix")
    cli_err(["-m", "0x1000", "-s", "abc"], b"size requires 0x prefix")
    cli_err(["-m", "0x1000", "-s", "0x0"], b"size must be positive")
    cli_err(["-m", "0x-1", "-s", "0x10"], b"non-negative")

    # help page now documents the memory-mode flags
    r = subprocess.run([BIN, "--help"], capture_output=True, timeout=5)
    check("cli: --help lists -m/-s memory mode",
          r.returncode == 0 and b"-m <0xaddr> -s <size>" in r.stdout
          and b"/dev/mem" in r.stdout)


def main():
    setup_fixtures()
    test_cli_flags()
    summarize()


if __name__ == "__main__":
    main()
