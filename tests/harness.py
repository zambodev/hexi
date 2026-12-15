#!/usr/bin/env python3
"""Shared pty test harness for hexi's test files — imported by tests/test_*.py;
run them via python3 directly or bash tests/run_all.sh.

Each test file calls setup_fixtures() at startup, so every run gets fresh /tmp
fixtures:
  /tmp/hexi_suite_base.bin   copy of the repo's test_binary.bin — the base
                                every test runs against (same bytes everywhere)
  /tmp/hexi_suite_saved.bin  scratch copy for direct-write (no-save) tests
  /tmp/hexi_suite_small.bin  40-byte edge-case file (clamp/bounds tests)

The original test_binary.bin is only ever read (into the copies). Harness notes:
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
import re
import select
import shutil
import struct
import sys
import termios
import time

REPO = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
BIN = os.path.join(REPO, "hexi")
SOURCE = os.path.join(REPO, "test_binary.bin")
BASE = "/tmp/hexi_suite_base.bin"
SAVED = "/tmp/hexi_suite_saved.bin"
SMALL = "/tmp/hexi_suite_small.bin"
GT32 = "/tmp/hexi_suite_gt32.bin"
EOF = "/tmp/hexi_suite_eof.bin"
EMPTY = "/tmp/hexi_suite_empty.bin"
SEP = "/tmp/hexi_suite_sep.bin"
WATCH = "/tmp/hexi_suite_watch.bin"
RO = "/tmp/hexi_suite_ro.bin"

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
    # exactly 2 full rows (size%16==0): the final row's start (0x10) is above
    # the old maxOffset=len-17 bound and used to be rejected by :0x goto
    with open(GT32, "wb") as f:
        f.write(bytes(range(32)))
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
    # read-only fixture for :w denial tests: restore perms if a previous run
    # left it behind (a 0444 file can't be rewritten), then strip write bits.
    # Tests relying on denied writes check os.open succeeds/fails first — when
    # running as root the permission bits don't bind and they must skip.
    if os.path.exists(RO):
        os.chmod(RO, 0o644)
        os.remove(RO)
    with open(RO, "wb") as f:
        f.write(bytes(range(64)))
    try:
        os.chmod(RO, 0o444)
    except OSError:
        pass


# ------------------------------------------------------- shared test helpers

def expect_error(name, keys, expected, path=None):
    """Run a command/search that must end in the red `! expected` error."""
    out, st = run(keys, path=path)
    got = error_text(out)
    check(name, got == expected and st == 0)
    if got != expected:
        print("    expected: %r" % expected)
        print("    got:      %r" % got)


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


def summarize():
    """Print pass/fail summary and exit non-zero on any failed check."""
    if failures:
        print("\n%d failure(s): %s" % (len(failures), ", ".join(failures)))
        sys.exit(1)
    print("\nall checks passed")
    sys.exit(0)