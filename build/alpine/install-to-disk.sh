#!/bin/sh
# Install the running OpenTCI (MisakaOS) live system onto a local disk.
# Usage (from the live system, as root):
#   otci-install [--yes] /dev/sdX                                   whole disk: GPT + ESP + ext4 root
#   otci-install [--yes] --root-part /dev/sdX3 --esp-part /dev/sdX2 existing partitions (dual-boot:
#                                                                   only root is formatted, GRUB entry appended)
set -eu

TARGET=""
YES=0
ROOT_PART=""
ESP_PART=""
while [ $# -gt 0 ]; do
    case "$1" in
        -y|--yes) YES=1 ;;
        --root-part) ROOT_PART="$2"; shift ;;
        --esp-part) ESP_PART="$2"; shift ;;
        -*) echo "unknown option: $1" >&2; exit 2 ;;
        *) TARGET="$1" ;;
    esac
    shift
done
COEXIST=0
if [ -n "$ROOT_PART" ] || [ -n "$ESP_PART" ]; then
    if [ -z "$ROOT_PART" ] || [ -z "$ESP_PART" ]; then
        echo "--root-part and --esp-part must be given together" >&2
        exit 2
    fi
    if [ ! -b "$ROOT_PART" ] || [ ! -b "$ESP_PART" ]; then
        echo "not a block device: $ROOT_PART / $ESP_PART" >&2
        exit 1
    fi
    COEXIST=1
    TARGET="/dev/$(lsblk -no PKNAME "$ROOT_PART" 2>/dev/null | head -1)"
elif [ -z "$TARGET" ]; then
    echo "usage: otci-install [--yes] /dev/sdX | --root-part /dev/sdX3 --esp-part /dev/sdX2" >&2
    echo "disks and partitions:" >&2
    lsblk -o NAME,SIZE,FSTYPE,LABEL,UUID 2>/dev/null | sed 's/^/  /' >&2 || true
    exit 2
fi
if [ "$(id -u)" -ne 0 ]; then echo "must run as root" >&2; exit 1; fi
if [ "$COEXIST" = 0 ] && [ ! -b "$TARGET" ]; then echo "not a block device: $TARGET" >&2; exit 1; fi
if [ "$YES" != 1 ]; then
    printf 'WARNING: %s will be erased. Type YES to continue: ' "${ROOT_PART:-$TARGET}"
    read -r answer
    [ "$answer" = "YES" ] || { echo "aborted"; exit 1; }
fi

ROOTMNT=/mnt/otci-target
ROOT_MNTED=0
ESP_MNTED=0
cleanup() {
    if [ "$ESP_MNTED" = 1 ]; then umount "$ROOTMNT/boot/efi" 2>/dev/null || true; fi
    # grub-install chroot bind-mounts /dev /proc /sys under the target; without
    # releasing them the root umount fails (target busy) and the target disk
    # stays mounted, so a second install sees "Partition(s) are being used".
    for d in sys proc dev; do umount -l "$ROOTMNT/$d" 2>/dev/null || true; done
    if [ "$ROOT_MNTED" = 1 ]; then umount "$ROOTMNT" 2>/dev/null || umount -l "$ROOTMNT" 2>/dev/null || true; fi
}
trap cleanup EXIT INT TERM

if [ "$COEXIST" = 0 ]; then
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
else
    ROOTDEV="$ROOT_PART"; ESPDEV="$ESP_PART"
fi

