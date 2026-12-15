#!/usr/bin/env python3
"""Smoke tests for hexi: startup render, quit, missing-file exit."""

from harness import (check, run, run_startup, frame_count, top_addr,
                     setup_fixtures, summarize)


def test_smoke():
    out, st = run([])
    check("smoke: q quits with exit 0", st == 0)
    check("smoke: renders a frame", frame_count(out) >= 1)
    check("smoke: first row is 00000000", top_addr(out) == "00000000")
    out, st = run_startup("/nonexistent/definitely/not/here")
    check("smoke: missing file exits non-zero", st != 0)


def main():
    setup_fixtures()
    test_smoke()
    summarize()


if __name__ == "__main__":
    main()