#!/usr/bin/env bash
# One-time environment prep + guest image build for testing hexi's `-m`
# (/dev/mem) mode on aarch64. Safe to re-run (idempotent).
#
#   ./setup.sh --check-only   # fast dry run: clone/seed config, report missing tools, no build
#   ./setup.sh                # full run: same + Buildroot image build (~20-30 min)
#
# Artifacts land in build/output/images/{Image,rootfs.ext4}; full build log in
# build/setup.log. See RUNBOOK.md for what to do afterwards.
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
BUILD="$HERE/build"
BR_DIR="$BUILD/buildroot"
OUT="$BUILD/output"
LOG="$BUILD/setup.log"
BR_TAG="2026.11"                       # pinned Buildroot release
DEFCONFIG_NAME="hexi_aarch64_vm_defconfig"

CHECK_ONLY=0
[[ "${1:-}" == "--check-only" ]] && CHECK_ONLY=1

# ---------------------------------------------------------------- prereqs
MISSING=()
need() { command -v "$1" >/dev/null 2>&1 || MISSING+=("$1"); }
for t in git make gcc bc bison flex cpio mkfs.ext2 tar xz python3; do need "$t"; done
# libelf: kernel build needs elf.h + libelf
[[ -f /usr/include/libelf.h ]] || ldconfig -p 2>/dev/null | grep -q libelf || MISSING+=("libelf-dev")

if (( ${#MISSING[@]} )); then
    echo "Missing host tools: ${MISSING[*]}" >&2
    echo "Install with:" >&2
    echo "  sudo apt install -y qemu-system-arm bison flex cpio libelf-dev device-tree-compiler" >&2
    if (( CHECK_ONLY )); then
        echo "(continuing anyway in --check-only mode)" >&2
    else
        exit 1
    fi
fi
command -v qemu-system-aarch64 >/dev/null 2>&1 \
    && echo "qemu-system-aarch64: $(qemu-system-aarch64 --version | head -1)" \
    || echo "NOTE: qemu-system-aarch64 not installed yet (needed to BOOT the VM, not to build it)."

# ---------------------------------------------------------------- clone (pinned)
mkdir -p "$BUILD"
if [[ ! -d "$BR_DIR/.git" ]]; then
    echo "==> Cloning Buildroot $BR_TAG (shallow) ..."
    git clone --depth 1 --branch "$BR_TAG" https://github.com/buildroot/buildroot.git "$BR_DIR"
else
    cur="$(git -C "$BR_DIR" describe --tags 2>/dev/null || echo unknown)"
    [[ "$cur" == "$BR_TAG" ]] || echo "WARN: $BR_DIR is at '$cur', pinned tag is $BR_TAG (continuing)."
fi

# ---------------------------------------------------------------- defconfig seed
# Based on Buildroot's qemu_aarch64_virt_defconfig, minus the host-QEMU build
# (we use the system QEMU from apt instead -> saves a big source build).
sed -e 's/^BR2_PACKAGE_HOST_QEMU=y$/# BR2_PACKAGE_HOST_QEMU is not set/' \
    -e '/^BR2_PACKAGE_HOST_QEMU_SYSTEM_MODE=y$/d' \
    "$BR_DIR/configs/qemu_aarch64_virt_defconfig" > "$BR_DIR/configs/$DEFCONFIG_NAME"
echo "==> Seeded configs/$DEFCONFIG_NAME (host QEMU disabled)."

# ---------------------------------------------------------------- kernel fragment
# The board's linux.config says nothing about /dev/mem -> kernel defaults apply.
# Pin exactly what the -m tests need, idempotently appended.
BOARD_CFG="$BR_DIR/board/qemu/aarch64-virt/linux.config"
if ! grep -qxF 'CONFIG_DEVMEM=y' "$BOARD_CFG"; then
    {
        echo ""
        echo "# --- hexi VM additions: physical-memory access for -m testing ---"
        cat "$HERE/linux-vm.fragment.config"
    } >> "$BOARD_CFG"
    echo "==> Appended $(basename "$HERE")/linux-vm.fragment.config to board linux.config."
else
    echo "==> Kernel fragment already applied."
fi

if (( CHECK_ONLY )); then
    echo ""
    echo "--check-only OK: clone + config seeding verified. Re-run without the flag to build."
    exit 0
fi

# ---------------------------------------------------------------- build
JOBS="${JOBS:-$(nproc)}"
echo "==> Configuring Buildroot (O=$OUT) ..."
make -C "$BR_DIR" O="$OUT" "$DEFCONFIG_NAME" >/dev/null

echo "==> Building image with -j$JOBS (this is the long part; log: $LOG) ..."
{ make -C "$BR_DIR" O="$OUT" -j"$JOBS"; } 2>&1 | tee "$LOG"

# ---------------------------------------------------------------- verify invariants
KCFG="$(ls -d "$OUT"/build/linux-*/.config 2>/dev/null | head -1 || true)"
[[ -n "$KCFG" ]] || { echo "ERROR: kernel .config not found under $OUT/build — see $LOG" >&2; exit 1; }
fail=0
grep -q '^CONFIG_DEVMEM=y$'          "$KCFG" || { echo "FAIL: CONFIG_DEVMEM not =y in $KCFG"; fail=1; }
if grep -q '^CONFIG_STRICT_DEVMEM=y$' "$KCFG"; then
    echo "FAIL: CONFIG_STRICT_DEVMEM=y in $KCFG — /dev/mem RAM access would be filtered" >&2; fail=1
fi
grep -q '^CONFIG_NET_9P_VIRTIO=y$'   "$KCFG" || { echo "WARN: NET_9P_VIRTIO not =y (9p host share unavailable)"; }
(( fail )) && exit 1

for img in "$OUT/images/Image" "$OUT/images/rootfs.ext4"; do
    [[ -f "$img" ]] || { echo "ERROR: missing $img — see $LOG" >&2; exit 1; }
done

echo ""
echo "Build OK. Image: $OUT/images/Image   Rootfs: $OUT/images/rootfs.ext4"
echo "Boot the VM with:  $HERE/qemu-run.sh"
echo "Then follow:       $HERE/RUNBOOK.md"