# 2. Filesystems. UUIDs are generated here so the boot loader config never
# depends on parsing blkid output (busybox blkid differs by image).
UUID_ROOT=$(od -An -tx1 -N16 /dev/urandom | tr -d ' \n')
# force RFC 4122 version-4 / variant-10 bits
UUID_ROOT=$(printf '%s' "$UUID_ROOT" | awk '{r=substr($0,1,12) "4" substr($0,14,3); c=substr($0,17,1); if (index("89ab", c)==0) c="a"; print r c substr($0,18,15)}')
UUID_ROOT=$(printf '%s' "$UUID_ROOT" | awk '{print substr($0,1,8)"-"substr($0,9,4)"-"substr($0,13,4)"-"substr($0,17,4)"-"substr($0,21,12)}')
mkfs.ext4 -F -q -L otci-root -U "$UUID_ROOT" "$ROOTDEV"
if [ "$COEXIST" = 0 ]; then
    ESP_ID=$(od -An -tx1 -N4 /dev/urandom | tr -d ' \n' | tr 'a-f' 'A-F')
    UUID_ESP="${ESP_ID%????}-${ESP_ID#????}"
    mkfs.vfat -F 32 -n OTCI-ESP -i "$ESP_ID" "$ESPDEV" >/dev/null
else
    UUID_ESP=$(blkid "$ESPDEV" 2>/dev/null | sed -n 's/.* UUID="\([^"]*\)".*/\1/p' | head -1)
    [ -n "$UUID_ESP" ] || UUID_ESP=$(lsblk -no UUID "$ESPDEV" 2>/dev/null | head -1)
fi

# 3. Copy the live root filesystem.
mkdir -p "$ROOTMNT"
mount -t ext4 "$ROOTDEV" "$ROOTMNT"; ROOT_MNTED=1
# Quiesce live services so copied SQLite databases are consistent.
for s in otci-console otci-imgservice otci-upgrader k3s; do rc-service "$s" stop 2>/dev/null || true; done
tar -C / \
    --exclude=./proc --exclude=./sys --exclude=./dev --exclude=./run \
    --exclude=./tmp --exclude=./mnt --exclude=./media --exclude=./cow \
    --exclude=./boot/efi \
    -cf - . | tar -C "$ROOTMNT" -xf -
# Start the installed system with clean runtime state, not the live session's.
rm -f "$ROOTMNT"/data/console/local.db* "$ROOTMNT"/data/imgservice/imgservice.db* \
      "$ROOTMNT"/data/upgrader/upgrader.db* "$ROOTMNT"/var/log/otci-*.log
mkdir -p "$ROOTMNT/boot/efi" "$ROOTMNT/proc" "$ROOTMNT/sys" "$ROOTMNT/dev" "$ROOTMNT/run"
mount -t vfat "$ESPDEV" "$ROOTMNT/boot/efi"; ESP_MNTED=1

# 4. fstab from the generated UUIDs.
cat > "$ROOTMNT/etc/fstab" <<EOF
UUID=$UUID_ROOT /          ext4 defaults,noatime 0 1
${UUID_ESP:+UUID=$UUID_ESP  /boot/efi  vfat defaults,noatime 0 2}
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

# 6. GRUB.
# Whole disk: removable install (\EFI\BOOT\BOOTX64.EFI) + BIOS stage.
# Coexist (any number of systems): own loader \EFI\misakaos\grubx64.efi, so
# \EFI\BOOT and every other system's loader stay untouched.
if [ "$COEXIST" = 0 ]; then
    chroot "$ROOTMNT" grub-install --target=x86_64-efi --efi-directory=/boot/efi \
        --boot-directory=/boot --removable --no-nvram
    chroot "$ROOTMNT" grub-install --target=i386-pc --boot-directory=/boot "$TARGET" || \
        echo "warning: BIOS GRUB install failed; UEFI boot still works" >&2
else
    chroot "$ROOTMNT" grub-install --target=x86_64-efi --efi-directory=/boot/efi \
        --boot-directory=/boot --bootloader-id=misakaos --no-nvram
fi

# 7. grub.cfg (kernel/initrd stay on the root fs).
VERSION=$(sed -n 's/^VERSION_ID="\(.*\)"$/\1/p' "$ROOTMNT/etc/os-release" 2>/dev/null | head -1)
DESKTOP=0
CMDLINE="root=UUID=$UUID_ROOT rootfstype=ext4 rw console=tty0 console=ttyS0,115200 console=ttyAMA0,115200 panic=10"
if grep -q '^ID=misakaos-desktop' "$ROOTMNT/etc/os-release" 2>/dev/null; then
    DESKTOP=1
    CMDLINE="root=UUID=$UUID_ROOT rootfstype=ext4 rw bootenv=1 lockdown=none kexec_load_disabled=0 console=tty0 console=ttyS0,115200 console=ttyAMA0,115200 panic=10"
