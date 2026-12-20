# aarch64 QEMU VM — manual test env for hexi's `-m` (/dev/mem) mode

Why a VM: the host kernel here has `CONFIG_STRICT_DEVMEM=y`, so `/dev/mem` user
access to RAM is filtered out on this machine. The guest kernel built by
`setup.sh` pins `CONFIG_DEVMEM=y` + **STRICT_DEVMEM off**, so `-m` can be
exercised against real (guest) physical memory — safely, and on a second LE
architecture to validate the NativeEndian byte-layout claim.

## 1. One-time setup

```sh
sudo apt install -y qemu-system-arm bison flex cpio libelf-dev device-tree-compiler
cd contrib/qemu-aarch64
./setup.sh --check-only   # optional dry run (clone/config seeding, tool report)
./setup.sh                # full build: ~20-30 min; log in build/setup.log
```

Artifacts: `build/output/images/{Image,rootfs.ext4}`. Buildroot is pinned to
tag `2026.11` under `build/buildroot/` (gitignored). Re-running `setup.sh`
resumes incrementally.

## 2. Boot

```sh
./qemu-run.sh                              # serial console in this terminal
HEXI_VM_SHARE="$PWD/build" ./qemu-run.sh  # + share build/ at /mnt inside guest
```

- **User:** root
- **Password:** none
- **Quit:** Ctrl-a x
- Scratchpad contract — `-m` tests only ever target `>= 0x4D000000`:

```
RAM base 0x40000000 ──────────────── 0x50000000   (VM total: -m 256M)
0x40000000 ────────── 0x4C000000    Linux sees this much (mem=192M): never touch
0x4C000000 ────────── 0x50000000    dead scratch, invisible to guest OS: test here
```

Why `/dev/mem` reaches that "invisible" tail anyway (verified against the
`linux-6.18.7` sources this image builds): with `CONFIG_STRICT_DEVMEM` off, the
mmap path never checks RAM membership — arm64's `valid_mmap_phys_addr_range()`
(`arch/arm64/mm/mmap.c`) only enforces the PHYS_MASK bound, and
`range_is_allowed()` returns 1 unconditionally (`include/linux/io.h`). The
read()/write() **syscall** path *is* memblock-gated (`valid_phys_addr_range`),
so `dd if=/dev/mem` above `0x4C000000` fails with EFAULT *by design* — use the
mmap-based tools (`devmem`, hexi) in the guest. Note arm64 has **no `memmap=`
boot-param support** (only x86/mips/xtensa parse it), so reservations via that
route are silently ignored — `mem=` + hidden tail is the mechanism here.

## 3. Guest sanity checks

```sh
zcat /proc/config.gz | grep -E 'DEVMEM|IKCONFIG_PROC'   # DEVMEM=y, STRICT not set
devmem 0x4D000000 32                                    # RAM read via /dev/mem: OK?
devmem 0x4D000000 32 0xCAFEF00D && devmem 0x4D000000   # write + read back = 0xCAFEF00D (busybox prints uppercase)
```

(If the first `devmem` on RAM fails with a bad-address error, STRICT_DEVMEM is
still on — check `build/output/build/linux-*/.config`.)

## 4. Build hexi for the guest and run `-m` mode

On the host, from the repo root:

```sh
GOARCH=arm64 go build -o contrib/qemu-aarch64/build/hexi-arm64 .
python3 -m http.server 8127 --directory contrib/qemu-aarch64/build &  # serve it
./contrib/qemu-aarch64/qemu-run.sh
```

Transfer into the guest via the slirp gateway (`10.0.2.2` = host loopback):

```sh
wget -q http://10.0.2.2:8127/hexi-arm64 -O /tmp/hexi && chmod +x /tmp/hexi
```

(9p sharing also works — this kernel has `CONFIG_NET_9P_VIRTIO=y` — boot with
`HEXI_VM_SHARE=<dir> ./qemu-run.sh`, then `mount -t 9p -o trans=virtio,version=9p2000.L host0 /mnt`;
wget needs no guest-side setup.)

Prefill canaries around the test offsets, then browse the scratch window:

