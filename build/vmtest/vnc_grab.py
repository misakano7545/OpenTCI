#!/usr/bin/env python3
"""Minimal RFB client for the VM test: connect, request a full framebuffer
update (raw encoding) and report screen geometry + distinct colour count."""
import socket, struct, sys

host, port, out = sys.argv[1], int(sys.argv[2]), sys.argv[3]
s = socket.create_connection((host, port), timeout=10)
s.settimeout(10)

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
s.sendall(struct.pack(">BBHHHH", 0, 0, 0, 0, w, h))  # FramebufferUpdateRequest, full, raw

def read_msg():
    t = recvn(1)[0]
    if t == 0:  # FramebufferUpdate
        _, n = struct.unpack(">BH", recvn(3))
        rects = []
        for _ in range(n):
            x, y, rw, rh, enc = struct.unpack(">HHHHi", recvn(12))
            if enc != 0:
                raise SystemExit("unexpected encoding %d" % enc)
            bpp = pf[0] // 8
            data = recvn(rw * rh * bpp)
            rects.append((x, y, rw, rh, bpp, data))
        return ("fb", rects)
    if t in (1, 2, 3):  # colour map / bell / cut text
        if t == 3:
            l = struct.unpack(">3xI", recvn(4))[0]
            recvn(l)
        return ("other", None)
    return ("other", None)

for _ in range(20):
    kind, val = read_msg()
    if kind == "fb":
        break
else:
    raise SystemExit("no framebuffer update")

rects = val
total = sum(r[2] * r[3] for r in rects)
print("screen=%dx%d name=%r rects=%d pixels=%d" % (w, h, name.decode("utf-8", "replace"), len(rects), total))
if w <= 0 or h <= 0 or total < w * h:
    raise SystemExit("incomplete framebuffer")
# write a PPM of the last full-size rect for inspection
x, y, rw, rh, bpp, data = max(rects, key=lambda r: r[2] * r[3])
step = bpp
with open(out, "wb") as f:
    f.write(b"P6\n%d %d\n255\n" % (rw, rh))
    for i in range(0, rw * rh * bpp, step):
        px = data[i:i + bpp]
        if bpp >= 3:
            f.write(bytes((px[2], px[1], px[0])))  # BGRX -> RGB
        else:
            f.write(bytes((px[0], px[0], px[0])))
colors = set(data[i:i + bpp] for i in range(0, len(data), bpp))
print("distinct_colors=%d" % len(colors))
if len(colors) < 1:
    raise SystemExit("blank framebuffer")
