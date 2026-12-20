#!/bin/sh
# Install the running OpenTCI (MisakaOS) live system onto a local disk.
# Usage (from the live system, as root): otci-install [--yes] /dev/sdX
set -eu

TARGET=""
YES=0
for arg in "$@"; do
    case "$arg" in
        -y|--yes) YES=1 ;;
        -*) echo "unknown option: $arg" >&2; exit 2 ;;
        *) TARGET="$arg" ;;
    esac
done
if [ -z "$TARGET" ]; then
    echo "usage: otci-install [--yes] /dev/sdX" >&2
    echo "target disks:" >&2
    lsblk -dno NAME,SIZE,MODEL 2>/dev/null | sed 's/^/  \/dev\//' >&2 || true
    exit 2
fi
if [ "$(id -u)" -ne 0 ]; then echo "must run as root" >&2; exit 1; fi
if [ ! -b "$TARGET" ]; then echo "not a block device: $TARGET" >&2; exit 1; fi
if [ "$YES" != 1 ]; then
    printf 'WARNING: %s will be completely erased. Type YES to continue: ' "$TARGET"
    read -r answer
    [ "$answer" = "YES" ] || { echo "aborted"; exit 1; }
fi

# 1. Partition: BIOS boot (1M), ESP (256M), root (rest).
parted -s "$TARGET" mklabel gpt
parted -s "$TARGET" mkpart bios 1MiB 2MiB
parted -s "$TARGET" set 1 bios_grub on
parted -s "$TARGET" mkpart esp fat32 2MiB 258MiB
parted -s "$TARGET" set 2 esp on
parted -s "$TARGET" mkpart root ext4 258MiB 100%
partprobe "$TARGET" 2>/dev/null || true
sleep 1
case "$TARGET" in
    /dev/nvme*|/dev/mmcblk*|/dev/loop*) P="${TARGET}p" ;;
    *) P="$TARGET" ;;
esac
ESPDEV="${P}2"; ROOTDEV="${P}3"
for d in "$ESPDEV" "$ROOTDEV"; do
    i=0
    while [ ! -b "$d" ] && [ $i -lt 20 ]; do sleep 0.5; i=$((i+1)); done
    [ -b "$d" ] || { echo "partition device missing: $d" >&2; exit 1; }
done

# 2. Filesystems. UUIDs are generated here so the boot loader config never
# depends on blkid being present (busybox blkid on the desktop image differs).
UUID_ROOT=$(od -An -tx1 -N16 /dev/urandom | tr -d ' \n')
UUID_ROOT=$(printf '%s' "$UUID_ROOT" | awk '{print substr($0,1,8)"-"substr($0,9,4)"-"substr($0,13,4)"-"substr($0,17,4)"-"substr($0,21,12)}')
ESP_ID=$(od -An -tx1 -N4 /dev/urandom | tr -d ' \n' | tr 'a-f' 'A-F')
UUID_ESP="${ESP_ID%????}-${ESP_ID#????}"
mkfs.vfat -F 32 -n OTCI-ESP -i "$ESP_ID" "$ESPDEV" >/dev/null
mkfs.ext4 -F -q -L otci-root -U "$UUID_ROOT" "$ROOTDEV"

# 3. Copy the live root filesystem.
ROOTMNT=/mnt/otci-target
mkdir -p "$ROOTMNT"
mount -t ext4 "$ROOTDEV" "$ROOTMNT"
# Quiesce live services so copied SQLite databases are consistent.
for s in otci-console otci-imgservice otci-upgrader k3s; do rc-service "$s" stop 2>/dev/null || true; done
tar -C / \
    --exclude=./proc --exclude=./sys --exclude=./dev --exclude=./run \
    --exclude=./tmp --exclude=./mnt --exclude=./media --exclude=./cow \
    --exclude=./boot/efi \
    -cf - . | tar -C "$ROOTMNT" -xf -
