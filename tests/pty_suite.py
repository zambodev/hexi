#!/usr/bin/env python3
"""Reusable pty test suite for hexi.

Run:  python3 tests/pty_suite.py
Exit: 0 if every check passes, 1 otherwise.

Fixtures (created at startup, in /tmp):
  /tmp/hexi_suite_base.bin   copy of the repo's test_binary.bin — the base
                                every test runs against (same bytes everywhere)
  /tmp/hexi_suite_saved.bin  scratch copy for direct-write (no-save) tests
  /tmp/hexi_suite_small.bin  40-byte edge-case file (clamp/bounds tests)

The original test_binary.bin is only ever read (into the copies); its md5 is
verified unchanged at the end.

To extend: add a function, call it from main(). Harness notes:
  - window size MUST be set after pty.fork() or the app sees 0x0 and renders
    zero rows;
  - the app needs `q` twice at the end when an error may be showing (first q
    only dismisses the error line);
  - frames are separated by the clear-screen sequence \x1b[2J\x1b[H.
"""

import fcntl
import hashlib
import os
import pty
import random
import re
import select
import shutil
import struct
import subprocess
import sys
import termios
import time

REPO = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
BIN = os.path.join(REPO, "hexi")
SOURCE = os.path.join(REPO, "test_binary.bin")
BASE = "/tmp/hexi_suite_base.bin"
SAVED = "/tmp/hexi_suite_saved.bin"
SMALL = "/tmp/hexi_suite_small.bin"
EOF = "/tmp/hexi_suite_eof.bin"
EMPTY = "/tmp/hexi_suite_empty.bin"
SEP = "/tmp/hexi_suite_sep.bin"
WATCH = "/tmp/hexi_suite_watch.bin"

MD5_START = None
failures = []


# ---------------------------------------------------------------- harness

def run(keys, path=None, window=(24, 80), quiet=0.05):
    """Spawn hexi on a pty, send `keys` (list of byte strings), quit,
    return (output bytes, exit status). path defaults to the base fixture."""
    path = path or BASE
    pid, fd = pty.fork()
    if pid == 0:
        os.execv(BIN, [BIN, path])
        os._exit(127)  # never reached unless execv failed
    fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", window[0], window[1], 0, 0))

    out = bytearray()

    def drain(maxwait=1.0):
        end = time.time() + maxwait
        last = time.time()
        while time.time() < end:
            r, _, _ = select.select([fd], [], [], 0.02)
            if r:
                try:
                    d = os.read(fd, 65536)
                except OSError:
                    return
                if not d:
                    return
                out.extend(d)
                last = time.time()
            elif time.time() - last > quiet:
                return

    drain(maxwait=2.0)  # initial render
    for k in keys:
        try:
            os.write(fd, k)
        except OSError:
            break
        drain(maxwait=0.5)
    # ESC returns to Normal from any mode (and dismisses errors; ignored in
    # Normal); then q quits. Second q is a safety net in case the app was in
    # ErrorState when the first q arrived.
    for k in (b"\x1b", b"q", b"q"):
        try:
            os.write(fd, k)
        except OSError:
            break
        drain(maxwait=0.5)
    try:
        os.close(fd)
    except OSError:
        pass
    _, status = os.waitpid(pid, 0)
    return bytes(out), (os.WEXITSTATUS(status) if os.WIFEXITED(status) else -1)


def spawn_hexi(path, window=(24, 80)):
    """Fork hexi on a pty (window size set after fork) — returns (pid, fd).
    For tests that need control between key batches (e.g. the watcher)."""
    pid, fd = pty.fork()
    if pid == 0:
        os.execv(BIN, [BIN, path])
        os._exit(127)  # never reached unless execv failed
    fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", window[0], window[1], 0, 0))
    return pid, fd


def drain(fd, out, maxwait=0.5, quiet=0.05):
    """Append pty output to `out` until `quiet` seconds pass or maxwait hits."""
    end = time.time() + maxwait
    last = time.time()
    while time.time() < end:
        r, _, _ = select.select([fd], [], [], 0.02)
        if r:
            try:
                d = os.read(fd, 65536)
            except OSError:
                return
            if not d:
                return
            out.extend(d)
            last = time.time()
        elif time.time() - last > quiet:
            return


def quit_hexi(pid, fd):
    """Send q (quits directly in Normal state), drain briefly, reap the child."""
    try:
        os.write(fd, b"q")
    except OSError:
        pass
    out = bytearray()
    drain(fd, out, maxwait=0.3)
    try:
        os.close(fd)
    except OSError:
        pass
    _, status = os.waitpid(pid, 0)
    return (os.WEXITSTATUS(status) if os.WIFEXITED(status) else -1)


