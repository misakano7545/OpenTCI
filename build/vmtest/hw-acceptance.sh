#!/bin/sh
# Physical-machine acceptance probe for OpenTCI. Run on the target hardware
# from the live ISO (or the installed system, as root). It is read-only apart
# from a temporary /tmp file for the QCOW2 chain test.
#   sh hw-acceptance.sh
# Prints HW-OK / HW-FAIL / HW-NIC lines and finishes with HW-ACCEPTANCE-OK.
set -u
fail=0
ok() { printf 'HW-OK   %s\n' "$*"; }
bad() { printf 'HW-FAIL %s\n' "$*"; fail=1; }
have() { command -v "$1" >/dev/null 2>&1 && ok "bin $1" || bad "bin $1 missing"; }

echo "== firmware"
if [ -d /sys/firmware/efi ]; then
    ok "UEFI firmware"
    mkdir -p /sys/firmware/efi/efivars
    if mountpoint -q /sys/firmware/efi/efivars 2>/dev/null || mount -t efivarfs efivarfs /sys/firmware/efi/efivars 2>/dev/null; then
        ok "efivarfs mounted"
    else
        echo "HW-INFO efivarfs unavailable (diskvar fallback)"
    fi
else
    echo "HW-INFO legacy BIOS boot"
fi

echo "== kernel"
if grep -q 'kexec_load_disabled=0' /proc/cmdline; then
    ok "cmdline allows kexec"
else
    echo "HW-INFO kexec_load_disabled=$(cat /proc/sys/kernel/kexec_load_disabled 2>/dev/null || echo '?')"
fi
if modprobe nbd max_part=8 2>/dev/null && [ -e /sys/block/nbd0 ]; then
    ok "nbd module"
else
    bad "nbd module missing"
fi

echo "== TCI tools"
for b in qemu-img qemu-nbd dmsetup kexec otci-guesttool; do have "$b"; done
[ -x /usr/local/bin/otci-tci ] && ok "bin otci-tci" || bad "bin otci-tci missing"
if [ -e /usr/bin/qemu-system-x86_64 ] || [ -e /usr/sbin/qemu-system-x86_64 ]; then
    bad "terminal ships qemu-system-x86_64 (must not, ADR-0001)"
else
    ok "no hypervisor binary"
fi

echo "== block devices"
lsblk -o NAME,SIZE,TYPE,MODEL 2>/dev/null || cat /proc/partitions

echo "== NICs"
for n in /sys/class/net/*; do
    i=$(basename "$n")
    [ "$i" = lo ] && continue
    printf 'HW-NIC %s mac=%s oper=%s speed=%s\n' "$i" \
        "$(cat "$n/address" 2>/dev/null)" "$(cat "$n/operstate" 2>/dev/null)" "$(cat "$n/speed" 2>/dev/null || echo '?')"
done

echo "== TCI disk path (qemu-img + multi-level diff chain)"
if command -v qemu-img >/dev/null 2>&1 && [ -x /usr/local/bin/otci-tci ]; then
    w=$(mktemp -d /tmp/otci-hw-XXXXXX)
    if qemu-img create -f qcow2 "$w/base.qcow2" 64M >/dev/null 2>&1; then
        ok "qemu-img create base"
        if otci-tci diff "$w/base.qcow2" >/dev/null 2>&1 && [ -e "$w/base.diff.qcow2" ]; then
            ok "diff overlay created"
        else
            bad "diff overlay"
        fi
        if otci-tci diff "$w/base.diff.qcow2" >/dev/null 2>&1 && [ -e "$w/base.diff.diff.qcow2" ]; then
            ok "multi-level diff chain"
        else
            bad "multi-level diff chain"
        fi
    else
        bad "qemu-img create base"
    fi
    rm -rf "$w"
fi

echo "== result"
if [ "$fail" -eq 0 ]; then
    echo HW-ACCEPTANCE-OK
else
    echo HW-ACCEPTANCE-FAILED
    exit 1
fi
