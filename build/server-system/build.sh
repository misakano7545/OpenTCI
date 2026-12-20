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
    qemu-system-x86_64 qemu-img ovmf device-mapper util-linux e2fsprogs dosfstools parted shadow \
    openssh openssl iptables ip6tables ifupdown-ng kmod grub grub-bios grub-efi efibootmgr \
    "samba?" "nbd?"
# The server manages TCI images (create base, diff overlay, restore) and runs QEMU VMs.
for bin in qemu-system-x86_64 qemu-img qemu-nbd; do
    [ -x "$rootfs/usr/bin/$bin" ] || die "$bin missing from server image"
done
found=""
for d in /sbin /usr/sbin /bin /usr/bin; do
    if [ -x "$rootfs/$d/dmsetup" ]; then found=1; break; fi
done
[ -n "$found" ] || die "dmsetup missing from server image"
log "QEMU: $(chroot "$rootfs" /usr/bin/qemu-system-x86_64 --version | head -1)"
chroot "$rootfs" ssh-keygen -A >/dev/null 2>&1 || true
cleanup_rootfs_mounts "$rootfs"

install_binaries "$rootfs" "$BIN_DIR" otci-console otci-imgservice otci-upgrader otci-network otci-tci
install -m 0755 build/alpine/install-to-disk.sh "$rootfs/usr/local/bin/otci-install"

# k3s binary is hosted by the image so the upgrader can import images and
# restart the cluster service on real hardware.
k3s_version="${OTCI_K3S_VERSION:-v1.30.4+k3s1}"
k3s_url_version="${k3s_version//+/%2B}"
log "installing k3s $k3s_version"
curl -fsSL -o "$rootfs/usr/local/bin/k3s" "https://github.com/k3s-io/k3s/releases/download/${k3s_url_version}/k3s"
curl -fsSL -o "$BUILD_CACHE/k3s.sha256sum" "https://github.com/k3s-io/k3s/releases/download/${k3s_url_version}/sha256sum-amd64.txt"
k3s_sum="$(awk '$2 == "k3s" {print $1}' "$BUILD_CACHE/k3s.sha256sum")"
[ -n "$k3s_sum" ] || die "cannot find k3s checksum in sha256sum-amd64.txt"
echo "$k3s_sum  $rootfs/usr/local/bin/k3s" | sha256sum -c - >/dev/null || die "k3s checksum mismatch"
chmod 0755 "$rootfs/usr/local/bin/k3s"
ln -sf k3s "$rootfs/usr/local/bin/kubectl"
ln -sf k3s "$rootfs/usr/local/bin/ctr"
ln -sf k3s "$rootfs/usr/local/bin/crictl"

# Overlay configs, init scripts and helper programs.
cp -a build/server-system/rootfs/. "$rootfs/"
chmod +x "$rootfs"/etc/init.d/* "$rootfs"/usr/lib/otci/* 2>/dev/null || true

echo "misakaos-server" > "$rootfs/etc/hostname"
cat > "$rootfs/etc/motd" <<EOF
MisakaOS Server $VERSION (Alpine Linux $alpine_ver)
Console: http://<server-ip>:33633  Image service: http://<server-ip>:60088  Upgrader: https://<server-ip>:60180
Install to local disk: otci-install --yes /dev/sdX
EOF
cat > "$rootfs/etc/os-release" <<EOF
NAME="MisakaOS Server"
ID=misakaos
ID_LIKE=alpine
VERSION_ID="$VERSION"
PRETTY_NAME="MisakaOS Server $VERSION"
HOME_URL="https://github.com/misakano7545/OpenTCI"
EOF
log "OS: $(grep '^PRETTY_NAME=' "$rootfs/etc/os-release")"
# Serial console for headless virtual machines.
if [ -f "$rootfs/etc/inittab" ] && ! grep -q '^ttyS0' "$rootfs/etc/inittab"; then
    printf 'ttyS0::respawn:/sbin/getty -L 115200 ttyS0 vt100\n' >> "$rootfs/etc/inittab"
fi
# Ensure OpenRC has the basic sysinit/boot services linked (minirootfs ships them,
# but keep this idempotent so the image also works when built from a fresh root).
for svc in devfs dmesg hwdrivers mdev procfs sysfs; do
    if [ -f "$rootfs/etc/init.d/$svc" ]; then
        mkdir -p "$rootfs/etc/runlevels/sysinit"
        ln -sf "/etc/init.d/$svc" "$rootfs/etc/runlevels/sysinit/$svc"
    fi
done
for svc in bootmisc hostname hwclock modules networking seedrng syslog urandom swap sysctl; do
    if [ -f "$rootfs/etc/init.d/$svc" ]; then
        mkdir -p "$rootfs/etc/runlevels/boot"
        ln -sf "/etc/init.d/$svc" "$rootfs/etc/runlevels/boot/$svc"
    fi
done
for svc in otci-firstboot otci-imgservice otci-upgrader otci-console otci-report k3s; do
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

# Optional SSH access: inject a public key and enable sshd when the build is given one.
if [ -n "${OTCI_ROOT_SSH_KEY:-}" ]; then
    mkdir -p "$rootfs/root/.ssh"
    printf '%s\n' "$OTCI_ROOT_SSH_KEY" > "$rootfs/root/.ssh/authorized_keys"
    chmod 0700 "$rootfs/root/.ssh" && chmod 0600 "$rootfs/root/.ssh/authorized_keys"
    mkdir -p "$rootfs/etc/ssh"
    if ! grep -q '^# otci-ssh' "$rootfs/etc/ssh/sshd_config" 2>/dev/null; then
        cat >> "$rootfs/etc/ssh/sshd_config" <<'EOF'

# otci-ssh
PermitRootLogin prohibit-password
PubkeyAuthentication yes
PasswordAuthentication no
EOF
    fi
    enable_service "$rootfs" sshd default
fi

# Bootable live ISO: full rootfs is packed into the initramfs.
kernel="$(find "$rootfs/boot" -maxdepth 1 -name 'vmlinuz*' | head -1)"
[ -n "$kernel" ] || die "kernel not found in rootfs/boot"
iso_dir="$WORK_DIR/iso"
rm -rf "$iso_dir"
mkdir -p "$iso_dir/boot"
cp "$kernel" "$iso_dir/boot/vmlinuz"
pack_initramfs "$rootfs" "$iso_dir/boot/initrd.gz"
cmdline="rdinit=/sbin/init console=tty0 console=ttyS0,115200 console=ttyAMA0,115200 nomodeset quiet panic=10"

# PXE boot files shipped inside the server image (console serves them via TFTP/HTTP).
pxe_root="$rootfs/data/console/pxe/tftp-root"
mkdir -p "$pxe_root"
cp "$kernel" "$pxe_root/vmlinuz"
cp "$iso_dir/boot/initrd.gz" "$pxe_root/initrd.gz"
cat > "$pxe_root/grub.cfg" <<EOF
set timeout=3
menuentry "MisakaOS Server $VERSION (PXE)" {
    linux /vmlinuz $cmdline
    initrd /initrd.gz
}
EOF

# Rootfs tarball for direct use / inspection.

pack_rootfs_tarball "$rootfs" "$OUT_DIR/opentci-server-rootfs-$VERSION-x86_64.tar.gz"
build_grub_iso "$iso_dir" "$OUT_DIR/opentci-server-$VERSION-x86_64.iso" "MisakaOS Server $VERSION" "$cmdline"
echo "$VERSION" > "$OUT_DIR/VERSION"
log "server system artifacts written to $OUT_DIR"
