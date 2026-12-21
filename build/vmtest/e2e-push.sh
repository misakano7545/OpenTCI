#!/bin/sh
# Runs inside the desktop VM: switch GuestTool to linked mode against the
# console on the runner (10.0.2.2:13363) and make the console push an image.
set -eu
: "${CONSOLE:?}" "${NAME:?}" "${SHA:?}" "${MAC:?}"
echo "== e2e: linked guesttool -> $CONSOLE"
rc-service otci-guesttool stop 2>/dev/null || true
pkill -f 'otci-guesttool serve' 2>/dev/null || true
sleep 1
OTCI_GT_CONSOLE_URL="$CONSOLE" OTCI_GT_MODE=linked \
OTCI_GT_DATA_DIR=/var/lib/otci-guesttool OTCI_GT_DISK_DIR=/mnt/disk \
OTCI_GT_CONFIG_DIR=/mnt/disk/config OTCI_GT_COW_DIR=/cow \
OTCI_GT_SIGNAL_ADDR=0.0.0.0:12377 OTCI_GT_HTTP_ADDR=127.0.0.1:39601 \
OTCI_GT_ABILITY_ADDR=127.0.0.1:39602 OTCI_GT_LOCALWS_ADDR=127.0.0.1:12376 \
OTCI_GT_FILE_ADDR=0.0.0.0:12378 \
nohup /usr/local/bin/otci-guesttool serve >/tmp/gt-e2e.log 2>&1 &
i=0
while [ $i -lt 20 ]; do
    if curl -sf http://127.0.0.1:39601/health >/dev/null 2>&1; then break; fi
    sleep 0.5; i=$((i + 1))
done
curl -sf http://127.0.0.1:39601/api/v1/platform | grep -q '"mode":"linked"'

# Wait for the console inside the server VM (reachable through the runner).
i=0
while [ $i -lt 90 ]; do
    if curl -sf "$CONSOLE/check-server-started" >/dev/null 2>&1; then break; fi
    sleep 1; i=$((i + 1))
done
curl -sf "$CONSOLE/check-server-started" >/dev/null

# Register the terminal with an address the console (inside its own VM) dials
# through the runner: 10.0.2.2:12377 reaches this VM via the QEMU hostfwd.
curl -sf -X POST "$CONSOLE/device/register" -H 'Content-Type: application/json' \
    -d "{\"mac\":\"$MAC\",\"ip\":\"10.0.2.2\",\"name\":\"e2e-term\",\"online\":true}" >/dev/null
tok=$(curl -sf -X POST "$CONSOLE/login" -H 'Content-Type: application/json' \
    -d '{"name":"admin","password":"admin"}' | sed -n 's/.*"token":"\([^"]*\)".*/\1/p')
[ -n "$tok" ] || { echo "login failed"; exit 1; }
plan=$(curl -sf -X POST "$CONSOLE/api/image/task/distribute/plan" -H "token: $tok" -H 'Content-Type: application/json' \
    -d "{\"imgGId\":\"g1\",\"imageName\":\"$NAME\",\"deviceIps\":[\"10.0.2.2\"]}" | sed -n 's/.*"planId":"\([^"]*\)".*/\1/p')
[ -n "$plan" ] || { echo "plan failed"; exit 1; }
task=$(curl -sf -X POST "$CONSOLE/api/image/task/distribute/start" -H "token: $tok" -H 'Content-Type: application/json' \
    -d "{\"planId\":\"$plan\",\"devices\":[\"$MAC\"]}" | sed -n 's/.*"taskId":"\([^"]*\)".*/\1/p')
[ -n "$task" ] || { echo "start failed"; exit 1; }
echo "e2e task=$task"
st=""
i=0
while [ $i -lt 120 ]; do
    body=$(curl -sf "$CONSOLE/api/image/task?id=$task" -H "token: $tok" || true)
    st=$(printf '%s' "$body" | sed -n 's/.*"status":"\([a-z]*\)".*/\1/p' | head -1)
    [ "$st" = "completed" ] || [ "$st" = "failed" ] && break
    sleep 1; i=$((i + 1))
done
echo "console task status=$st"
if [ "$st" != "completed" ]; then
    echo "$body"
    tail -20 /tmp/gt-e2e.log
    exit 1
fi
i=0
while [ $i -lt 60 ]; do
    [ -f "/mnt/disk/$NAME" ] && break
    sleep 1; i=$((i + 1))
done
got=$(sha256sum "/mnt/disk/$NAME" | cut -d' ' -f1)
[ "$got" = "$SHA" ] || { echo "sha mismatch: $got vs $SHA"; tail -20 /tmp/gt-e2e.log; exit 1; }
grep -q "\"imageAliasName\": \"$NAME\"" /var/lib/otci-guesttool/state/current-image.json
grep -q '"BootGuestOS": "1"' /var/lib/otci-guesttool/state/efivars.json
echo "CROSS-VM-PUSH-OK name=$NAME size=$(wc -c < "/mnt/disk/$NAME")"
