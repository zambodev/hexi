#!/usr/bin/env python3
"""Automated end-to-end test of hexi's -m (/dev/mem) mode in the aarch64 QEMU guest.

Boots the VM itself (same contract as qemu-run.sh: 256M RAM, mem=192M so
[0x4C000000, 0x50000000) is dead scratch), transfers a freshly cross-compiled
hexi-arm64 via host HTTP + guest wget, drives an interactive hexi session over
the serial console, and verifies the writes from outside hexi with busybox devmem.

Stdlib only — no third-party dependencies. See RUNBOOK.md §4 for usage.

Exit codes: 0 = all checks passed · 1 = a check failed · 2 = preflight failure
or an abort gate fired (canary prefill / binary transfer).

Do not run two instances concurrently against the same checkout.
"""

import argparse
import os
import re
import select
import shutil
import socket
import subprocess
import sys
import time

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(os.path.dirname(HERE))            # hexi/ checkout root
IMG_DIR = os.path.join(HERE, "build", "output", "images")
STAGE = "/tmp/opencode/hexi-m-test"                      # dir served over HTTP
DEFAULT_LOG = "/tmp/opencode/hexi-m-test.log"

RAM_BASE = 0x40000000        # virt machine RAM base (fixed for -M virt)
KERNEL_TEXT_FALLBACK = 0x40200000   # observed on this image; only a fallback

# The single write scenario (mirrors RUNBOOK §4 / the validated boot-#4 run):
TEST_VALUE = "0xDEADBEEFCAFE"   # 12 hex digits == size 6 -> bytes fe ca ef be ad de
TEST_SIZE = 6
REJ_VALUE = "0xAABB"            # rejected: value is 2 bytes but the size operand says 3
REJ_SIZE = 3
EXPECT_WORD_A = 0xBEEFCAFE      # LE low word at target after the write
EXPECT_WORD_A4 = 0xBBBBDEAD     # ad de overwrote the low half of the BBBB canary


def die(msg):
    print(f"m-test: PREFLIGHT FAIL: {msg}", file=sys.stderr)
    sys.exit(2)


# ---------------------------------------------------------------- utilities

def parse_hex_operand(s, what):
    # hexi's rule: every operand needs the 0x prefix (a boot-#3 lesson).
    if not re.fullmatch(r"0[xX][0-9a-fA-F]+", s):
        die(f"{what} {s!r} must be 0x-prefixed hex, e.g. 0x4D000000")
    return int(s, 16)


def devmem_words(text, cmd_addr):
    """Values printed after `devmem <cmd_addr>` readback lines (write commands
    carry extra operands, so they never match). busybox may print upper- or
    lowercase — always compare with int(x, 16), never string equality."""
    pat = r"devmem " + re.escape(cmd_addr) + r"\r?\n\s*(0x[0-9A-Fa-f]{8})"
    return [m.group(1) for m in re.finditer(pat, text)]


def windows(text, sub):
    """Newline-delimited log chunks containing `sub` — used to inspect what hexi
    rendered. Shell echoes of typed commands are uppercase; hexi's address column
    is lowercase %08x, so searching the lowercase form hits screen output only."""
    res = []
    for m in re.finditer(re.escape(sub), text):
        s = text.rfind("\n", 0, m.start()) + 1
        e = text.find("\n", m.end())
        if e < 0:
            e = len(text)
        res.append(text[s:e])
    return res


def strip_ansi(s):
    return re.sub(r"\x1b\[[0-9;]*[A-Za-z]", "", s).lower()


class Serial:
    """Nonblocking unix-socket serial console using the proven drain recipe."""

    def __init__(self, path, connect_timeout=20.0):
        deadline = time.time() + connect_timeout
        while True:
            try:
                self.s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
                self.s.connect(path)
                break
            except OSError:
                if time.time() > deadline:
                    raise
                time.sleep(0.3)
        self.s.setblocking(False)
        self.buf = b""

    def send(self, data):
        self.s.sendall(data if isinstance(data, bytes) else data.encode())

    def drain(self, sec):
        """Accumulate output for ~`sec`; False once the socket hit EOF."""
        deadline = time.time() + sec
        while time.time() < deadline:
            r, _, _ = select.select([self.s], [], [], 0.3)
            if not r:
                continue
            try:
                chunk = self.s.recv(65536)
            except OSError:
                return False
            if not chunk:
                return False
            self.buf += chunk
        return True

    def shell(self, cmd, wait=1.2):
        self.send(cmd + "\n")
        self.drain(wait)

    def hexi_cmd(self, text):
        # Enter inside hexi is the CR byte; the guest shell also accepts LF.
        self.send(text + "\r")
        self.drain(1.0)

    def wait_for(self, pred, timeout):
        deadline = time.time() + timeout
        while time.time() < deadline:
            if pred(self.buf):
                return True
            if not self.drain(0.5):
                break
        return bool(pred(self.buf))

    def text(self):
        return self.buf.decode(errors="replace")