def run_startup(path):
    """Spawn hexi on a path without sending keys (startup-failure tests).
    Returns (output, exit status)."""
    pid, fd = pty.fork()
    if pid == 0:
        os.execv(BIN, [BIN, path])
        os._exit(127)
    out = bytearray()
    deadline = time.time() + 3.0
    while time.time() < deadline:
        r, _, _ = select.select([fd], [], [], 0.05)
        if r:
            try:
                d = os.read(fd, 65536)
            except OSError:
                break
            if not d:
                break
            out.extend(d)
        else:
            break
    try:
        os.close(fd)
    except OSError:
        pass
    _, status = os.waitpid(pid, 0)
    return bytes(out), (os.WEXITSTATUS(status) if os.WIFEXITED(status) else -1)


# --------------------------------------------------------------- helpers

def last_frame(out):
    """Content after the final clear-screen sequence."""
    return out.split(b"\x1b[2J\x1b[H")[-1]


def frame_count(out):
    return out.count(b"\x1b[2J\x1b[H")


def top_addr(out):
    """Address rendered on the first row of the last frame, or None."""
    m = re.match(rb"([0-9a-f]{8})    ", last_frame(out))
    return m.group(1).decode() if m else None


def find_errors(out):
    """All red `! …` command-bar errors in the whole output.
    Note: the harness's trailing `q` dismisses a pending error, so error text
    may only exist in earlier frames — search the entire output."""
    return [m.decode() for m in re.findall(rb"\x1b\[31m! (.*?)\x1b\[39m", out)]


def error_text(out):
    """Text of the last error shown anywhere in the output, or None."""
    ms = find_errors(out)
    return ms[-1] if ms else None


def error_in_last_frame(out):
    return bool(re.findall(rb"\x1b\[31m! (.*?)\x1b\[39m", last_frame(out)))


def row_bytes(out, addr_hex):
    """Rendered row for an address (hex + ASCII panes), or None:
    the slice from the address label up to the next \r."""
    m = re.search(re.escape(addr_hex.encode()) + rb"    (.*?)\r", out)
    return m.group(1) if m else None


def has_red_bg(out):
    return b"\x1b[41m" in last_frame(out)


def has_yellow(out):
    return b"\x1b[33m" in last_frame(out)


def has_white(out):
    return b"\x1b[47m" in last_frame(out)


def check(name, cond):
    print(("PASS " if cond else "FAIL ") + name)
    if not cond:
        failures.append(name)


def md5(path):
    h = hashlib.md5()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


# -------------------------------------------------------------- fixtures

def setup_fixtures():
    global MD5_START
    if not os.path.exists(BIN):
        sys.exit("hexi binary not found — run `go build -o hexi .` first")
    if not os.path.exists(SOURCE):
        sys.exit("test_binary.bin not found in the repo root")
    MD5_START = md5(SOURCE)
    shutil.copyfile(SOURCE, BASE)
    shutil.copyfile(SOURCE, SAVED)
    with open(SMALL, "wb") as f:
        f.write(bytes(range(40)))
    # 1000 bytes with a unique marker at 900 (~6 rows before EOF); in a 24-row
    # window a top-aligned jump to it would leave the screen half blank
    with open(EOF, "wb") as f:
        f.write(b"A" * 900 + b"ZZEOFMARK" + b"B" * 91)  # 1000 bytes total
    open(EMPTY, "wb").close()  # zero-size file: no mmap, empty view
    shutil.copyfile(SOURCE, WATCH)  # scratch copy for external-write watcher tests
    # 16 bytes with 0x22 at idx 4 and 8 — both land on hex-pane group
    # separators (idx%4==0), exposing separator-highlight bleed
    sep = bytearray(16)
    sep[4] = sep[8] = 0x22
    with open(SEP, "wb") as f:
        f.write(bytes(sep))


# ----------------------------------------------------------------- tests

def test_smoke():
    out, st = run([])
    check("smoke: q quits with exit 0", st == 0)
    check("smoke: renders a frame", frame_count(out) >= 1)
    check("smoke: first row is 00000000", top_addr(out) == "00000000")
    out, st = run_startup("/nonexistent/definitely/not/here")
    check("smoke: missing file exits non-zero", st != 0)


