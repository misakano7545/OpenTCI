#!/bin/sh
# Multi-system coexist check, run inside the server VM from the live ISO.
# /dev/vda layout: vda1 shared ESP, vda2 root A, vda3 root B, vda4 another OS.
# Installs twice (A then B) and checks: shared ESP menu accumulates both
# entries, existing ESP content and vda4 survive, firmware entry is added.
set -eu
echo "== multi-OS coexist install (A=/dev/vda2 B=/dev/vda3 esp=/dev/vda1)"
parted -s /dev/vda mklabel gpt
parted -s /dev/vda mkpart esp fat32 1MiB 257MiB
parted -s /dev/vda set 1 esp on
parted -s /dev/vda mkpart rootA ext4 257MiB 1281MiB
parted -s /dev/vda mkpart rootB ext4 1281MiB 2305MiB
parted -s /dev/vda mkpart other ext4 2305MiB 100%
partprobe /dev/vda 2>/dev/null || true
sleep 2
mkfs.vfat -F 32 -n SHARED-ESP /dev/vda1 >/dev/null
mkfs.ext4 -F -q /dev/vda2
mkfs.ext4 -F -q /dev/vda3
mkfs.ext4 -F -q -L other-os /dev/vda4

# Pre-existing ESP content: fallback loader + another OS's dir (must survive).
mkdir -p /tmp/esp
mount /dev/vda1 /tmp/esp
mkdir -p /tmp/esp/EFI/BOOT /tmp/esp/EFI/OTHER
echo KEEP-BOOT > /tmp/esp/EFI/BOOT/BOOTX64.EFI
echo KEEP-ESP > /tmp/esp/EFI/OTHER/keep.txt
umount /tmp/esp
mkdir -p /tmp/other
mount /dev/vda4 /tmp/other
echo OTHER-OS-MARKER > /tmp/other/marker.txt
umount /tmp/other

otci-install --yes --root-part /dev/vda2 --esp-part /dev/vda1
otci-install --yes --root-part /dev/vda3 --esp-part /dev/vda1

mount /dev/vda4 /tmp/other
grep -q OTHER-OS-MARKER /tmp/other/marker.txt
umount /tmp/other
mount /dev/vda1 /tmp/esp
[ "$(cat /tmp/esp/EFI/BOOT/BOOTX64.EFI)" = "KEEP-BOOT" ]
grep -q KEEP-ESP /tmp/esp/EFI/OTHER/keep.txt
test -f /tmp/esp/EFI/misakaos/grubx64.efi
grep -q 'set timeout=5' /tmp/esp/EFI/misakaos/menu.cfg
[ "$(grep -c '^# misakaos-root:' /tmp/esp/EFI/misakaos/menu.cfg)" = 2 ]
grep -q "root $(lsblk -no UUID /dev/vda2)" /tmp/esp/EFI/misakaos/menu.cfg
grep -q "root $(lsblk -no UUID /dev/vda3)" /tmp/esp/EFI/misakaos/menu.cfg
umount /tmp/esp
for d in /dev/vda2 /dev/vda3; do
    mount "$d" /tmp/other
    grep -q "configfile" /tmp/other/boot/grub/grub.cfg
    test -f /tmp/other/boot/initramfs-*
    cat /tmp/other/etc/otci/installed
    umount /tmp/other
done
efibootmgr | grep -q "MisakaOS" || { echo "no MisakaOS firmware entry"; efibootmgr; exit 1; }
echo COEXIST-OK
