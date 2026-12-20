#!/bin/sh
# First-boot preparation for the OpenTCI server system.
set -eu

mkdir -p /data/imgservice /data/console /data/upgrader /data/upgrade/incoming \
         /data/storage /data/share /data/logs /data/upgrader-auth /data/tci
chmod 0700 /data/upgrader-auth

if [ ! -s /data/upgrader-auth/client-token ]; then
    umask 077
    token="$(head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')"
    printf '%s' "$token" > /data/upgrader-auth/client-token
    chmod 0600 /data/upgrader-auth/client-token
fi

# UEFI variable access for server-side tooling when running on bare metal.
mkdir -p /sys/firmware/efi/efivars
mount -t efivarfs efivarfs /sys/firmware/efi/efivars 2>/dev/null || true

# cgroup v2 is required by k3s; OpenRC normally mounts it, keep this idempotent.
if [ -d /sys/fs/cgroup ] && ! grep -q cgroup2 /proc/mounts; then
    mount -t cgroup2 none /sys/fs/cgroup 2>/dev/null || true
fi

# Forwarding helps virtual machines reach external networks through the host.
sysctl -w net.ipv4.ip_forward=1 >/dev/null 2>&1 || true

# Hostname from a saved configuration when present.
if [ -s /etc/otci/hostname ]; then
    cat /etc/otci/hostname > /etc/hostname
    hostname "$(cat /etc/otci/hostname)" 2>/dev/null || true
fi