```sh
devmem 0x4D000020 32 0xAAAAAAAA    # same for +0x4 (0xBBBBBBBB), +0x10 (0xCCCCCCCC), +0x14 (0xDDDDDDDD)
/tmp/hexi -m 0x4D000000 -s 0x1000
```

Write test (in hexi): `:` then `w 0x4D000020 0xDEADBEEFCAFE 0x6`, Enter, then `q`.
**Every operand needs the `0x` prefix — including the size**, and the value's literal
digit count must equal the size exactly (`(digits+1)/2 == size`; no padding, no truncation).

Verify outside hexi (mmap-based reads see the native little-endian layout):

```sh
devmem 0x4D000020 32   # expect 0xBEEFCAFE (busybox prints uppercase) — bytes fe ca ef be landed at +0x0
devmem 0x4D000024 32   # expect 0xBBBBDEAD — ad de overwrote the low half of the BBBB canary
```

A rejected write must be a strict no-op: `w 0x4D000030 0xAABB 0x3` errors with
`! value needs 2 bytes but size is 3` (red, on the status row) and leaves the
canaries (`0xCCCCCCCC` / `0xDDDDDDDD`) intact.

On a serial console the PL011 reports winsize 0×0; hexi falls back to 80×24 and
renders full data rows (address column shows *physical* addresses in `-m` mode,
bytes written via `:w` are highlighted yellow).

`FE CA EF BE AD DE` is the little-endian layout of `0xDEADBEEFCAFE` — identical
to what x86-64 produces (both LE), i.e. `binary.NativeEndian` behaves as
documented on arm too.

### One-shot automated run

The whole flow above is scripted (`m-test.py`, stdlib-only Python; developer-run, no CI):

```sh
./contrib/qemu-aarch64/m-test.py    # rebuilds hexi-arm64, boots the VM itself, runs every check
echo $?                             # 0 = all pass · 1 = a check failed · 2 = preflight/abort gate
```

Covers §3–§4 end to end: iomem contract, kernel-text mmap probe, canary prefill (hard abort
gate), wget transfer + size check, render on serial incl. the winsize fallback, LE write
verified from outside hexi, rejected-write red error + strict no-op, clean quit/poweroff.
Capture log defaults to `/tmp/opencode/hexi-m-test.log`. Overrides: `--base`, `--size`,
`--log`, `--boot-timeout`, and `--skip-build --binary <path>` to test a prebuilt binary.
§5 (file-mode cross-check) and §6 (edge probes) stay manual for now.

## 5. Byte-layout cross-check (file mode, guest vs host)

Same keystrokes, same file contents, both arches — outputs must be identical:

```sh
# host (x86-64):                          # guest (arm64 build, per §4 wget flow):
head -c 64 /dev/zero > /tmp/e.bin         head -c 64 /dev/zero > /tmp/e-guest.bin
./hexi /tmp/e.bin                         /tmp/hexi /tmp/e-guest.bin
#   :w 0x10 0xDEADBEEFCAFE 0x6, then q   #   same command, then q
od -An -tx1 -j16 -N6 /tmp/e.bin           od -An -tx1 -j16 -N6 /tmp/e-guest.bin
# expect both:  fe ca ef be ad de
```

## 6. Edge probes worth doing once

- Size crossing a page boundary inside scratch: `-m 0x4DFF8000 -s 0x2000`.
- Near end of RAM: `-m 0x4FFFF000 -s 0x2000` — watch the row-clamp/offset logic
  (`min(idx-idx%16, e.maxOffset)` in `main.go`) and that errors stay graceful.
- Address below RAM base (e.g. `-m 0x1000 -s 0x1000`) → clean error, no crash.
- Oversized `-s` beyond remaining scratch → error message, app still exits via `q`.

## Notes / deferred

- The `-m` happy/reject flow is scripted in `m-test.py` (stdlib-only Python socket
  driver, developer-run); this runbook stays the reference for debugging and still
  covers what's manual: §5 file-mode cross-check and §6 edge probes. Extending
  m-test.py with scenarios for those may come later if the flow proves its worth.
- aarch64 is little-endian: it validates "LE on arm" but cannot exercise BE
  flipping (would need s390x/mips emulation).
