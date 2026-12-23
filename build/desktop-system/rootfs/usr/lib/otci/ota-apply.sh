#!/bin/sh
# Local OTA update: unpack a staged desktop rootfs tarball onto / (the
# original ota-update-iso.sh equivalent for a local rootfs update tarball).
# The payload is a generic CI rootfs, so device-owned files (boot config with
# the installed root UUID, fstab, host keys) must be preserved or the machine
# boots to an initramfs shell after the update.
set -eu
payload=""
for f in /mnt/disk/download/ota/*.tar.gz /mnt/disk/download/opentci-desktop-rootfs-*.tar.gz; do
    if [ -f "$f" ]; then payload="$f"; break; fi
done
if [ -z "$payload" ]; then
    echo "no update payload staged"
    exit 0
fi
echo "applying $payload"
tar -xzf "$payload" -C / \
    --exclude='./boot/grub/grub.cfg' \
    --exclude='./etc/fstab' \
    --exclude='./etc/hostname' \
    --exclude='./etc/otci' \
    --exclude='./etc/ssh/ssh_host_*' \
    --exclude='./root/.ssh/authorized_keys'
/usr/local/bin/otci-guesttool efivar set BootHostForceOnce 2 >/dev/null 2>&1 || true
echo "applied $payload"
