#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""The card's cable goes and comes ten times, and the driver sees each. The other end is this script, or a switch that runs."""
import shlex
from lab import *

WIRE, PEER, CABLE = (os.environ.get(n) for n in ("WIRE", "PEER", "CABLE"))
TIMES, SOON = 10, 1.5  # seconds, of which the card needs a quarter, and the rest is for asking the guest


class End:
    """The other end, as a switch has it: its socket is there while the port has a link."""

    def __init__(self, path, card):
        self.path, self.card, self.sock = path, card, None

    def plug(self, way):
        if way == "in":
            self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_DGRAM)
            self.sock.bind(self.path)
            self.sock.settimeout(20)
        else:
            self.sock.close()
            os.unlink(self.path)

    def passes(self, l):
        """A frame each way."""
        l.out("ping -c 1 -W 1 10.7.0.2 || true")
        while b"\x0a\x07\x00\x02" not in self.sock.recv(65536):  # the guest asks who has the address
            pass
        before = counter(l, "rx_broadcast_phy")
        self.sock.sendto(b"\xff" * 6 + b"\x02\x00\x00\x00\x00\x01\x88\xb5" + bytes(50), self.card)
        until(lambda: counter(l, "rx_broadcast_phy") == before + 1, 10, "a frame from the other end")


with Lab(int(sys.argv[1]) if len(sys.argv) > 1 else 21071) as l:
    text, l.card = open(EXAMPLE).read(), l.dir + "/card.yaml"
    with open(l.card, "w") as f:
        f.write(re.sub(r"sriov:\n(  .*\n)+", "sriov: {enabled: false, defaultVfs: 0, maxVfs: 0}\n", text))
    end = None
    if CABLE:
        l.wire = ["--wire", WIRE, "--peer", PEER]
        plug = lambda way: subprocess.run([*shlex.split(CABLE), way], check=True, stdout=subprocess.DEVNULL)
    else:
        end = End(l.wire[3], l.wire[1])
        plug = end.plug
    plug("in")
    l.start()
    until(lambda: l.run(f"test -e /sys/bus/pci/devices/{SLOT}/net", check=False)[0] == 0, 60, "the port")
    l.out(f"n=$(ls /sys/bus/pci/devices/{SLOT}/net); ip link set $n down; ip link set $n name nic; "
          "ip addr add 10.7.0.1/24 dev nic; ip link set nic up")
    carrier = lambda: l.out("cat /sys/class/net/nic/carrier").strip() == "1"
    until(carrier, 20, "the link")
    before = counter(l, "link_down_events_phy")
    l.out("nohup ip -o monitor link dev nic >/root/monitor 2>&1 </dev/null & sleep 1")
    slowest = 0
    for n in range(TIMES):
        for way, up in (("out", False), ("in", True)):
            plug(way)
            start = time.monotonic()
            until(lambda: carrier() == up, SOON, f"the link with the cable {way}, time {n + 1}")
            slowest = max(slowest, time.monotonic() - start)
            has(l.out("ethtool nic"), "Link detected: " + ("yes" if up else "no"))
            time.sleep(0.5)  # with nothing said, the link stays so
            assert carrier() == up
        if end:
            end.passes(l)
    seen = []
    for line in l.out("cat /root/monitor").splitlines():
        up = "LOWER_UP" in line
        if not seen or seen[-1] != up:
            seen.append(up)
    assert seen == [False, True] * TIMES, seen
    assert counter(l, "link_down_events_phy") == before + TIMES
    print(f"ok the cable goes and comes {TIMES} times, seen after {slowest:.1f} s at most", flush=True)
    # Of a port that is down ethtool asks why, in a register that the card has not.
    assert not (c := complaints(l, r"ACCESS_REG\(0x805\).* bad parameter|register=0x5031|command=.0x805 ")), "\n".join(c)
    print("ok no complaints")