# Start the installed system with clean runtime state, not the live session's.
rm -f "$ROOTMNT"/data/console/local.db* "$ROOTMNT"/data/imgservice/imgservice.db*       "$ROOTMNT"/data/upgrader/upgrader.db* "$ROOTMNT"/var/log/otci-*.log
mkdir -p "$ROOTMNT/boot/efi" "$ROOTMNT/proc" "$ROOTMNT/sys" "$ROOTMNT/dev" "$ROOTMNT/run"
mount -t vfat "$ESPDEV" "$ROOTMNT/boot/efi"

# 4. fstab from the generated UUIDs.
cat > "$ROOTMNT/etc/fstab" <<EOF
UUID=$UUID_ROOT /          ext4 defaults,noatime 0 1
UUID=$UUID_ESP  /boot/efi  vfat defaults,noatime 0 2
EOF

# 5. Kernel and initramfs: keep the live kernel, generate a normal initramfs.
VMLINUZ=$(ls "$ROOTMNT"/boot/vmlinuz* 2>/dev/null | head -1)
[ -n "$VMLINUZ" ] || { echo "no kernel in /boot" >&2; exit 1; }
KVER=$(basename "$VMLINUZ" | sed 's/^vmlinuz-//')
INITRD="$ROOTMNT/boot/initramfs-$KVER"
for d in dev proc sys; do
    mount --rbind "/$d" "$ROOTMNT/$d" 2>/dev/null || true
done
if [ ! -f "$INITRD" ]; then
    chroot "$ROOTMNT" mkinitfs -o "/boot/initramfs-$KVER" "$KVER"
fi

# 6. GRUB (UEFI + BIOS).
chroot "$ROOTMNT" grub-install --target=x86_64-efi --efi-directory=/boot/efi \
    --boot-directory=/boot --removable --no-nvram
chroot "$ROOTMNT" grub-install --target=i386-pc --boot-directory=/boot "$TARGET" || \
    echo "warning: BIOS GRUB install failed; UEFI boot still works" >&2

# 7. grub.cfg for the installed system (kernel/initrd stay on the root fs).
VERSION=$(sed -n 's/^VERSION_ID="\(.*\)"$/\1/p' "$ROOTMNT/etc/os-release" 2>/dev/null | head -1)
DESKTOP=0
CMDLINE="root=UUID=$UUID_ROOT rootfstype=ext4 rw console=tty0 console=ttyS0,115200 console=ttyAMA0,115200 panic=10"
if grep -q '^ID=misakaos-desktop' "$ROOTMNT/etc/os-release" 2>/dev/null; then
    DESKTOP=1
    CMDLINE="root=UUID=$UUID_ROOT rootfstype=ext4 rw bootenv=1 lockdown=none kexec_load_disabled=0 console=tty0 console=ttyS0,115200 console=ttyAMA0,115200 panic=10"
fi
cat > "$ROOTMNT/boot/grub/grub.cfg" <<EOF
set timeout=3
set default=0
menuentry "MisakaOS $VERSION (installed)" {
    linux /boot/vmlinuz-$KVER $CMDLINE
    initrd /boot/initramfs-$KVER
}
EOF
if [ "$DESKTOP" = 1 ]; then
    cat >> "$ROOTMNT/boot/grub/grub.cfg" <<EOF
menuentry "MisakaOS $VERSION (installed, 单机模式)" {
    linux /boot/vmlinuz-$KVER $CMDLINE otci.mode=standalone
    initrd /boot/initramfs-$KVER
}
EOF
fi
if [ -f "$ROOTMNT/boot/efi/EFI/OTCI/OTCIBOOT.efi" ]; then
    cat >> "$ROOTMNT/boot/grub/grub.cfg" <<EOF
menuentry "MisakaOS $VERSION (installed, TCI UEFI QCOW2)" {
    chainloader /boot/efi/EFI/OTCI/OTCIBOOT.efi
}
EOF
fi

mkdir -p "$ROOTMNT/etc/otci"
echo "installed $VERSION to $TARGET" > "$ROOTMNT/etc/otci/installed"

# 8. Tear down and report.
sync
umount "$ROOTMNT/boot/efi" 2>/dev/null || true
umount "$ROOTMNT" 2>/dev/null || true
echo "installed to $TARGET (root UUID $UUID_ROOT)"
echo "remove the install media and reboot from the disk"
