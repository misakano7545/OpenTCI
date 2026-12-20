#!/bin/sh
# Coexist (dual-boot) install check, run inside the server VM from the live ISO.
# Target is the secondary disk /dev/vda: ESP = vda1, root = vda2.
set -eu
echo "== coexist install on /dev/vda"
parted -s /dev/vda mklabel gpt
parted -s /dev/vda mkpart esp fat32 1MiB 257MiB
parted -s /dev/vda set 1 esp on
parted -s /dev/vda mkpart other ext4 257MiB 100%
partprobe /dev/vda 2>/dev/null || true
sleep 2
mkfs.vfat -F 32 -n OTHER-ESP /dev/vda1 >/dev/null
mkfs.ext4 -F -q /dev/vda2
mkdir -p /tmp/other
mount /dev/vda2 /tmp/other
echo OTHER-OS-MARKER > /tmp/other/marker.txt
mkdir -p /tmp/other/boot/grub
printf 'menuentry "Other OS" {\n    echo hi\n}\n' > /tmp/other/boot/grub/grub.cfg
umount /tmp/other

otci-install --yes --root-part /dev/vda2 --esp-part /dev/vda1
mount /dev/vda2 /tmp/other
grep -q OTHER-OS-MARKER /tmp/other/marker.txt
grep -q "Other OS" /tmp/other/boot/grub/grub.cfg
grep -q "MisakaOS" /tmp/other/boot/grub/grub.cfg
test -f /tmp/other/boot/initramfs-*
test -f /tmp/other/boot/efi/EFI/BOOT/BOOTX64.EFI || ls /tmp/other/boot/efi/EFI/BOOT/
umount /tmp/other
echo COEXIST-OK
