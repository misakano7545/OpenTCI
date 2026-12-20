#!/bin/sh
# Status summary for headless deployments (visible on the serial console).
exec >/dev/ttyS0 2>&1
echo "[otci] links: $(ip -o link 2>&1 | awk '{print $2}' | tr '\n' ' ')"
echo "[otci] ipv4: $(ip -o -4 addr 2>&1 | awk '{print $2"="$4}' | tr '\n' ' ')"
echo "[otci] sshd: $(rc-service sshd status 2>&1 | tr '\n' ' ')"
echo "[otci] authorized_keys: $(ls -l /root/.ssh/authorized_keys 2>&1)"
echo "[otci] listening: $(netstat -ltn 2>/dev/null | awk 'NR>2{print $4}' | tr '\n' ' ')"