fi
CFG="$ROOTMNT/boot/grub/grub.cfg"
if [ "$COEXIST" = 1 ]; then
    # Shared menu on the ESP: every install appends one entry keyed by its root
    # UUID, so 2..n coexisting systems all show up under the one loader.
    MENU="$ROOTMNT/boot/efi/EFI/misakaos/menu.cfg"
    if [ ! -s "$MENU" ]; then
        printf 'set timeout=5\nset default=0\n' > "$MENU"
    fi
    if ! grep -q "misakaos-root:$UUID_ROOT" "$MENU"; then
        {
            echo ""
            echo "# misakaos-root:$UUID_ROOT"
            echo "menuentry \"MisakaOS $VERSION (installed, root $UUID_ROOT)\" {"
            echo "    search --fs-uuid --set=root $UUID_ROOT"
            echo "    linux /boot/vmlinuz-$KVER $CMDLINE"
            echo "    initrd /boot/initramfs-$KVER"
            echo "}"
        } >> "$MENU"
    fi
    # This root's grub.cfg only points the loader at the shared ESP menu.
    {
        echo "if search --fs-uuid --set=esp $UUID_ESP; then"
        echo "    configfile (\$esp)/EFI/misakaos/menu.cfg"
        echo "else"
        echo "    menuentry \"MisakaOS $VERSION (installed)\" {"
        echo "        search --fs-uuid --set=root $UUID_ROOT"
        echo "        linux /boot/vmlinuz-$KVER $CMDLINE"
        echo "        initrd /boot/initramfs-$KVER"
        echo "    }"
        echo "fi"
    } > "$CFG"
    # Add one firmware boot entry for the loader; other systems' entries and
    # boot order remain as they were.
    if command -v efibootmgr >/dev/null 2>&1; then
        ESP_DISK="/dev/$(lsblk -no PKNAME "$ESPDEV" 2>/dev/null | head -1)"
        ESP_PNUM=$(cat "/sys/class/block/$(basename "$ESPDEV")/partition" 2>/dev/null || echo 1)
        efibootmgr -c -d "$ESP_DISK" -p "$ESP_PNUM" -L "MisakaOS" -l '\EFI\misakaos\grubx64.efi' >/dev/null 2>&1 || \
            echo "warning: could not add a UEFI boot entry; select \\EFI\\misakaos\\grubx64.efi in the firmware boot menu" >&2
    else
        echo "warning: efibootmgr not available; select \\EFI\\misakaos\\grubx64.efi in the firmware boot menu" >&2
    fi
else
    cat > "$CFG" <<EOF
set timeout=3
set default=0
menuentry "MisakaOS $VERSION (installed)" {
    linux /boot/vmlinuz-$KVER $CMDLINE
    initrd /boot/initramfs-$KVER
}
EOF
    if [ "$DESKTOP" = 1 ]; then
        cat >> "$CFG" <<EOF
menuentry "MisakaOS $VERSION (installed, standalone)" {
    linux /boot/vmlinuz-$KVER $CMDLINE otci.mode=standalone
    initrd /boot/initramfs-$KVER
}
EOF
    fi
    if [ -f "$ROOTMNT/boot/efi/EFI/OTCI/OTCIBOOT.efi" ]; then
        cat >> "$CFG" <<EOF
menuentry "MisakaOS $VERSION (installed, TCI UEFI QCOW2)" {
    chainloader /boot/efi/EFI/OTCI/OTCIBOOT.efi
}
EOF
    fi
fi

mkdir -p "$ROOTMNT/etc/otci"
echo "installed $VERSION to $ROOTDEV" > "$ROOTMNT/etc/otci/installed"

# 8. Tear down and report.
sync
cleanup
trap - EXIT
echo "installed to $ROOTDEV (root UUID $UUID_ROOT)"
echo "remove the install media and reboot from the disk"
