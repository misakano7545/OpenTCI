#!/bin/sh
# Local OTA update: unpack a staged desktop rootfs tarball onto / (the
# original ota-update-iso.sh equivalent for a local rootfs update tarball).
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
tar -xzf "$payload" -C /
/usr/local/bin/otci-guesttool efivar set BootHostForceOnce 2 >/dev/null 2>&1 || true
echo "applied $payload"
