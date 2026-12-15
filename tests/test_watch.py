#!/usr/bin/env python3
"""External-change watcher tests for hexi: repaint without keypress, :w yellow drop."""

import os
import re
import time

from harness import (check, spawn_hexi, drain, quit_hexi, frame_count,
                     last_frame, has_yellow, WATCH,
                     setup_fixtures, summarize)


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


def main():
    setup_fixtures()
    test_watch()
    summarize()


if __name__ == "__main__":
    main()
