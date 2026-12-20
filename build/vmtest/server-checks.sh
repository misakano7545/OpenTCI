#!/bin/sh
# Checks executed inside the server VM by the QEMU/OVMF test workflow.
set -eu
echo "== os"; cat /etc/os-release
echo "== console"; curl -sf http://127.0.0.1:33633/check-server-started; echo
echo "== efivarfs"; ls /sys/firmware/efi/efivars | head -3
echo "== k3s version"; k3s --version
echo "== tci image management"
otci-tci create /data/tci/vmtest.qcow2 1
otci-tci diff /data/tci/vmtest.qcow2
ls -l /data/tci/vmtest.qcow2 /data/tci/vmtest.diff.qcow2
echo "== k3s start"
rc-service k3s start || true
i=0
while [ $i -lt 150 ]; do
    if k3s kubectl get nodes >/dev/null 2>&1; then break; fi
    sleep 2
    i=$((i + 1))
done
k3s kubectl get nodes
echo "== k3s image import"
d=/tmp/selftest-img
rm -rf "$d"; mkdir -p "$d/layer"
echo hello > "$d/layer/hello.txt"
tar -C "$d/layer" -cf "$d/layer.tar" .
layer_sha=$(sha256sum "$d/layer.tar" | cut -d' ' -f1)
printf '{"architecture":"amd64","os":"linux","rootfs":{"type":"layers","diff_ids":["sha256:%s"]},"config":{}}' "$layer_sha" > "$d/config.json"
cfg_sha=$(sha256sum "$d/config.json" | cut -d' ' -f1)
mv "$d/layer.tar" "$d/$layer_sha.tar"
mv "$d/config.json" "$d/$cfg_sha.json"
printf '[{"Config":"%s.json","RepoTags":["otci/selftest:1"],"Layers":["%s.tar"]}]' "$cfg_sha" "$layer_sha" > "$d/manifest.json"
tar -C "$d" -cf /tmp/selftest-image.tar manifest.json "$cfg_sha.json" "$layer_sha.tar"
k3s ctr images import /tmp/selftest-image.tar
k3s ctr images ls | grep -q otci/selftest
echo "== k3s restart"
rc-service k3s restart || true
i=0
while [ $i -lt 150 ]; do
    if k3s kubectl get nodes >/dev/null 2>&1; then break; fi
    sleep 2
    i=$((i + 1))
done
k3s kubectl get nodes
echo "SERVER-CHECKS-OK"
