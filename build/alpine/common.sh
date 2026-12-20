#!/bin/sh
# Shared helpers for building OpenTCI Alpine-based system images.
# Runs inside an Alpine container as root (see .github/workflows).
set -eu

ALPINE_MIRROR="${ALPINE_MIRROR:-https://dl-cdn.alpinelinux.org/alpine}"
ALPINE_FLAVOR="${ALPINE_FLAVOR:-latest-stable}"
BUILD_CACHE="${BUILD_CACHE:-/work/.cache/alpine}"

log() { printf '\033[1;34m[otci-build]\033[0m %s\n' "$*" >&2; }
die() { printf '\033[1;31m[otci-build]\033[0m %s\n' "$*" >&2; exit 1; }

ensure_build_tools() {
    if command -v apk >/dev/null 2>&1; then
        apk add --no-cache bash curl ca-certificates tar xz grub grub-efi xorriso mtools dosfstools cpio gzip coreutils >/dev/null
    elif command -v apt-get >/dev/null 2>&1; then
        DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends bash curl ca-certificates tar xz-utils grub-pc-bin grub-efi-amd64-bin xorriso mtools dosfstools cpio gzip coreutils >/dev/null
    else
        die "needs Alpine (apk) or Debian/Ubuntu (apt-get) build host, running as root"
    fi
}

fetch_minirootfs() {
    mkdir -p "$BUILD_CACHE"
    base="$ALPINE_MIRROR/$ALPINE_FLAVOR/releases/x86_64"
    file=$(curl -fsSL "$base/" | grep -o 'alpine-minirootfs-[0-9.]*-x86_64\.tar\.gz' | sort -Vu | tail -1)
    [ -n "$file" ] || die "cannot discover Alpine minirootfs at $base"
    archive="$BUILD_CACHE/$file"
    if [ ! -f "$archive" ]; then
        log "downloading $file"
        curl -fsSL -o "$archive.part" "$base/$file"
        mv "$archive.part" "$archive"
    fi
    printf '%s\n' "$archive"
}

alpine_version_from_file() {
    basename "$1" | sed -E 's/^alpine-minirootfs-([0-9]+\.[0-9]+)\..*/\1/'
}

prepare_rootfs() {
    rootfs="$1"
    minirootfs="$2"
    repo_version="$3"
    rm -rf "$rootfs"
    mkdir -p "$rootfs"
    tar -xzf "$minirootfs" -C "$rootfs"
    cat > "$rootfs/etc/apk/repositories" <<EOF
$ALPINE_MIRROR/v$repo_version/main
$ALPINE_MIRROR/v$repo_version/community
EOF
    cp /etc/resolv.conf "$rootfs/etc/resolv.conf" 2>/dev/null || true
    mkdir -p "$rootfs/dev" "$rootfs/proc" "$rootfs/sys"
    # Bind mounts are needed so apk triggers work inside the chroot.
    mount --bind /dev "$rootfs/dev" 2>/dev/null || true
    mount -t proc proc "$rootfs/proc" 2>/dev/null || true
    mount -t sysfs sys "$rootfs/sys" 2>/dev/null || true
}

rootfs_apk_add() {
    rootfs="$1"
    shift
    required=""
    optional=""
    for pkg in "$@"; do
        case "$pkg" in
            *\?*) optional="$optional ${pkg%\?}" ;;
            *) required="$required $pkg" ;;
        esac
    done
    log "installing required packages:$required"
    chroot "$rootfs" /sbin/apk add --no-cache $required >/dev/null
    for pkg in $optional; do
        log "installing optional package: $pkg"
        if ! chroot "$rootfs" /sbin/apk add --no-cache "$pkg" >/dev/null 2>&1; then
            log "optional package unavailable, skipping: $pkg"
        fi
    done
}

cleanup_rootfs_mounts() {
    rootfs="$1"
    umount "$rootfs/dev" 2>/dev/null || true
    umount "$rootfs/proc" 2>/dev/null || true
    umount "$rootfs/sys" 2>/dev/null || true
}

enable_service() {
    rootfs="$1"
    service="$2"
    runlevel="${3:-default}"
    mkdir -p "$rootfs/etc/runlevels/$runlevel"
    if [ ! -f "$rootfs/etc/init.d/$service" ]; then
        die "init script missing: /etc/init.d/$service"
    fi
    chmod +x "$rootfs/etc/init.d/$service"
    ln -sf "/etc/init.d/$service" "$rootfs/etc/runlevels/$runlevel/$service"
}

pack_rootfs_tarball() {
    rootfs="$1"
    out="$2"
    mkdir -p "$(dirname "$out")"
    tar --exclude=./proc --exclude=./sys --exclude=./dev -czf "$out" -C "$rootfs" .
    log "rootfs tarball: $out"
}

pack_initramfs() {
    rootfs="$1"
    out="$2"
    mkdir -p "$(dirname "$out")"
    (cd "$rootfs" && find . -print0 | cpio --null -o -H newc 2>/dev/null | gzip -9) > "$out"
    log "initramfs: $out ($(du -h "$out" | cut -f1))"
}

build_grub_iso() {
    iso_dir="$1"
    iso_out="$2"
    title="$3"
    cmdline="$4"
    extra_entries="${5:-}"
    kernel="$iso_dir/boot/vmlinuz"
    initrd="$iso_dir/boot/initrd.gz"
    [ -f "$kernel" ] || die "kernel missing: $kernel"
    [ -f "$initrd" ] || die "initrd missing: $initrd"
    mkdir -p "$iso_dir/boot/grub"
    cat > "$iso_dir/boot/grub/grub.cfg" <<EOF
set timeout=3
set default=0
menuentry "$title" {
    linux /boot/vmlinuz $cmdline
    initrd /boot/initrd.gz
}
EOF
    if [ -n "$extra_entries" ]; then
        printf '%s\n' "$extra_entries" >> "$iso_dir/boot/grub/grub.cfg"
    fi
    if [ -f "$iso_dir/EFI/OTCI/OTCIBOOT.efi" ]; then
        cat >> "$iso_dir/boot/grub/grub.cfg" <<EOF
menuentry "$title (TCI UEFI QCOW2)" {
    chainloader /EFI/OTCI/OTCIBOOT.efi
}
EOF
    fi
    mkdir -p "$(dirname "$iso_out")"
    grub-mkrescue -o "$iso_out" "$iso_dir" >/dev/null 2>&1 || die "grub-mkrescue failed"
    (cd "$(dirname "$iso_out")" && sha256sum "$(basename "$iso_out")" > "$(basename "$iso_out").sha256")
    log "ISO built: $iso_out ($(du -h "$iso_out" | cut -f1))"
}

install_binaries() {
    rootfs="$1"
    bindir="$2"
    shift 2
    mkdir -p "$rootfs/usr/local/bin"
    for bin in "$@"; do
        [ -f "$bindir/$bin" ] || die "binary missing: $bindir/$bin"
        install -m 0755 "$bindir/$bin" "$rootfs/usr/local/bin/$bin"
    done
}
