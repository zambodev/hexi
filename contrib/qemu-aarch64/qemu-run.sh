#!/bin/sh
# Boot the hexi test VM (aarch64 virt). Run setup.sh first.
#
#   ./qemu-run.sh                     # boot, serial console on this terminal
#   HEXI_VM_SHARE=$PWD ./qemu-run.sh # + 9p-share a host dir (kernel supports it; wget is simpler — RUNBOOK §4)
#   ./qemu-run.sh -- -smp 4          # extra args after -- go to qemu-system-aarch64
#
# Quit QEMU: Ctrl-A then X. In-guest login: press Enter (root, no password).
#
# Scratchpad contract (do NOT test against addresses below the Linux limit):
#   guest RAM base 0x40000000, total VM_MEM=256M  -> RAM ends at 0x50000000
#   kernel boots with mem=192M -> Linux only uses 0x40000000..0x4C000000
#   0x4C000000..0x50000000 is invisible dead scratch: safe for -m write tests.
#   With STRICT_DEVMEM off, /dev/mem mmap still reaches the hidden tail (arm64's
#   gate is PHYS_MASK-only; range_is_allowed() == 1), but read()/write() syscalls
#   EFAULT above high_memory — use mmap-based tools (devmem, hexi), not dd.
#   Transfers: host `python3 -m http.server` + guest `wget http://10.0.2.2:<p>/…`
#   needs no sharing at all; see RUNBOOK §4.
set -eu

HERE="$(cd "$(dirname "$0")" && pwd)"
IMG="$HERE/build/output/images"
QEMU="${QEMU:-qemu-system-aarch64}"

VM_MEM="${VM_MEM:-256M}"            # total RAM QEMU provides
VM_LINUX_MEM="${VM_LINUX_MEM:-192M}" # what Linux may use (keep < VM_MEM)
VM_SMP="${VM_SMP:-2}"
SHARE="${HEXI_VM_SHARE:-}"

[ -f "$IMG/Image" ] && [ -f "$IMG/rootfs.ext4" ] || {
    echo "Images not found under $IMG — run $HERE/setup.sh first." >&2; exit 1
}
command -v "$QEMU" >/dev/null 2>&1 || {
    echo "qemu-system-aarch64 not found. Install: sudo apt install -y qemu-system-arm" >&2; exit 1
}

SHARE_ARGS=""
if [ -n "$SHARE" ]; then
    SHARE_ARGS="-virtfs local,path=$SHARE,mount_tag=host0,security_model=none"
fi

exec "$QEMU" \
    -M virt -cpu cortex-a53 -smp "$VM_SMP" -m "$VM_MEM" \
    -kernel "$IMG/Image" \
    -append "rootwait root=/dev/vda console=ttyAMA0 mem=$VM_LINUX_MEM" \
    -drive file="$IMG/rootfs.ext4",if=none,format=raw,id=hd0 \
    -device virtio-blk-device,drive=hd0 \
    -netdev user,id=eth0 -device virtio-net-device,netdev=eth0 \
    $SHARE_ARGS \
    -nographic \
    "$@"
