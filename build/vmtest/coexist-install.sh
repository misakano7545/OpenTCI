#!/bin/sh
# Coexist (dual-boot) install check, run inside the server VM from the live ISO.
# Secondary disk /dev/vda: vda1 ESP (existing, must be preserved), vda2 root
# target (formatted), vda3 another OS (must stay untouched).
set -eu
echo "== coexist install on /dev/vda2 (esp /dev/vda1)"
parted -s /dev/vda mklabel gpt
parted -s /dev/vda mkpart esp fat32 1MiB 257MiB
parted -s /dev/vda set 1 esp on
parted -s /dev/vda mkpart target ext4 257MiB 2049MiB
parted -s /dev/vda mkpart other ext4 2049MiB 100%
partprobe /dev/vda 2>/dev/null || true
sleep 2
mkfs.vfat -F 32 -n OTHER-ESP /dev/vda1 >/dev/null
mkfs.ext4 -F -q /dev/vda2
mkfs.ext4 -F -q -L other-os /dev/vda3

mkdir -p /tmp/esp
mount /dev/vda1 /tmp/esp
mkdir -p /tmp/esp/EFI/OTHER
echo KEEP-ESP > /tmp/esp/EFI/OTHER/keep.txt
umount /tmp/esp
mkdir -p /tmp/other
mount /dev/vda3 /tmp/other
echo OTHER-OS-MARKER > /tmp/other/marker.txt
umount /tmp/other

otci-install --yes --root-part /dev/vda2 --esp-part /dev/vda1

mount /dev/vda3 /tmp/other
grep -q OTHER-OS-MARKER /tmp/other/marker.txt
umount /tmp/other
mount /dev/vda1 /tmp/esp
grep -q KEEP-ESP /tmp/esp/EFI/OTHER/keep.txt
test -f /tmp/esp/EFI/BOOT/BOOTX64.EFI
umount /tmp/esp
mount /dev/vda2 /tmp/other
grep -q "MisakaOS" /tmp/other/boot/grub/grub.cfg
test -f /tmp/other/boot/initramfs-*
grep -q "/boot/efi" /tmp/other/etc/fstab
cat /tmp/other/etc/otci/installed
umount /tmp/other
echo COEXIST-OK
