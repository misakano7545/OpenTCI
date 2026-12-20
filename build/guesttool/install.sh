#!/bin/sh
# Install the OpenTCI guest agent on an Alpine Linux terminal.
set -eu
if [ "$(id -u)" -ne 0 ]; then
    echo "please run as root" >&2
    exit 1
fi
here="$(cd "$(dirname "$0")" && pwd)"
install -D -m 0755 "$here/otci-guesttool" /usr/local/bin/otci-guesttool
install -D -m 0755 "$here/otci-guesttool.openrc" /etc/init.d/otci-guesttool
mkdir -p /var/lib/otci-guesttool /mnt/disk/config /cow /run/otci
if command -v rc-update >/dev/null 2>&1; then
    rc-update add otci-guesttool default
    rc-service otci-guesttool restart || rc-service otci-guesttool start
fi
echo "otci-guesttool installed"
