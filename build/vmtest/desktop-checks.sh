#!/bin/sh
# Checks executed inside the desktop VM by the QEMU/OVMF test workflow.
# The last step kexecs into a tiny initramfs; KEXEC-OK appears in the serial log.
set -eu
echo "== os"; cat /etc/os-release
echo "== desktop mode"
otci-guesttool mode
otci-guesttool mode | grep -q '"mode": "standalone"'
otci-guesttool mode | grep -q '"signal": "127.0.0.1:12377"'
# Selecting linked persists the mode; without console URL it stays standalone.
OTCI_GT_CONFIG_DIR=/tmp/modecheck otci-guesttool mode linked
grep -qx linked /tmp/modecheck/mode
OTCI_GT_CONFIG_DIR=/tmp/modecheck OTCI_GT_CONSOLE_URL=http://127.0.0.1:33633 otci-guesttool mode | grep -q '"mode": "linked"'
echo "== dual OS slots"
otci-guesttool slot
otci-guesttool slot os2 | grep -q '"active": "os2"'
otci-guesttool slot os1 | grep -q '"active": "os1"'
echo "== efivarfs write/read"
mount | grep efivarfs || true
ls /sys/firmware/efi/efivars | head -5
# Write an existing OVMF variable (BootOrder, attrs NV|BS|RT) and read it back.
VDIR=/sys/firmware/efi/efivars
VGUID=8be4df61-93ca-11d2-aa0d-00e098032b8c
otci-guesttool efivar set BootOrder 42
od -An -tx1 "$VDIR/BootOrder-$VGUID"
otci-guesttool efivar get BootOrder || true
ls "$VDIR/BootOrder-$VGUID" >/dev/null
echo "== offline standalone guesttool (console unreachable)"
rm -rf /tmp/offline-gt
OTCI_GT_DATA_DIR=/tmp/offline-gt OTCI_GT_MODE=standalone OTCI_GT_CONSOLE_URL=http://127.0.0.1:9 \
  OTCI_GT_HTTP_ADDR=127.0.0.1:39611 OTCI_GT_SIGNAL_ADDR=127.0.0.1:12391 \
  OTCI_GT_ABILITY_ADDR=127.0.0.1:39612 OTCI_GT_LOCALWS_ADDR=127.0.0.1:12392 \
  OTCI_GT_FILE_ADDR=127.0.0.1:12393 otci-guesttool serve >/tmp/offline-gt.log 2>&1 &
GT=$!
i=0
while [ $i -lt 30 ]; do
    if curl -sf http://127.0.0.1:39611/health >/dev/null 2>&1; then break; fi
    sleep 0.5
    i=$((i + 1))
done
curl -sf http://127.0.0.1:39611/api/v1/device | grep -q '"mode":"standalone"'
curl -sf http://127.0.0.1:39611/api/v1/platform | grep -q '"platform":"opentci"'
echo "== built-in web UI"
curl -sf http://127.0.0.1:39611/ | grep -q 'OpenTCI GuestTool'
curl -sf -X POST http://127.0.0.1:39611/rpc -d '{"method":"method.image.list"}' | grep -q '"code":0'
curl -sf -X POST http://127.0.0.1:39611/rpc -d '{"method":"method.deviceCode.edit","params":{"deviceCode":"0042"}}' | grep -q '0042'
echo "GUESTWEB-OK"
echo "== GUI installer page (live medium)"
curl -sf http://127.0.0.1:39601/install | grep -q '安装云桌面系统'
curl -sf http://127.0.0.1:39601/install | grep -q '制作系统镜像'
curl -sf "http://127.0.0.1:39601/install?view=disks" | grep -q '/dev/sda'
curl -sf "http://127.0.0.1:39601/install?view=image" | grep -q '制作系统镜像'
curl -sf "http://127.0.0.1:39601/install?confirm=sda" | grep -q '确认安装'
test "$(curl -s -o /dev/null -w '%{http_code}' 'http://127.0.0.1:39601/install/op?op=start&disk=notadisk')" = 400
echo "INSTALL-WEB-OK"
kill $GT 2>/dev/null || true
wait $GT 2>/dev/null || true
echo "OFFLINE-LOCAL-OK"
echo "== new firmware var -> diskvar fallback"
if otci-guesttool efivar set OtciProbe 1 2>/dev/null; then
    echo "OVMF accepted a brand new variable"
else
    echo "OVMF rejected new var (expected EINVAL); writing to diskvar block"
    dd if=/dev/zero of=/tmp/diskvar.img bs=1024 count=600 2>/dev/null
    OTCI_GT_DISKVAR_DEV=/tmp/diskvar.img otci-guesttool efivar set OtciProbe 1
    OTCI_GT_DISKVAR_DEV=/tmp/diskvar.img otci-guesttool efivar get OtciProbe | grep -q '"value": "1"'
    echo "DISKVAR-FALLBACK-OK"
fi
echo "== multicast IGMP selftest"
otci-guesttool selftest multicast --group 239.10.10.10 --port 47777
echo "== kexec switch"
rm -rf /tmp/kx && mkdir -p /tmp/kx/bin /tmp/kx/lib
cp /bin/busybox /tmp/kx/bin/busybox
cp -L /lib/ld-musl-x86_64.so.1 /tmp/kx/lib/
cat > /tmp/kx/init <<'EOF'
#!/bin/busybox sh
echo KEXEC-OK
/bin/busybox poweroff -f
EOF
chmod +x /tmp/kx/init
(cd /tmp/kx && find . | cpio -o -H newc 2>/dev/null | gzip -9) > /tmp/kexec-initramfs.gz
kb=$(ls /boot/vmlinuz* | head -1)
echo "kernel: $kb"
echo "lockdown: $(cat /sys/kernel/security/lockdown 2>&1)"
echo "kexec_load_disabled: $(cat /proc/sys/kernel/kexec_load_disabled 2>&1)"
kexec -l "$kb" --initrd=/tmp/kexec-initramfs.gz --append="console=ttyS0 rdinit=/init panic=-1"
echo "KEXEC-LOADED"
kexec -e
