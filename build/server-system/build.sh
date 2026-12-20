#!/bin/bash
# Build the OpenTCI server system (Alpine Linux based) rootfs tarball and bootable ISO.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$REPO_ROOT"
. build/alpine/common.sh

BIN_DIR="${BIN_DIR:-$REPO_ROOT/dist/linux-amd64}"
OUT_DIR="${OUT_DIR:-$REPO_ROOT/dist/server}"
WORK_DIR="${WORK_DIR:-$REPO_ROOT/build/.out/server}"
VERSION="${OTCI_VERSION:-2.6.1}"

ensure_build_tools
mini="$(fetch_minirootfs)"
alpine_ver="$(alpine_version_from_file "$mini")"
log "Alpine version: $alpine_ver ($mini)"

rootfs="$WORK_DIR/rootfs"
prepare_rootfs "$rootfs" "$mini" "$alpine_ver"

rootfs_apk_add "$rootfs" \
    alpine-base openrc busybox-extras ca-certificates curl iproute2 linux-virt \
    qemu-system-x86_64 qemu-img util-linux e2fsprogs dosfstools parted shadow \
    openssh openssl \
    "ovmf?" "samba?" "nbd?"
cleanup_rootfs_mounts "$rootfs"

install_binaries "$rootfs" "$BIN_DIR" otci-console otci-imgservice otci-upgrader otci-network

# Overlay configs, init scripts and helper programs.
cp -a build/server-system/rootfs/. "$rootfs/"
chmod +x "$rootfs"/etc/init.d/* "$rootfs"/usr/lib/otci/* 2>/dev/null || true

echo "otci-server" > "$rootfs/etc/hostname"
cat > "$rootfs/etc/motd" <<EOF
OpenTCI Server System $VERSION (Alpine Linux $alpine_ver)
Console: http://<server-ip>:33633  Image service: http://<server-ip>:60088  Upgrader: https://<server-ip>:60180
EOF
cat > "$rootfs/etc/os-release" <<EOF
NAME="OpenTCI Server"
ID=opentci
ID_LIKE=alpine
VERSION_ID="$VERSION"
PRETTY_NAME="OpenTCI Server System $VERSION"
HOME_URL="https://github.com/misakano7545/OpenTCI"
EOF
# Serial console for headless virtual machines.
if [ -f "$rootfs/etc/inittab" ] && ! grep -q '^ttyS0' "$rootfs/etc/inittab"; then
    printf 'ttyS0::respawn:/sbin/getty -L 115200 ttyS0 vt100\n' >> "$rootfs/etc/inittab"
fi
# Ensure OpenRC has the basic sysinit/boot services linked (minirootfs ships them,
# but keep this idempotent so the image also works when built from a fresh root).
for svc in devfs dmesg hwdrivers mdev; do
    if [ -f "$rootfs/etc/init.d/$svc" ]; then
        mkdir -p "$rootfs/etc/runlevels/sysinit"
        ln -sf "/etc/init.d/$svc" "$rootfs/etc/runlevels/sysinit/$svc"
    fi
done
for svc in bootmisc hostname hwclock modules networking seedrng syslog urandom; do
    if [ -f "$rootfs/etc/init.d/$svc" ]; then
        mkdir -p "$rootfs/etc/runlevels/boot"
        ln -sf "/etc/init.d/$svc" "$rootfs/etc/runlevels/boot/$svc"
    fi
done
for svc in otci-firstboot otci-imgservice otci-upgrader otci-console; do
    enable_service "$rootfs" "$svc" default
done

# Default network configuration: DHCP on the first Ethernet interface.
mkdir -p "$rootfs/etc/network"
cat > "$rootfs/etc/network/interfaces" <<'EOF'
# OpenTCI default network configuration (edited by otci-network)
auto lo
iface lo inet loopback

auto eth0
iface eth0 inet dhcp
EOF

# Rootfs tarball for direct use / inspection.
pack_rootfs_tarball "$rootfs" "$OUT_DIR/opentci-server-rootfs-$VERSION-x86_64.tar.gz"

# Bootable live ISO: full rootfs is packed into the initramfs.
kernel="$(find "$rootfs/boot" -maxdepth 1 -name 'vmlinuz*' | head -1)"
[ -n "$kernel" ] || die "kernel not found in rootfs/boot"
iso_dir="$WORK_DIR/iso"
rm -rf "$iso_dir"
mkdir -p "$iso_dir/boot"
cp "$kernel" "$iso_dir/boot/vmlinuz"
pack_initramfs "$rootfs" "$iso_dir/boot/initrd.gz"
cmdline="rdinit=/sbin/init console=tty0 console=ttyS0,115200 console=ttyAMA0,115200 nomodeset quiet panic=10"
build_grub_iso "$iso_dir" "$OUT_DIR/opentci-server-$VERSION-x86_64.iso" "OpenTCI Server System $VERSION" "$cmdline"
echo "$VERSION" > "$OUT_DIR/VERSION"
log "server system artifacts written to $OUT_DIR"
