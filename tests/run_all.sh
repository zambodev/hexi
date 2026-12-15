#!/usr/bin/env bash
# Run every tests/test_*.py suite file in batch; exit non-zero on any failure.
cd "$(dirname "$0")/.." || exit 1

if [ ! -x hexi ]; then echo "hexi binary missing — run: go build -o hexi ." >&2; exit 1; fi
md5_before=$(md5sum test_binary.bin | cut -d' ' -f1)

fail=0
shopt -s nullglob
for t in tests/test_*.py; do
    echo "== $t"
    python3 "$t" || fail=1
done

md5_after=$(md5sum test_binary.bin | cut -d' ' -f1)
if [ "$md5_before" != "$md5_after" ]; then
    echo "FAIL: test_binary.bin changed during the run" >&2; fail=1
fi
exit $fail