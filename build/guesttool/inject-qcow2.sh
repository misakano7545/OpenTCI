#!/bin/sh
# Inject the Windows guest agent into a Windows qcow2 image (offline).
#
# The guest tool belongs inside the qcow2 guest OS (the Windows image the
# terminal boots), not on the Linux host image. Run this on any Linux machine
# with qemu-nbd + ntfs-3g installed, while the image is not in use:
#
#   inject-qcow2.sh <image.qcow2> <otci-guesttool.exe> [install-windows.ps1]
#   inject-qcow2.sh --device /dev/sdX - <otci-guesttool.exe> [install-windows.ps1]   # already-attached disk
#
# It copies the exe to C:\Program Files\OpenTCI\guesttool, adds a Startup
# folder launcher, and merges HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Run\
# OpenTCIGuestTool with hivexsh (existing Run values are preserved).
set -eu

DEV=""
if [ "${1:-}" = "--device" ]; then
    DEV="${2:-}"
    shift 2
fi
IMG="${1:-}"
EXE="${2:-}"
PS1="${3:-}"
if [ -z "$EXE" ] || [ ! -f "$EXE" ]; then
    echo "usage: $0 [--device /dev/sdX -] <image.qcow2> <otci-guesttool.exe> [install-windows.ps1]" >&2
    exit 2
fi

MNT=/mnt/otci-win
NBD=/dev/nbd0
ATTACHED=0
cleanup() {
    umount "$MNT" 2>/dev/null || true
    if [ "$ATTACHED" = 1 ]; then
        qemu-nbd -d "$NBD" >/dev/null 2>&1 || true
    fi
}
trap cleanup EXIT

if [ -z "$DEV" ]; then
    [ -n "$IMG" ] && [ -f "$IMG" ] || { echo "image not found: $IMG" >&2; exit 2; }
    modprobe nbd max_part=8 2>/dev/null || true
    qemu-nbd --connect="$NBD" --format=qcow2 "$IMG"
    sleep 1
    DEV="$NBD"
    ATTACHED=1
fi

# A Windows image that was hibernated / fast-started mounts dirty: ntfs-3g
# refuses it, so fall back to the kernel ntfs3 driver with force (same
# semantics as ntfsfix -d).
try_mount() {
    mkdir -p "$MNT"
    mount -t ntfs-3g -o remove_hiberfile "$1" "$MNT" 2>/dev/null && return 0
    mount -t ntfs3 -o force "$1" "$MNT" 2>/dev/null && return 0
    return 1
}

WINPART=""
for p in "$DEV" "$DEV"p[0-9]* "$DEV"[0-9]*; do
    [ -b "$p" ] || continue
    if try_mount "$p"; then
        if [ -d "$MNT/Windows/System32" ]; then
            WINPART="$p"
            break
        fi
        umount "$MNT"
    fi
done
[ -n "$WINPART" ] || { echo "no Windows partition found on $DEV" >&2; exit 1; }

DEST="$MNT/Program Files/OpenTCI/guesttool"
mkdir -p "$DEST"
cp "$EXE" "$DEST/otci-guesttool.exe"
if [ -n "$PS1" ] && [ -f "$PS1" ]; then
    cp "$PS1" "$DEST/install-windows.ps1"
fi

# Startup folder launcher: runs at any interactive logon.
SU="$MNT/ProgramData/Microsoft/Windows/Start Menu/Programs/StartUp"
mkdir -p "$SU"
printf '@echo off\r\nstart "" "C:\\Program Files\\OpenTCI\\guesttool\\otci-guesttool.exe" serve\r\n' > "$SU/OpenTCI GuestTool.cmd"

# HKLM Run entry, merged with the existing Run values (hivexsh setval replaces
# every value at the key, so the current list is re-sent converted to the
# setval "type:value" syntax).
HIVE="$MNT/Windows/System32/config/SOFTWARE"
if command -v hivexsh >/dev/null 2>&1; then
    RUNKEY='Microsoft\Windows\CurrentVersion\Run'
    CONV=/tmp/otci-setval.awk
    cat > "$CONV" <<'AWK'
/^"/ {
    if (!match($0, /^"[^"]*"=/)) next
    name = substr($0, 2, RLENGTH - 3)
    rest = substr($0, RLENGTH + 1)
    if (rest ~ /^str\(2\):/) { type = "expandstring"; rest = substr(rest, 8) }
    else if (rest ~ /^str\(1\):/) { type = "string"; rest = substr(rest, 8) }
    else if (rest ~ /^dword:/) { type = "dword" }
    else if (rest ~ /^"/) { type = "string" }
    else next
    if (type != "dword") {
        sub(/^"/, "", rest); sub(/"$/, "", rest)
        gsub(/\\\\/, "\\", rest)
        gsub(/\\"/, "\"", rest)
    }
    print name
    print type ":" rest
}
AWK
    EXISTING=$(printf 'cd %s\nlsval\nquit\n' "$RUNKEY" | hivexsh "$HIVE" 2>/dev/null || true)
    if printf '%s\n' "$EXISTING" | grep -q '^"OpenTCIGuestTool"'; then
        echo "Run key already has OpenTCIGuestTool"
    else
        PAIRS=$(printf '%s\n' "$EXISTING" | awk -f "$CONV")
        N=$(printf '%s\n' "$PAIRS" | grep -c . || true)
        {
            printf 'cd %s\n' "$RUNKEY"
            printf 'setval %s\n' "$((N / 2 + 1))"
            printf '%s\n' "$PAIRS"
            printf 'OpenTCIGuestTool\nstring:"C:\\Program Files\\OpenTCI\\guesttool\\otci-guesttool.exe" serve\n'
            printf 'commit\nquit\n'
        } | hivexsh -w "$HIVE"
        echo "Run key merged"
    fi
else
    echo "hivexsh not found (apk add hivex): Run key skipped, Startup launcher installed" >&2
fi

sync
echo "INJECTED $EXE -> $WINPART:C:\\Program Files\\OpenTCI\\guesttool"
