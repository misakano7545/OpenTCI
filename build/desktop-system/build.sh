#!/bin/bash
# Build the OpenTCI desktop system (Alpine Linux based) rootfs tarball and bootable ISO.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$REPO_ROOT"
. build/alpine/common.sh

BIN_DIR="${BIN_DIR:-$REPO_ROOT/dist/linux-amd64}"
OUT_DIR="${OUT_DIR:-$REPO_ROOT/dist/desktop}"
WORK_DIR="${WORK_DIR:-$REPO_ROOT/build/.out/desktop}"
VERSION="${OTCI_VERSION:-2.6.1}"

ensure_build_tools
mini="$(fetch_minirootfs)"
alpine_ver="$(alpine_version_from_file "$mini")"
log "Alpine version: $alpine_ver ($mini)"

rootfs="$WORK_DIR/rootfs"
prepare_rootfs "$rootfs" "$mini" "$alpine_ver"

rootfs_apk_add "$rootfs" \
    alpine-base openrc busybox-extras ca-certificates curl iproute2 linux-virt \
    qemu-img device-mapper kexec-tools e2fsprogs dosfstools parted ntfs-3g shadow \
    xorg-server xinit openbox xterm openssh openssl ifupdown-ng kmod grub grub-bios grub-efi efibootmgr \
    dialog luakit font-wqy-zenhei \
    "nbd?" "xf86-video-vesa?" "xf86-video-intel?" "xf86-video-qxl?" "xf86-video-dummy?" "dbus?"
# x11vnc is a remote-display server; it is only for CI screen grabs and local
# debugging, never part of the shipped TCI terminal (ADR-0004).
if [ "${OTCI_DESKTOP_DEBUG_VNC:-0}" = "1" ]; then
    rootfs_apk_add "$rootfs" x11vnc
fi
# The terminal never runs a hypervisor: qemu-img/qemu-nbd only expose QCOW2
# images as block devices (dmsetup maps them), kexec switches into the guest
# kernel, and OTCIBOOT.EFI chainloads the guest EFI loader from firmware.
for bin in qemu-img qemu-nbd dmsetup kexec; do
    found=""
    for d in /usr/bin /usr/sbin /sbin /bin; do
        if [ -x "$rootfs/$d/$bin" ]; then found=1; break; fi
    done
    [ -n "$found" ] || die "$bin missing from desktop image"
done
if [ -e "$rootfs/usr/bin/qemu-system-x86_64" ]; then die "desktop image must not ship a hypervisor (qemu-system-x86_64)"; fi
log "TCI disk tools: $(chroot "$rootfs" /usr/bin/qemu-img --version | head -1)"
chroot "$rootfs" ssh-keygen -A >/dev/null 2>&1 || true
cleanup_rootfs_mounts "$rootfs"

# TCI UEFI boot method: firmware boots OTCIBOOT.EFI which mounts the QCOW2
# guest image as a block device and chainloads the guest boot loader.
if [ -n "${OTCI_UEFI_BIN:-}" ] && [ -f "$OTCI_UEFI_BIN" ]; then
    mkdir -p "$rootfs/EFI/OTCI"
    cp "$OTCI_UEFI_BIN" "$rootfs/EFI/OTCI/OTCIBOOT.efi"
    printf 'image=\guest.qcow2
loader=\EFI\BOOT\BOOTX64.EFI
' > "$rootfs/EFI/OTCI/boot.cfg"
else
    log "OTCI_UEFI_BIN not set, UEFI QCOW2 boot loader not included"
fi

install_binaries "$rootfs" "$BIN_DIR" otci-guesttool otci-tci
install -m 0755 build/alpine/install-to-disk.sh "$rootfs/usr/local/bin/otci-install"

