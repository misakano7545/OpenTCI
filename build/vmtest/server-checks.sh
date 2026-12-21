#!/bin/sh
# Checks executed inside the server VM by the QEMU/OVMF test workflow.
set -eu
echo "== os"; cat /etc/os-release
echo "== console"; curl -sf http://127.0.0.1:33633/check-server-started; echo
echo "== install gui"
curl -sf http://127.0.0.1:33633/ | grep -q '安装程序' && echo INSTALL-GUI-OK
curl -sf http://127.0.0.1:33633/install/api/disks | grep -q logicalName && echo INSTALL-DISKS-OK
echo "== efivarfs"; ls /sys/firmware/efi/efivars | head -3
echo "== k3s version"; k3s --version
echo "== tci image management"
otci-tci create /data/tci/vmtest.qcow2 1
otci-tci diff /data/tci/vmtest.qcow2
ls -l /data/tci/vmtest.qcow2 /data/tci/vmtest.diff.qcow2
echo "== tci multi-level diff chain"
otci-tci diff /data/tci/vmtest.diff.qcow2
ls -l /data/tci/vmtest.diff.diff.qcow2
qemu-img info /data/tci/vmtest.diff.diff.qcow2 | grep -q 'backing file: /data/tci/vmtest.diff.qcow2'
otci-tci attach /data/tci/vmtest.diff.diff.qcow2 >/dev/null
test -b /dev/mapper/swsd_nvme
otci-tci detach >/dev/null
otci-tci restore /data/tci/vmtest.diff.diff.qcow2 | grep -q '"removed":true'
test ! -e /data/tci/vmtest.diff.diff.qcow2 && test -e /data/tci/vmtest.diff.qcow2
echo TCI-CHAIN-OK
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
echo "== multi-iface DHCP broadcast (netns client over veth)"
tok=$(curl -s -X POST http://127.0.0.1:33633/login -H 'Content-Type: application/json' -d '{"name":"admin","password":"admin"}' | sed -n 's/.*"token":"\([^"]*\)".*/\1/p')
ip netns add dhcpc
ip link add veth-h type veth peer name veth-c
ip link set veth-c netns dhcpc
ip addr add 10.99.0.1/24 dev veth-h
ip link set veth-h up
ip netns exec dhcpc ip link set lo up
ip netns exec dhcpc ip link set veth-c up
curl -sf -X POST http://127.0.0.1:33633/api/dhcp/start -H "token: $tok" -H 'Content-Type: application/json' -d '{"ipRange":["10.99.0.10","10.99.0.20"],"gateway":"10.99.0.1","localIp":"10.99.0.1","subnetMask":"255.255.255.0","listen":"0.0.0.0:67","firstDns":"223.5.5.5"}'
echo
cat > /tmp/udhcpc.sh <<'EOF'
#!/bin/sh
case "$1" in
  bound|renew) ip addr replace "$ip/$mask" dev "$interface"; echo "$ip" > /tmp/dhcp-lease ;;
esac
EOF
chmod +x /tmp/udhcpc.sh
rm -f /tmp/dhcp-lease
ip netns exec dhcpc udhcpc -i veth-c -n -q -t 5 -T 2 -s /tmp/udhcpc.sh
lease=$(cat /tmp/dhcp-lease)
echo "lease=$lease"
[ "$lease" = "10.99.0.10" ]
curl -sf -X POST http://127.0.0.1:33633/api/dhcp/end -H "token: $tok" -H 'Content-Type: application/json' -d '{}' >/dev/null || true
ip netns del dhcpc || true
ip link del veth-h 2>/dev/null || true
echo "DHCP-MULTINIC-OK"
echo "SERVER-CHECKS-OK"
