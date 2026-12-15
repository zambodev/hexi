#!/usr/bin/env python3
"""Seeded random-input fuzz tests for hexi: no panics, clean exits."""

import random

from harness import (check, run, SMALL,
                     setup_fixtures, summarize)


def test_fuzz():
    random.seed(42)
    pool = [b"a", b"b", b"x", b"z", b"0", b"1", b" ", b":", b"/", b"w", b"s",
            b"q", b"n", b"p", b"\r", b"\x1b", b"\x1b[A", b"\x1b[B", b"\x1b[C",
            b"\x1b[D", b"\x1b[3~", b"\x7f", b"\x08", b"\t", b"\x00",
            b"\x0c", b"\xff", b"\x80"]

    def batches(n, spread):
        # each element is 1..spread tokens coalesced into ONE write, so the
        # app sees multi-byte reads (escape-sequence look-ahead paths included)
        return [b"".join(random.choice(pool) for _ in range(random.randint(1, spread)))
                for _ in range(n)]

    # Invariants: no panic/goroutine dump, clean exit 0. (A session may quit
    # early if the fuzz presses `q` in Normal state — that is legitimate, so
    # frame counts are not enforced here.)
    bad = []
    sessions = 60
    for i in range(sessions):
        out, st = run(batches(25, 3), quiet=0.03)
        if b"panic:" in out or b"goroutine" in out or st != 0:
            bad.append((i, st))
    check("fuzz: %d seeded sessions x 25 coalesced keys (no panic, exit 0)" % sessions,
          not bad)
    if bad:
        print("    bad sessions: %r" % bad[:5])

    out, st = run(batches(300, 6), path=SMALL, quiet=0.02)
    check("fuzz: chaos session (300 batches x 1-6 keys) on small file", st == 0
          and b"panic:" not in out and b"goroutine" not in out)


def main():
    setup_fixtures()
    test_fuzz()
    summarize()


if __name__ == "__main__":
    main()
