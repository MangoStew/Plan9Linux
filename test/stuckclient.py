#!/usr/bin/env python3
"""A devdraw client that asks for replies and never reads them.

Usage: stuckclient.py SOCKET SECONDS
Writes 1 MiB of snarf, then asks for it back 64 times (64 MiB of replies)
without reading, and holds the connection for SECONDS. p9wm must neither
block nor grow without bound (it hangs up such a client).
"""
import socket, struct, sys, time

def msg(typ, payload=b""):
    return struct.pack(">IBB", 6 + len(payload), 0, typ) + payload  # length, tag, type

def string(s):
    return struct.pack(">I", len(s)) + s

Twrsnarf, Trdsnarf = 18, 16
s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
s.connect(sys.argv[1])
s.sendall(msg(Twrsnarf, string(b"x" * (1 << 20))))
for _ in range(64):
    try:
        s.sendall(msg(Trdsnarf))
    except OSError:
        break
time.sleep(float(sys.argv[2]))
