#!/usr/bin/env python3
"""Signal/hangup hardening tests: SIGINT/SIGTERM/SIGHUP and a stdin EOF (pty
master closed underneath) must leave through the normal quit path — exit 0,
deferred terminal restore ran — instead of dying abruptly in raw mode."""

import os
import signal
import time

from harness import BASE, check, drain, setup_fixtures, spawn_hexi, summarize


def reap(pid, timeout=3.0):
    """waitpid with a deadline; SIGKILLs a stuck child and returns None then."""
    end = time.time() + timeout
    while time.time() < end:
        done, status = os.waitpid(pid, os.WNOHANG)
        if done:
            return status
        time.sleep(0.05)
    os.kill(pid, signal.SIGKILL)
    os.waitpid(pid, 0)
    return None


def exited_cleanly(status):
    """True iff the child ran to completion with exit code 0 (not signaled)."""
    return status is not None and os.WIFEXITED(status) and os.WEXITSTATUS(status) == 0


def test_signal(sig, name):
    pid, fd = spawn_hexi(BASE)
    out = bytearray()
    drain(fd, out)               # initial frame
    time.sleep(0.1)              # let startup defers settle (cursor hidden)
    os.kill(pid, sig)
    drain(fd, out, maxwait=1.0)  # clean-exit tail: the deferred cursor restore
    try:
        os.close(fd)
    except OSError:
        pass
    status = reap(pid)
    check("signals: %s exits cleanly (status 0)" % name, exited_cleanly(status))
    # Normal state hides the cursor at startup and only re-shows it on exit —
    # so seeing \x1b[?25h proves the deferred cleanup path ran before death
    check("signals: %s restores the cursor via defers" % name,
          b"\x1b[?25h" in out)


def test_stdin_eof():
    """Closing the pty master makes hexi's stdin read fail (and the kernel
    sends SIGHUP to its group); either way it must quit cleanly, not hang or
    die with log.Fatal having skipped the restore defers."""
    pid, fd = spawn_hexi(BASE)
    out = bytearray()
    drain(fd, out)  # started up fine on a real pty
    os.close(fd)    # pull the rug: stdin EOF / SIGHUP
    status = reap(pid)
    check("signals: stdin EOF exits cleanly (status 0)", exited_cleanly(status))


def main():
    setup_fixtures()
    test_signal(signal.SIGINT, "SIGINT")
    test_signal(signal.SIGTERM, "SIGTERM")
    test_signal(signal.SIGHUP, "SIGHUP")
    test_stdin_eof()
    summarize()


if __name__ == "__main__":
    main()