# ---------------------------------------------------------------- phases

def parse_args():
    ap = argparse.ArgumentParser(
        description=__doc__.splitlines()[0],
        epilog="Exit codes: 0 all pass · 1 check failed · 2 preflight/abort gate. "
               "Requires setup.sh to have been run once (images + kernel).",
    )
    ap.add_argument("--base", default="0x4D000000", help="scratch mapping base, 0x hex")
    ap.add_argument("--size", default="0x1000", help="scratch mapping size, 0x hex (>= 0x40)")
    ap.add_argument("--vm-mem", type=int, default=256, metavar="MB",
                    help="total guest RAM in MB (qemu-run.sh contract: 256)")
    ap.add_argument("--linux-mem", type=int, default=192, metavar="MB",
                    help="mem= limit for Linux in MB; the tail above it is dead scratch (contract: 192)")
    ap.add_argument("--log", default=DEFAULT_LOG, help=f"capture log path (default {DEFAULT_LOG})")
    ap.add_argument("--boot-timeout", type=float, default=240.0)
    ap.add_argument("--qemu", default=os.environ.get("QEMU", "qemu-system-aarch64"))
    ap.add_argument("--skip-build", action="store_true",
                    help="don't rebuild; use --binary (default build/hexi-arm64)")
    ap.add_argument("--binary", help="prebuilt aarch64 hexi to test instead of rebuilding")
    ap.add_argument("--verbose", action="store_true", help="dump capture tail on any failure")
    return ap.parse_args()


def validate_contract(args):
    base = parse_hex_operand(args.base, "--base")
    size = parse_hex_operand(args.size, "--size")
    ram_end = RAM_BASE + (args.vm_mem << 20)
    linux_end = RAM_BASE + (args.linux_mem << 20)
    if not (linux_end <= base and base + size <= ram_end):
        die(f"scratch window [{base:#x}, {base + size:#x}) escapes the dead tail "
            f"[{linux_end:#x}, {ram_end:#x}) — tests must never target Linux RAM")
    if size < 0x40:
        die("--size too small: need >= 0x40 (target at base+0x20, reject canary at +0x30)")
    return base, size, linux_end, base + 0x20, base + 0x30


def preflight(args):
    for p in (os.path.join(IMG_DIR, "Image"), os.path.join(IMG_DIR, "rootfs.ext4")):
        if not os.path.isfile(p):
            die(f"missing {p} — run contrib/qemu-aarch64/setup.sh first")
    if shutil.which(args.qemu) is None:
        die(f"{args.qemu} not found — sudo apt install -y qemu-system-arm (or pass --qemu)")
    if not args.skip_build and shutil.which("go") is None:
        die("go toolchain not found; build hexi-arm64 manually or use --skip-build --binary <path>")


def build_binary(args):
    os.makedirs(STAGE, exist_ok=True)
    staged = os.path.join(STAGE, "hexi-arm64")
    if args.skip_build:
        src = args.binary or os.path.join(HERE, "build", "hexi-arm64")
        if not os.path.isfile(src):
            die(f"--skip-build but binary not found: {src}")
        shutil.copy2(src, staged)
    else:
        env = dict(os.environ, GOARCH="arm64")
        r = subprocess.run(["go", "build", "-o", staged, "."], cwd=REPO,
                           env=env, capture_output=True, text=True)
        if r.returncode != 0:
            die(f"go build failed:\n{r.stderr}")
    with open(staged, "rb") as f:
        head = f.read(20)
    if head[:4] != b"\x7fELF" or head[4] != 2 or int.from_bytes(head[18:20], "little") != 183:
        die(f"{staged} is not a 64-bit aarch64 ELF — wrong GOARCH build?")
    return staged


