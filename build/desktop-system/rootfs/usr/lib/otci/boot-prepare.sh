#!/bin/sh
# Prepare runtime directories and resolve the boot mode for the OpenTCI desktop.
set -eu

mkdir -p /mnt/disk/config /mnt/disk/log /mnt/disk/download /mnt/disk/hook \
         /mnt/disk/diff_backup /mnt/disk/log/file_bitmap /mnt/disk/custom_image \
         /mnt/imgimport /mnt/imgexport /mnt/nbd /mnt/user /mnt/pagefile \
         /cow /run/otci /var/lib/otci-guesttool

mkdir -p /sys/firmware/efi/efivars
mount -t efivarfs efivarfs /sys/firmware/efi/efivars 2>/dev/null || true

bootenv="$(sed -n 's/.*[[:space:]]bootenv=\([0-9][0-9]*\).*/\1/p' /proc/cmdline | head -1)"
[ -n "$bootenv" ] || bootenv="1"

pending=""
if [ -f /cow/.tci_pending_reset ]; then
    pending="--pending-reset"
fi

# Resolve through the same table used by the Go agent and boot scripts.
# EFI flags (BootGuestOSStatus / BootGuestOS / BootHostForceOnce / CtrlF5Status)
# come from the variable store; without them --Fix / --UpdateOS never trigger.
efi_flag() {
    /usr/local/bin/otci-guesttool efivar get "$1" 2>/dev/null | sed -n 's/.*"value"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -1
}
if [ -x /usr/local/bin/otci-guesttool ]; then
    # shellcheck disable=SC2086
    /usr/local/bin/otci-guesttool bootmode --bootenv "$bootenv" \
        --guest-status "$(efi_flag BootGuestOSStatus)" \
        --boot-guestos "$(efi_flag BootGuestOS)" \
        --force-once "$(efi_flag BootHostForceOnce)" \
        --ctrl-f5 "$(efi_flag CtrlF5Status)" \
        $pending > /run/otci/boot-decision.json 2>/dev/null || true
fi
if [ ! -s /run/otci/boot-decision.json ]; then
    printf '{"bootenv":"%s","mode":"normal","action":"--Run","target":"hostos","reason":"fallback"}\n' "$bootenv" > /run/otci/boot-decision.json
fi

# Desktop operating mode (linked with console server / standalone). GuestTool
# resolves cmdline otci.mode=, config files and console URL in one place.
dmode="$(/usr/local/bin/otci-guesttool mode 2>/dev/null | sed -n 's/.*"mode": "\([a-z]*\)".*/\1/p' | head -1)"
[ -n "$dmode" ] || dmode=standalone
printf '%s\n' "$dmode" > /run/otci/mode

# Publish a simple boot-mode marker for init scripts and operators.
mode="$(sed -n 's/.*"mode"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' /run/otci/boot-decision.json | head -1)"
printf '%s\n' "${mode:-normal}" > /run/otci/boot-mode
printf '%s\n' "$bootenv" > /run/otci/bootenv
action="$(sed -n 's/.*"action"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' /run/otci/boot-decision.json | head -1)"

# One-shot boot hook kept on the data disk (original start_tc.sh runs $HOOKDIR/hook.sh).
if [ -f /mnt/disk/hook/hook.sh ]; then
    sh /mnt/disk/hook/hook.sh >> /run/otci/hook.log 2>&1 || true
fi

# --Fix: the guest OS was running when the host stopped. Repair the qcow2 images
# with qemu-img check -r all (original MetaOSUI_run.sh --Fix / FirstStage) and
# clear BootGuestOSStatus so the next boot is normal again.
if [ "${action:-}" = "--Fix" ]; then
    {
        for img in /mnt/disk/*.qcow2; do
            [ -f "$img" ] || continue
            qemu-img check -r all "$img" 2>&1 || true
        done
        /usr/local/bin/otci-guesttool efivar set BootGuestOSStatus 0 >/dev/null 2>&1 || true
    } > /run/otci/fix.log 2>&1
fi

# --UpdateOS: apply a staged rootfs update tarball from the data disk (local OTA).
if [ "${action:-}" = "--UpdateOS" ] && [ -x /usr/lib/otci/ota-apply.sh ]; then
    /usr/lib/otci/ota-apply.sh > /run/otci/ota.log 2>&1 || true
fi

# Apply a pending restore: drop delta files and clear the request flag.
if [ -f /cow/.tci_pending_reset ]; then
    find /mnt/disk -maxdepth 1 -type f \( -name '*.diff' -o -name '*.diff.qcow2' -o -name '*.delta' -o -name 'diff_*' \) -delete 2>/dev/null || true
    rm -f /cow/.tci_pending_reset
fi

# TCI virtual disk: map the first QCOW2 guest image to /dev/mapper/swsd_nvme.
# A failure is reported and keeps the host OS available instead of silently booting nothing.
modprobe nbd max_part=8 2>/dev/null || true
if [ -x /usr/local/bin/otci-tci ]; then
    # Image choice: current-image.json (download/import/select) > active OS slot > first *.qcow2.
    slot_img=""
    cimg="$(sed -n 's/.*"imageAliasName": "\([^"]*\)".*/\1/p' /var/lib/otci-guesttool/state/current-image.json 2>/dev/null | head -1)"
    if [ -n "${cimg:-}" ] && [ -f "/mnt/disk/$cimg" ]; then
        slot_img="/mnt/disk/$cimg"
    fi
    if [ -z "$slot_img" ]; then
        aslot="$(/usr/local/bin/otci-guesttool slot 2>/dev/null | sed -n 's/.*"active": "\([a-z0-9]*\)".*/\1/p' | head -1)"
        if [ -n "${aslot:-}" ] && [ -f "/mnt/disk/$aslot.qcow2" ]; then
            slot_img="/mnt/disk/$aslot.qcow2"
        fi
    fi
    for img in ${slot_img:-/mnt/disk/*.qcow2}; do
        [ -f "$img" ] || continue
        # In the glob fallback skip overlays; a named top layer may be a .diff.qcow2.
        if [ -z "$slot_img" ]; then
            case "$img" in *.diff.qcow2) continue ;; esac
        fi
        if /usr/local/bin/otci-tci attach "$img" > /run/otci/tci-disk.json 2>&1; then
            if [ "${mode:-normal}" = "guestos" ] || [ "$dmode" = "standalone" ]; then
                /usr/local/bin/otci-tci boot "$img" >> /run/otci/tci-disk.json 2>&1 \
                    || echo "guest boot failed, staying in host OS" >> /run/otci/tci-disk.json
            fi
        else
            echo "attach failed: $(cat /run/otci/tci-disk.json 2>/dev/null)" >&2
        fi
        break
    done
fi

# Network diagnostic server on 4632 (original start_tc.sh runs iperf3 -s -p 4632).
if command -v iperf3 >/dev/null 2>&1; then
    iperf3 -s -p 4632 -D >/dev/null 2>&1 || true
fi

# Device name stored on the data disk, when present.
if [ -s /mnt/disk/config/device-name ]; then
    hostname "$(cat /mnt/disk/config/device-name)" 2>/dev/null || true
fi

# Hostname default for the live desktop environment.
[ -f /etc/hostname ] || printf 'misakaos-desktop\n' > /etc/hostname