def expect_error(name, keys, expected, path=None):
    """Run a command/search that must end in the red `! expected` error."""
    out, st = run(keys, path=path)
    got = error_text(out)
    check(name, got == expected and st == 0)
    if got != expected:
        print("    expected: %r" % expected)
        print("    got:      %r" % got)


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
    expect_error("error: goto past EOF on small file", [b":0x20\r"],
                 "address out of bounds: 0x20", path=SMALL)

    # any keypress dismisses the error (and is consumed); the next key works
    out, st = run([b":xyz\r", b"j", b"j"])
    check("error: dismissed by keypress, then scroll works", st == 0
          and not error_in_last_frame(out) and top_addr(out) == "00000010")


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
    check(":w: file changed on disk without any save", md5(SAVED) != MD5_START)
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


def run_single(keys):
    """Spawn on the base fixture, send ONLY `keys`, then wait for the app to
    exit on its own (no trailing ESC/q safety net). Returns the exit status,
    or None if the app never exited (killed)."""
    pid, fd = pty.fork()
    if pid == 0:
        os.execv(BIN, [BIN, BASE])
        os._exit(127)
    fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", 24, 80, 0, 0))
    time.sleep(0.2)
    try:
        os.read(fd, 65536)  # initial frame
    except OSError:
        pass
    for k in keys:
        try:
            os.write(fd, k)
        except OSError:
            break
        time.sleep(0.2)
    try:
        os.read(fd, 65536)
    except OSError:
        pass
    done, status = os.waitpid(pid, os.WNOHANG)
    if done == 0:
        os.kill(pid, 9)
        os.waitpid(pid, 0)
        return None
    return os.WEXITSTATUS(status) if os.WIFEXITED(status) else -1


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


def test_watch():
    # The watcher polls every 100 ms; sleeps below are >=4 intervals so the
    # checks never race a single poll cycle.
    # Phase 1: change the mapping from outside while NO key is ever sent —
    # the repaint must happen on its own.
    pid, fd = spawn_hexi(WATCH)
    out = bytearray()
    drain(fd, out, maxwait=2.0)
    before = frame_count(bytes(out))
    # 0x100 is inside the initial view (24 rows x 16 = up to 0x17F); hexi
    # renders bytes as consecutive %02x pairs, spaces only after every 4th byte
    wfd = os.open(WATCH, os.O_RDWR)
    os.pwrite(wfd, b"\xde\xad\xbe\xef", 0x100)  # visible row, no keys to hexi
    time.sleep(0.5)
    drain(fd, out, maxwait=1.0)
    after = bytes(out)
    check("watch: external write repaints without any keypress", frame_count(after) > before)
    row = re.search(rb"00000100    (.*?)\r", last_frame(after))
    check("watch: new bytes rendered in the dump",
          row is not None and b"deadbeef" in row.group(1))
    st = quit_hexi(pid, fd)
    check("watch: session quits cleanly after a watcher repaint", st == 0)

    # Phase 2: :w one byte (yellow), then overwrite that exact address
    # externally — the yellow must drop and the mmap byte must render.
    pid, fd = spawn_hexi(WATCH)
    out = bytearray()
    drain(fd, out, maxwait=2.0)
    os.write(fd, b":w 0x80 0xaa 0x1\r")  # visible row (row 8)
    time.sleep(0.3)
    drain(fd, out, maxwait=0.5)
    check("watch: :w byte shows yellow", has_yellow(out))
    os.pwrite(wfd, b"\xbb", 0x80)  # external overwrite of the session-written byte
    time.sleep(0.5)
    drain(fd, out, maxwait=1.0)
    frame = last_frame(out)
    check("watch: overwritten :w byte loses its yellow highlight",
          b"\x1b[33m" not in frame)
    row = re.search(rb"00000080    (.*?)\r", frame)
    check("watch: mmap data is the source of truth after overwrite",
          row is not None and row.group(1).startswith(b"bb"))
    os.close(wfd)
    st = quit_hexi(pid, fd)
    check("watch: second session quits cleanly", st == 0)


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
    test_smoke()
    test_errors()
    test_features()
    test_focus()
    test_bugfixes()
    test_priority()
    test_help()
    test_watch()
    test_cli_flags()
    test_fuzz()
    check("fixture: test_binary.bin md5 unchanged", md5(SOURCE) == MD5_START)
    if failures:
        print("\n%d failure(s): %s" % (len(failures), ", ".join(failures)))
        sys.exit(1)
    print("\nall checks passed")
    sys.exit(0)


if __name__ == "__main__":
    main()