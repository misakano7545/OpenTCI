#!/bin/sh
# Start a GUI session (Xorg + openbox + xterm) and x11vnc inside the desktop
# VM so the host can grab a real framebuffer over RFB.
set -u
echo "== start Xorg + x11vnc"
cat > /tmp/xorg-dummy.conf <<'EOF'
Section "Device"
    Identifier "dummy"
    Driver "dummy"
    VideoRam 256000
EndSection
Section "Monitor"
    Identifier "monitor"
    HorizSync 1-1000
    VertRefresh 1-1000
EndSection
Section "Screen"
    Identifier "screen"
    Device "dummy"
    Monitor "monitor"
    DefaultDepth 24
    SubSection "Display"
        Depth 24
        Modes "1280x800"
    EndSubSection
EndSection
EOF
# The live medium already runs the kiosk X session on :0 (vt7); start the
# dummy X only when none is running.
if [ ! -e /tmp/.X11-unix/X0 ]; then
    setsid Xorg :0 -config /tmp/xorg-dummy.conf vt7 -nolisten tcp -ac </dev/null >/tmp/xorg.log 2>&1 &
    sleep 4
    export DISPLAY=:0
    setsid openbox </dev/null >/tmp/openbox.log 2>&1 &
    setsid xterm -geometry 100x28+30+30 -e 'echo MISAKAOS-GUI-READY; sleep 600' </dev/null >/tmp/xterm.log 2>&1 &
fi
setsid x11vnc -display :0 -rfbport 5900 -nopw -forever -shared -noxdamage -o /tmp/x11vnc.log </dev/null >/tmp/x11vnc.out 2>&1 &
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