cp -a build/desktop-system/rootfs/. "$rootfs/"
# Overlay files come from the git checkout (runner uid); /root must stay root-owned
# or sshd StrictModes rejects /root/.ssh/authorized_keys.
chown -R 0:0 "$rootfs/root"
chmod +x "$rootfs"/etc/init.d/* "$rootfs"/usr/lib/otci/* "$rootfs"/usr/local/bin/* 2>/dev/null || true
# Load the nbd module at boot so otci-tci can map QCOW2 images.
mkdir -p "$rootfs/etc"; grep -qx nbd "$rootfs/etc/modules" 2>/dev/null || echo nbd >> "$rootfs/etc/modules"

if [ -n "${OTCI_CONSOLE_URL:-}" ]; then
    mkdir -p "$rootfs/etc/otci"
    printf '%s\n' "$OTCI_CONSOLE_URL" > "$rootfs/etc/otci/console.url"
fi

echo "misakaos-desktop" > "$rootfs/etc/hostname"
cat > "$rootfs/etc/motd" <<EOF
MisakaOS Desktop $VERSION (Alpine Linux $alpine_ver)
Guest agent: http://127.0.0.1:39601  Signal: ws://0.0.0.0:12377/signal  Ability: http://127.0.0.1:39602
Install to local disk: otci-install --yes /dev/sdX
EOF
cat > "$rootfs/etc/os-release" <<EOF
NAME="MisakaOS Desktop"
ID=misakaos-desktop
ID_LIKE=alpine
VERSION_ID="$VERSION"
PRETTY_NAME="MisakaOS Desktop $VERSION"
HOME_URL="https://github.com/misakano7545/OpenTCI"
EOF
log "OS: $(grep '^PRETTY_NAME=' "$rootfs/etc/os-release")"
printf 'MisakaOS Desktop %s (\\n) (\\l)\n\n' "$VERSION" > "$rootfs/etc/issue"
if [ -f "$rootfs/etc/inittab" ]; then
    # tty1: install wizard on live media (getty once installed); tty7: local X11 desktop.
    sed -i 's|^tty1::respawn:/sbin/getty.*|tty1::respawn:/usr/local/bin/otci-tty1|' "$rootfs/etc/inittab"
    grep -q '^tty7::' "$rootfs/etc/inittab" || printf 'tty7::respawn:/usr/local/bin/otci-desktop-session\n' >> "$rootfs/etc/inittab"
    grep -q '^ttyS0::' "$rootfs/etc/inittab" || printf 'ttyS0::respawn:/sbin/getty -L 115200 ttyS0 vt100\n' >> "$rootfs/etc/inittab"
fi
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
for svc in otci-bootmode otci-guesttool; do
    enable_service "$rootfs" "$svc" default
done

mkdir -p "$rootfs/etc/network"
cat > "$rootfs/etc/network/interfaces" <<'EOF'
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

pack_rootfs_tarball "$rootfs" "$OUT_DIR/opentci-desktop-rootfs-$VERSION-x86_64.tar.gz"

kernel="$(find "$rootfs/boot" -maxdepth 1 -name 'vmlinuz*' | head -1)"
[ -n "$kernel" ] || die "kernel not found in rootfs/boot"
iso_dir="$WORK_DIR/iso"
rm -rf "$iso_dir"
mkdir -p "$iso_dir/boot"
cp "$kernel" "$iso_dir/boot/vmlinuz"
pack_initramfs "$rootfs" "$iso_dir/boot/initrd.gz"
if [ -f "$rootfs/EFI/OTCI/OTCIBOOT.efi" ]; then
    mkdir -p "$iso_dir/EFI"
    cp -a "$rootfs/EFI/." "$iso_dir/EFI/"
fi
# bootenv=1 is the normal TCI kernel boot environment; the GRUB menu can pass
# bootenv=2/3/7 for update / install / restore flows.
# No nomodeset: UEFI has no VGA text console, so without a KMS driver (vmwgfx,
# qxl, virtio-gpu, simpledrm) the terminal screen stays dark and X11 has no display.
cmdline="rdinit=/sbin/init bootenv=1 lockdown=none kexec_load_disabled=0 console=tty0 console=ttyS0,115200 console=ttyAMA0,115200 quiet panic=10"
# Two boot entries: linked runs under a console server (falls back to
# standalone when no console URL is configured), standalone needs no server.
standalone_entry="menuentry \"MisakaOS Desktop $VERSION (standalone)\" {
    linux /boot/vmlinuz $cmdline otci.mode=standalone
    initrd /boot/initrd.gz
}"
build_grub_iso "$iso_dir" "$OUT_DIR/opentci-desktop-$VERSION-x86_64.iso" "MisakaOS Desktop $VERSION (linked)" "$cmdline otci.mode=linked" "$standalone_entry"
echo "$VERSION" > "$OUT_DIR/VERSION"
log "desktop system artifacts written to $OUT_DIR"