def pick_port(preferred=8127):
    for p in (preferred, 0):
        s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        try:
            s.bind(("127.0.0.1", p))
            port = s.getsockname()[1]
            s.close()
            return port
        except OSError:
            s.close()
    die("no free TCP port available for the guest HTTP transfer")


def run(args, base, size, tgt, rej, staged):
    results = []     # (name, status, detail), status in {pass, fail}
    evidence = []
    abort_reason = None

    def rec(name, ok, detail=""):
        results.append((name, "pass" if ok else "fail", str(detail)))
        return ok

    sock_path = f"/tmp/opencode/hexi-m-test-{os.getpid()}.sock"
    if os.path.exists(sock_path):
        os.unlink(sock_path)
    err_path = os.path.join(STAGE, "qemu.err")

    port = pick_port()
    httpd = None
    errf = None
    qemu = None
    ser = None
    try:
        print(f"[m-test] booting VM (vm={args.vm_mem}M linux={args.linux_mem}M), capture -> {args.log}")
        httpd = subprocess.Popen(
            [sys.executable, "-m", "http.server", str(port), "--directory", STAGE],
            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        qemu_cmd = [
            args.qemu, "-M", "virt", "-cpu", "cortex-a53", "-smp", "2",
            "-m", f"{args.vm_mem}M",
            "-kernel", os.path.join(IMG_DIR, "Image"),
            "-append", f"rootwait root=/dev/vda console=ttyAMA0 mem={args.linux_mem}M",
            "-drive", f"file={os.path.join(IMG_DIR, 'rootfs.ext4')},if=none,format=raw,id=hd0",
            "-device", "virtio-blk-device,drive=hd0",
            "-netdev", "user,id=eth0", "-device", "virtio-net-device,netdev=eth0",
            "-display", "none", "-monitor", "none",
            "-serial", f"unix:{sock_path},server,nowait",
        ]
        errf = open(err_path, "wb")
        qemu = subprocess.Popen(qemu_cmd, stdout=subprocess.DEVNULL, stderr=errf)

        ser = Serial(sock_path)
        if not ser.wait_for(lambda b: b"login:" in b, args.boot_timeout):
            rec("VM reached login prompt", False, f"timeout after {args.boot_timeout:.0f}s")
            abort_reason = "no login prompt within the boot timeout"
        else:
            print("[m-test] at login — logging in as root")
            ser.send("root\n")
            ser.drain(2.5)

            # --- contract evidence + mmap read-path probe --------------------
            ser.shell("cat /proc/iomem", wait=1.5)
            out = ser.text()
            linux_end = RAM_BASE + (args.linux_mem << 20)
            expected_end = f"{linux_end - 1:08x}"
            m_ram = re.search(r"([0-9a-f]{8})-([0-9a-f]{8})\s*: System RAM", out)
            detail = f"actual {m_ram.group(1)}-{m_ram.group(2)}" if m_ram else "no System RAM line found"
            rec("iomem contract: System RAM ends at the mem= boundary",
                bool(m_ram) and m_ram.group(2).lower() == expected_end, detail)

            m_txt = re.search(r"([0-9a-f]{8})-[0-9a-f]{8}\s*: Kernel code", out)
            if m_txt:
                ktext = f"0x{m_txt.group(1)}"
                ksrc = "parsed from iomem"
            else:
                ktext = f"{KERNEL_TEXT_FALLBACK:08X}"
                ksrc = "fallback default (no Kernel code line in iomem)"
            ser.shell(f"devmem {ktext}", wait=1.0)
            kv = devmem_words(ser.text(), ktext)
            rec(f"kernel-text mmap probe @{ktext} reads nonzero",
                bool(kv) and int(kv[0], 16) != 0,
                f"{kv[0] if kv else 'no value'} ({ksrc})")

            # --- canary prefill + abort gate ----------------------------------
            for addr, val in ((tgt, "AAAAAAAA"), (tgt + 4, "BBBBBBBB"),
                              (rej, "CCCCCCCC"), (rej + 4, "DDDDDDDD")):
                ser.shell(f"devmem 0x{addr:08X} 32 0x{val}")
            ser.shell(f"devmem 0x{tgt:08X}", wait=1.0)
            rb = devmem_words(ser.text(), f"0x{tgt:08X}")
            prefill_ok = rec("canary prefill stuck (readback @target = AAAA...)",
                             bool(rb) and int(rb[0], 16) == 0xAAAAAAAA,
                             rb[0] if rb else "no readback value")
            if not prefill_ok:
                abort_reason = "canary prefill gate — scratch not writable/readable via /dev/mem"

            # --- binary transfer (host HTTP + guest wget) ---------------------
            if not abort_reason:
                url = f"http://10.0.2.2:{port}/hexi-arm64"
                ser.shell(f"wget -q {url} -O /tmp/hexi", wait=3.0)
                # marker counted >= 2: typed echo + real output (canonical-mode echo quirk)
                ser.shell("chmod +x /tmp/hexi; echo XFER_DONE_MARK")
                xfer_seen = ser.wait_for(lambda b: b.count(b"XFER_DONE_MARK") >= 2, 60)
                ser.shell("wc -c < /tmp/hexi", wait=1.5)   # byte count for the size check
                guest_size = None
                m = re.findall(r"wc -c < /tmp/hexi\r?\n\s*(\d+)", ser.text())
                if m:
                    guest_size = int(m[-1])
                host_size = os.path.getsize(staged)
                xfer_ok = rec("binary transfer intact (wget marker + size matches host)",
                              xfer_seen and guest_size == host_size,
                              f"host={host_size}B guest={guest_size}")
                if not xfer_ok:
                    abort_reason = "transfer gate — /tmp/hexi missing or wrong size in guest"

            # --- interactive hexi session --------------------------------------
            if not abort_reason:
                launch = f"/tmp/hexi -m 0x{base:08X} -s 0x{size:X}"
                ser.send(launch + "\n")
                ser.drain(2.5)
                out = ser.text()
                evidence.append(f"frames (full-page redraws): {out.count(chr(27) + '[2J')}")

                tgt_lines = windows(out, f"{tgt:08x}")
                canary_seen = any(
                    "aaaaaaaa" in strip_ansi(l) or re.search(r"\baaa aaaa\b", strip_ansi(l))
                    for l in tgt_lines)
                rec("hexi rendered data rows on serial (winsize 80x24 fallback)",
                    bool(tgt_lines) and canary_seen,
                    f"{len(tgt_lines)} screen lines @0x{tgt:08x}")

                ser.hexi_cmd(f":w 0x{tgt:08X} {TEST_VALUE} 0x{TEST_SIZE:X}")
                ser.hexi_cmd(f":w 0x{rej:08X} {REJ_VALUE} 0x{REJ_SIZE:X}")
                out = ser.text()

                red_ok = bool(re.search(r"\x1b\[31m!? *value needs 2 bytes but size is " + str(REJ_SIZE), out)) \
                    or ("\x1b[31m!" in out and f"value needs 2 bytes but size is {REJ_SIZE}" in out)
                rec("rejected write: red inline error with exact message", red_ok,
                    "red '!' line found" if red_ok else "no red error line")

                # written bytes must now show on screen, yellow-highlighted
                byte_seen = False
                yellow_seen = False
                for l in windows(out, f"{tgt:08x}"):
                    low = strip_ansi(l)
                    if "fecaefbe" in low or re.search(r"fe\s?ca\s?ef\s?be", low):
                        byte_seen = True
                    if "\x1b[33m" in l:
                        yellow_seen = True
                rec("written bytes visible on screen + yellow highlight",
                    byte_seen and yellow_seen, f"bytes={byte_seen} yellow={yellow_seen}")

                ser.send(b"\x1bq")     # ESC safety net + quit from NormalState
                ser.drain(1.5)

            # --- ground truth: devmem readbacks outside hexi -------------------
            if not abort_reason:
                for addr in (tgt, tgt + 4, rej, rej + 4):
                    ser.shell(f"devmem 0x{addr:08X}", wait=1.2)
                out = ser.text()
                wa = devmem_words(out, f"0x{tgt:08X}")        # [prefill AAAA…, post-write …]
                a4 = devmem_words(out, f"0x{tgt + 4:08X}")
                wr = devmem_words(out, f"0x{rej:08X}")
                wr4 = devmem_words(out, f"0x{rej + 4:08X}")
                evidence.append("devmem readbacks: "
                                f"@tgt={wa} @tgt+4={a4} @rej={wr} @rej+4={wr4}")

                rec(f"hexi :w landed native-LE bytes (word@target = {EXPECT_WORD_A:08X})",
                    len(wa) >= 2 and int(wa[-1], 16) == EXPECT_WORD_A,
                    wa[-1] if wa else "no post-write readback")
                rec(f"partial overwrite: word@target+4 = {EXPECT_WORD_A4:08X}",
                    any(int(x, 16) == EXPECT_WORD_A4 for x in a4),
                    a4[-1] if a4 else "missing")
                rec("rejected write strict no-op: canary @reject intact",
                    any(int(x, 16) == 0xCCCCCCCC for x in wr),
                    wr[-1] if wr else "missing")
                rec("untouched canary @reject+4 = DDDDDDDD",
                    any(int(x, 16) == 0xDDDDDDDD for x in wr4),
                    wr4[-1] if wr4 else "missing")

            crash = re.search(r"panic|goroutine |fatal error", ser.text(), re.I)
            rec("no panic/goroutine/fatal markers in capture", not crash,
                "" if not crash else "crash marker present — see log")

            # --- completion marker ---------------------------------------------
            if not abort_reason and ser.drain(0.1):
                ser.shell("echo TESTCOMPLETE", wait=1.5)
                rec("session marker completed (TESTCOMPLETE x>=2)",
                    ser.text().count("TESTCOMPLETE") >= 2)
            elif not abort_reason:
                rec("session marker completed (TESTCOMPLETE x>=2)", False, "serial EOF before marker")

        if not abort_reason:
            out = ser.text()
            tl = windows(out, f"{tgt:08x}")
            if tl:
                evidence.append(f"sample screen line @0x{tgt:08x}: {tl[-1][:96]!r}")
            rl = windows(out, "\x1b[31m!")
            if rl:
                evidence.append(f"red error sample: {rl[0][:96]!r}")

        # --- clean shutdown ------------------------------------------------------
        ser.send("poweroff -f\n")
        eof = False
        deadline = time.time() + 60
        while time.time() < deadline and qemu.poll() is None:
            if not ser.drain(1.0):
                eof = True
                break
        rc = None
        try:
            rc = qemu.wait(timeout=30)
        except subprocess.TimeoutExpired:
            qemu.kill()
            rc = qemu.poll()
        rec("clean shutdown via poweroff -f (qemu exits 0)", rc == 0,
            f"rc={rc}" + (" serial-EOF" if eof else ""))

    except KeyboardInterrupt:
        print("\n[m-test] interrupted — tearing down", file=sys.stderr)
        raise
    finally:
        # save the capture on every path (normal, gate abort, Ctrl-C, infra error)
        try:
            with open(args.log, "wb") as f:
                if ser is not None:
                    f.write(ser.buf)
        except OSError:
            pass
        if httpd is not None:
            httpd.kill()
        if errf is not None:
            errf.close()
        if qemu is not None and qemu.poll() is None:
            qemu.kill()
        if ser is not None:
            try:
                ser.s.close()
            except OSError:
                pass

    # --- report ------------------------------------------------------------------
    print("\n== evidence ==")
    for e in evidence:
        print(" ", e)
    print("\n== checks ==")
    n_fail = 0
    for name, status, detail in results:
        mark = "PASS" if status == "pass" else "FAIL"
        if status == "fail":
            n_fail += 1
        line = f"{mark} {name}"
        if detail:
            line += f"  [{detail}]"
        print(line)
    if abort_reason:
        print(f"\nABORTED at gate: {abort_reason}")
        print("dependent checks were not run (see capture log + qemu stderr sidecar).")
    if n_fail and args.verbose:
        tail = ser.buf[-1500:] if ser else b""
        print("\n-- capture tail (last 1500 bytes, repr) --")
        print(repr(tail))

    qerr_size = -1
    try:
        qerr_size = os.path.getsize(err_path)
    except OSError:
        pass
    if n_fail or abort_reason:
        print(f"\nqemu stderr sidecar: {err_path} ({qerr_size} bytes)")

    if abort_reason:
        return 2
    if n_fail:
        return 1
    print("\nOVERALL: ALL PASS — hexi -m /dev/mem mode verified end-to-end")
    return 0


def main():
    args = parse_args()
    base, size, linux_end, tgt, rej = validate_contract(args)
    preflight(args)
    staged = build_binary(args)
    try:
        code = run(args, base, size, tgt, rej, staged)
    except KeyboardInterrupt:
        sys.exit(130)
    except OSError as e:
        print(f"m-test: infrastructure failure: {e}", file=sys.stderr)
        sys.exit(2)
    sys.exit(code)


if __name__ == "__main__":
    main()