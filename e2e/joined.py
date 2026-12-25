#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Twenty snapshots in a chain of one of two joined machines, under pings that are counted and TCP whose data is checked."""
from lab import *

ROUNDS = 20
port = int(sys.argv[1]) if len(sys.argv) > 1 else 20971

# Each block says where it is, so that one that is lost, or there twice, is seen as well as one that is wrong.
TALK = """
import socket, struct, sys, time
def block(n):
    return struct.pack(">Q", n) * 8192
if sys.argv[1] == "listen":
    s = socket.create_server(("", 7000))
    c, _ = s.accept()
    f, n = c.makefile("rb"), 0
    while b := f.read(65536):
        if b != block(n):
            sys.exit(f"block {n} is wrong")
        n += 1
        if n % 100 == 0:
            open("/root/blocks", "w").write(str(n))
    print("blocks", n)
else:
    c = socket.create_connection(("10.7.0.2", 7000))
    n = 0
    import os
    while not os.path.exists("/root/stop"):
        c.sendall(block(n))
        n += 1
        time.sleep(0.0005)
    c.close()
    print("blocks", n)
"""

with Pair(port) as p:
    a, b = p.a, p.b
    with open(a.dir + "/talk.py", "w") as f:
        f.write(TALK)
    for l in (a, b):
        l.put(a.dir + "/talk.py", "/root/talk.py")
    unit = "systemd-run -q -p RemainAfterExit=yes --unit="
    b.out(unit + "talk python3 -u /root/talk.py listen; sleep 1")
    a.out(unit + "talk python3 -u /root/talk.py send; " + unit + "flood ping -n -i 0.002 10.7.0.2")
    blocks = lambda: int(b.run("cat /root/blocks", check=False)[1].strip() or 0) if b.run("test -s /root/blocks", check=False)[0] == 0 else 0
    until(blocks, 20, "the first blocks")
    away = 0
    for n in range(1, ROUNDS + 1):
        before = blocks()
        l = (a, b)[n % 2]
        away += l.snapshot()
        until(lambda: blocks() > before + 100, 60, "blocks after a snapshot")
        print("ok snapshot", n, "at block", blocks(), flush=True)
    a.out("touch /root/stop; systemctl kill -s INT flood; sleep 2")
    out = a.out("systemctl show -p Result talk; journalctl -u flood -o cat | tail -4; journalctl -u talk -o cat | tail -3")
    sent = has(out, "Result=success", r"blocks (\d+)")
    got = b.out("journalctl -u talk -o cat | tail -3")
    assert re.search(r"blocks (\d+)", sent)[1] == re.search(r"blocks (\d+)", got)[1], sent + got
    pings = re.search(r"(\d+) packets transmitted, (\d+) received", out)
    lost = int(pings[1]) - int(pings[2])
    print("ok", re.search(r"blocks \d+", got)[0], "without a fault; pings sent", pings[1], "lost", lost, f"in {away:.1f} s", flush=True)
    assert "duplicates" not in out, out
    # Nobody hears those that go to a machine that is not there, nor the answers to it: a gap for each snapshot, and no more.
    seen = sorted({int(n) for n in a.out("journalctl -u flood -o cat | sed -n 's/.*icmp_seq=\\([0-9]*\\) ttl.*/\\1/p'").split()})
    assert seen[-1] < 65536, "too many pings to tell them apart"
    gaps = [(x + 1, y - 1) for x, y in zip([0] + seen, seen) if y > x + 1]
    print("ok gaps in the pings:", gaps, flush=True)
    assert len(gaps) <= ROUNDS, gaps
    has(a.out("nstat -az TcpInCsumErrors"), "TcpInCsumErrors +0 ")
    for l in (a, b):
        assert not (c := complaints(l)), "\n".join(c)
    print("ok no complaints")
