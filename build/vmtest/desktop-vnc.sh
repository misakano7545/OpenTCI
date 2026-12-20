#!/bin/sh
# Start a GUI session (Xorg + openbox + xterm) and x11vnc inside the desktop
# VM so the host can grab a real framebuffer over RFB.
set -u
echo "== start Xorg + x11vnc"
Xorg :0 vt7 -nolisten tcp -ac >/tmp/xorg.log 2>&1 &
sleep 4
export DISPLAY=:0
openbox >/tmp/openbox.log 2>&1 &
xterm -geometry 100x28+30+30 -e 'echo MISAKAOS-GUI-READY; sleep 600' >/tmp/xterm.log 2>&1 &
x11vnc -display :0 -rfbport 5900 -nopw -forever -shared -bg -o /tmp/x11vnc.log >/tmp/x11vnc.out 2>&1 || true
listen5900() { netstat -ltn 2>/dev/null | grep -q ':5900 ' || ss -ltn 2>/dev/null | grep -q ':5900 '; }
i=0
while [ $i -lt 20 ]; do
    if listen5900; then break; fi
    sleep 1
    i=$((i + 1))
done
if ! listen5900; then
    echo "--- xorg.log"; cat /tmp/xorg.log 2>/dev/null || true
    echo "--- x11vnc.log"; cat /tmp/x11vnc.log 2>/dev/null || true
    echo "--- x11vnc.out"; cat /tmp/x11vnc.out 2>/dev/null || true
    exit 1
fi
echo "VNC-READY"
