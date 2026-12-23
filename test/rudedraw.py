#!/usr/bin/env python3
"""A devdraw client that says what no library would.

Usage: rudedraw.py SOCKET CASE
It exits 0 if p9wm goes on: a second client can still open a window.
"""
import socket, struct, sys

Rerror, Tlabel, Tinit, Trdsnarf, Twrsnarf, Twrdraw = 1, 12, 14, 16, 18, 22

def msg(typ, payload=b""):
    return struct.pack(">IBB", 6 + len(payload), 0, typ) + payload  # length, tag, type

def string(s):
    return struct.pack(">I", len(s)) + s

class Client:
    def __init__(self):
        self.s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.s.settimeout(10)
        self.s.connect(sys.argv[1])

    def read(self, n):
        b = bytearray()
        while len(b) < n:
            d = self.s.recv(n - len(b))
            if not d:
                raise EOFError
            b += d
        return bytes(b)

    def rpc(self, m):
        self.s.sendall(m)
        n, _, typ = struct.unpack(">IBB", self.read(6))
        return typ, self.read(n - 6)

    def init(self, size=b""):
        return self.rpc(msg(Tinit, string(size) + string(b"rude")))[0]

    def draw(self, b):
        return self.rpc(msg(Twrdraw, struct.pack(">I", len(b)) + b))[0]

def rect(w, h):
    return struct.pack("<4i", 0, 0, w, h)

def image(ident, w, h, screen=0):
    return b"b" + struct.pack("<IIBIB", ident, screen, 0, 0x68081828, 0) + rect(w, h) * 2 + struct.pack("<I", 0xFFFFFFFF)

def quiet(f):
    """What p9wm does to this client is its affair."""
    try:
        return f()
    except (EOFError, OSError):
        return None

def want(ok, what):
    if not ok:
        print(what)
        sys.exit(1)

c = Client()
case = sys.argv[2]
if case == "strings":
    for typ in Tlabel, Twrsnarf, Tinit:
        c = Client()
        quiet(lambda: c.rpc(msg(typ, struct.pack(">I", 0x7FFFFFFF) + b"abcd")))
    c = Client()
    quiet(lambda: c.rpc(msg(Twrdraw, struct.pack(">I", 0x7FFFFFFF) + b"v")))
elif case == "early":
    quiet(lambda: c.draw(b"J" + bytes(16)))
elif case == "twice":
    c.init()
    want(c.init() == Rerror, "a second window on one connection")
    c.s.close()
elif case == "sizes":
    for size in b"65536x65536@0,0", b"0x0@5,5", b"10 10 5 5":
        c = Client()
        quiet(lambda: c.init(size))
        c.draw(image(1, 65536, 65536))
        c.draw(b"d" + struct.pack("<III", 1, 1, 1) + rect(65536, 65536) + bytes(16))
        c.s.close()
elif case == "top":
    c.init()
    # a screen on the display, a window on it, and an image that is none
    c.draw(b"J")
    c.draw(image(1, 10, 10))
    want(c.draw(b"A" + struct.pack("<IIIB", 1, 0, 1, 0)) != Rerror, "no screen")
    want(c.draw(image(2, 10, 10, 1)) != Rerror, "no window on it")
    want(c.draw(b"t\1" + struct.pack("<HII", 2, 2, 1)) == Rerror, "t took an image for a window")
elif case == "snarf":
    big = b"x" * (20 << 20)
    c.rpc(msg(Twrsnarf, string(big)))
    want(quiet(lambda: c.rpc(msg(Trdsnarf))) is not None, "hung up for pasting 20 MB")
    c.rpc(msg(Twrsnarf, string(b"")))
c = Client()
want(quiet(c.init) == Tinit + 1, "p9wm is gone")
