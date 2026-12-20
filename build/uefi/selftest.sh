#!/bin/bash
# Self-test: OVMF boots OTCIBOOT.EFI, which reads a QCOW2 (with backing diff),
# exposes it as a block device and chainloads the guest EFI payload from it.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
WORK="${WORK:-$ROOT/build/.out/uefi}"
rm -rf "$WORK"; mkdir -p "$WORK"

bash "$ROOT/build/uefi/build.sh" "$ROOT/build/uefi/otciboot.c" "$WORK/otciboot.efi"
bash "$ROOT/build/uefi/build.sh" "$ROOT/build/uefi/guesttest.c" "$WORK/guesttest.efi"

# guest ESP partition (FAT16) holding the payload
dd if=/dev/zero of="$WORK/part.fat" bs=1M count=32 status=none
mkfs.vfat -F 16 "$WORK/part.fat" >/dev/null
mmd -i "$WORK/part.fat" ::EFI ::EFI/BOOT
mcopy -i "$WORK/part.fat" "$WORK/guesttest.efi" ::EFI/BOOT/BOOTX64.EFI

# guest disk: MBR + one FAT partition, converted to qcow2 plus a diff overlay
dd if=/dev/zero of="$WORK/guest.raw" bs=1M count=40 status=none
python3 - "$WORK/guest.raw" <<'PY'
import struct, sys
p = open(sys.argv[1], 'r+b')
mbr = bytearray(512)
entry = bytearray(16)
entry[4] = 0x0c
struct.pack_into('<II', entry, 8, 2048, 65536)
mbr[446:462] = entry
mbr[510:512] = b'\x55\xaa'
p.seek(0); p.write(mbr); p.close()
PY
dd if="$WORK/part.fat" of="$WORK/guest.raw" bs=512 seek=2048 conv=notrunc status=none
qemu-img convert -f raw -O qcow2 "$WORK/guest.raw" "$WORK/guest.qcow2"
(cd "$WORK" && qemu-img create -f qcow2 -b guest.qcow2 -F qcow2 guest.diff.qcow2 >/dev/null)

# boot volume seen by OVMF: OTCIBOOT + config + guest images
dd if=/dev/zero of="$WORK/esp.fat" bs=1M count=128 status=none
mkfs.vfat -F 32 "$WORK/esp.fat" >/dev/null
mmd -i "$WORK/esp.fat" ::EFI ::EFI/BOOT ::EFI/OTCI
mcopy -i "$WORK/esp.fat" "$WORK/otciboot.efi" ::EFI/BOOT/BOOTX64.EFI
printf 'image=\\guest.diff.qcow2\nloader=\\EFI\\BOOT\\BOOTX64.EFI\n' > "$WORK/boot.cfg"
mcopy -i "$WORK/esp.fat" "$WORK/boot.cfg" ::EFI/OTCI/boot.cfg
mcopy -i "$WORK/esp.fat" "$WORK/guest.qcow2" ::guest.qcow2
mcopy -i "$WORK/esp.fat" "$WORK/guest.diff.qcow2" ::guest.diff.qcow2

code=""; vars=""
for c in /usr/share/OVMF/OVMF_CODE_4M.fd /usr/share/OVMF/OVMF_CODE.fd /usr/share/ovmf/OVMF.fd; do [ -f "$c" ] && code="$c" && break; done
for v in /usr/share/OVMF/OVMF_VARS_4M.fd /usr/share/OVMF/OVMF_VARS.fd; do [ -f "$v" ] && vars="$v" && break; done
[ -n "$code" ] || { echo "OVMF firmware not found" >&2; exit 1; }
args=(-machine q35 -m 512 -display none -no-reboot -serial "file:$WORK/serial.log")
if [ -n "$vars" ]; then
    cp "$vars" "$WORK/OVMF_VARS.fd"
    args+=(-drive "if=pflash,format=raw,readonly=on,file=$code" -drive "if=pflash,format=raw,file=$WORK/OVMF_VARS.fd")
else
    args+=(-bios "$code")
fi
args+=(-drive "file=$WORK/esp.fat,format=raw,if=virtio")
timeout 90 qemu-system-x86_64 "${args[@]}" >/dev/null 2>&1 || true
cat "$WORK/serial.log" || true
grep -q "OTCIBOOT-START" "$WORK/serial.log" || { echo "OTCIBOOT did not start"; exit 1; }
grep -q "GUESTOS-OK" "$WORK/serial.log" || { echo "guest EFI payload was not chainloaded"; exit 1; }
echo "UEFI QCOW2 boot self-test passed"
