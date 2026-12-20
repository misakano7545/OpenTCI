#!/usr/bin/env python3
"""Minimal RFB client for the VM test: connect, request a full framebuffer
update (raw encoding) and report screen geometry + distinct colour count."""
import select, socket, struct, sys, time

host, port, out = sys.argv[1], int(sys.argv[2]), sys.argv[3]
s = socket.create_connection((host, port), timeout=10)
s.settimeout(15)

def recvn(n):
    b = b""
    while len(b) < n:
        c = s.recv(n - len(b))
        if not c:
            raise SystemExit("eof")
        b += c
    return b

ver = recvn(12)
s.sendall(b"RFB 003.008\n")
nsec = recvn(1)[0]
sec = recvn(nsec) if nsec else b""
if 1 not in sec:
    raise SystemExit("no None security type: %r" % sec)
s.sendall(bytes([1]))
res = struct.unpack(">I", recvn(4))[0]
if res != 0:
    raise SystemExit("security failed %d" % res)
s.sendall(bytes([1]))  # shared
w, h, pf, nlen = struct.unpack(">HH16sI", recvn(24))
name = recvn(nlen)
bpp = pf[0] // 8

def fb_req():
    # FramebufferUpdateRequest: non-incremental, whole screen, raw
    s.sendall(struct.pack(">BBHHHH", 0, 0, 0, 0, w, h))

# SetEncodings: raw only, then ask for the whole screen once.
s.sendall(struct.pack(">BBH", 2, 0, 1) + struct.pack(">i", 0))
fb_req()

def read_msg():
    t = recvn(1)[0]
    if t == 0:  # FramebufferUpdate
        n = struct.unpack(">xH", recvn(3))[0]
        rects = []
        for _ in range(n):
            x, y, rw, rh, enc = struct.unpack(">HHHHi", recvn(12))
            if enc != 0:
                raise SystemExit("unexpected encoding %d" % enc)
            data = recvn(rw * rh * bpp)
            rects.append((x, y, rw, rh, bpp, data))
        return ("fb", rects)
    if t == 1:  # SetColourMapEntries
        _, first, ncol = struct.unpack(">HHH", recvn(6))
        recvn(ncol * 6)
        return ("other", None)
    if t == 2:  # Bell
        return ("other", None)
    if t == 3:  # ServerCutText
        l = struct.unpack(">xxxI", recvn(7))[0]
        recvn(l)
        return ("other", None)
    raise SystemExit("unknown server message %d" % t)

rects = None
deadline = time.time() + 30
while time.time() < deadline and rects is None:
    r, _, _ = select.select([s], [], [], 3)
    if not r:
        fb_req()  # nudge: some servers only answer after a fresh request
        continue
    kind, val = read_msg()
    if kind == "fb":
        rects = val

if rects is None:
    raise SystemExit("no framebuffer update")

total = sum(r[2] * r[3] for r in rects)
print("screen=%dx%d name=%r rects=%d pixels=%d" % (w, h, name.decode("utf-8", "replace"), len(rects), total))
if w <= 0 or h <= 0 or total < w * h:
    raise SystemExit("incomplete framebuffer: %d < %d" % (total, w * h))
# write a PPM of the largest rect for inspection
x, y, rw, rh, bpp, data = max(rects, key=lambda r: r[2] * r[3])
with open(out, "wb") as f:
    f.write(b"P6\n%d %d\n255\n" % (rw, rh))
    for i in range(0, rw * rh * bpp, bpp):
        px = data[i:i + bpp]
        if bpp >= 3:
            f.write(bytes((px[2], px[1], px[0])))  # BGRX -> RGB
        else:
            f.write(bytes((px[0], px[0], px[0])))
colors = set(data[i:i + bpp] for i in range(0, len(data), bpp))
print("distinct_colors=%d" % len(colors))
if len(colors) < 1:
    raise SystemExit("blank framebuffer")
