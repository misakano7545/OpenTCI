#!/bin/sh
# Real upgrader -> k3s activation / rollback inside the server VM.
# /tmp/upg-a.zip and /tmp/upg-b.zip were uploaded by the workflow.
set -eu
tok=$(cat /data/upgrader-auth/client-token)
U=https://127.0.0.1:60180
# first "key":"value" in the response
field() { grep -o "\"$1\":\"[^\"]*\"" | head -1 | cut -d'"' -f4; }

upload_and_upgrade() {
    name=$1 want_ver=$2 probe=$3
    pkg=$(curl -sk -H "token: $tok" -H "X-File-Name: upg-$name.zip" --data-binary "@/tmp/upg-$name.zip" "$U/upgrade/package" | field packagePath)
    echo "pkg($name)=$pkg"
    [ -n "$pkg" ] || return 1
    tid=$(curl -sk -H "token: $tok" -H 'Content-Type: application/json' -d "{\"packagePath\":\"$pkg\"}" "$U/upgrade" | field taskId)
    echo "task($name)=$tid"
    [ -n "$tid" ] || return 1
    i=0
    st=queued
    while [ $i -lt 180 ]; do
        st=$(curl -sk -H "token: $tok" "$U/upgrade/task/$tid" | field status)
        case "$st" in completed|failed) break ;; esac
        sleep 2
        i=$((i + 1))
    done
    echo "task($name) status=$st"
    [ "$st" = "completed" ]
    ver=$(curl -sk -H "token: $tok" "$U/upgrade/status" | field version)
    echo "upgrade($name) current version=$ver"
    [ "$ver" = "$want_ver" ]
    i=0
    while [ $i -lt 60 ]; do
        if k3s kubectl get deployment "$probe" -o name >/dev/null 2>&1; then break; fi
        sleep 2
        i=$((i + 1))
    done
    k3s kubectl get deployment "$probe" -o name
}

echo "== upgrader: k3s activation A"
upload_and_upgrade a 2.6.2 otci-upgrade-probe-a
echo "== upgrader: k3s activation B"
upload_and_upgrade b 2.6.3 otci-upgrade-probe-b
echo "== upgrader: rollback to A"
rb=$(curl -sk -H "token: $tok" -H 'Content-Type: application/json' -d '{}' "$U/upgrade/rollback" | field status)
echo "rollback status=$rb"
[ "$rb" = "completed" ]
ver=$(curl -sk -H "token: $tok" "$U/upgrade/status" | field version)
echo "after rollback version=$ver"
[ "$ver" = "2.6.2" ]
i=0
while [ $i -lt 60 ]; do
    if k3s kubectl get deployment otci-upgrade-probe-a -o name >/dev/null 2>&1; then break; fi
    sleep 2
    i=$((i + 1))
done
k3s kubectl get deployment otci-upgrade-probe-a -o name
echo "UPGRADER-K3S-OK"
