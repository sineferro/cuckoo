#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Faults of the port and of the firmware, as a driver at work sees them and gets over them."""
from lab import *

port = int(sys.argv[1]) if len(sys.argv) > 1 else 20991


with Pair(port) as p:
    a = p.a
    up = lambda: "LOWER_UP" in a.out("ip link show nic")
    a.control("port/down")
    until(lambda: not up(), 10, "the link to go down")
    a.control("port/up")
    until(up, 10, "the link to come up")
    p.ping()
    assert counter(a, "link_down_events_phy") >= 1
    stop(p.b.server)
    until(lambda: not up(), 10, "the link to go down without another end")
    p.b.serve()
    until(up, 10, "the link to come up with it")
    print("ok the link goes down and comes up", flush=True)
    a.control("port/errors", count=7)
    assert counter(a, "rx_crc_errors_phy") == 7 and counter(a, "rx_symbol_err_phy") == 7
    has(a.out("ip -s -s link show nic"), r"RX errors:.*\n +0 +7 ")
    assert not (c := complaints(a)), "\n".join(c)  # the other has lost its card
    print("ok errors on the wire", flush=True)
with Pair(port) as p:
    a = p.a
    a.control("port/fail-sends", count=1)
    a.run("ping -c 1 -W 1 10.7.0.2", check=False)
    until(lambda: re.search(r"reporter tx\n +state healthy error [1-9]\d* recover [1-9]", a.out("devlink health show")), 20, "tx recovery")
    p.ping()
    print("ok a send that fails: the driver sets its queue right", flush=True)
    before = p.recoveries(a)
    a.control("firmware/hang")
    p.recovers(a, before)
    p.ping()
    has(a.out("devlink health show"), r"reporter fw_fatal\n +state healthy error 1 recover 1")
    print("ok firmware that hangs: the driver starts it again", flush=True)
    # Firmware that hangs has not told its interface to be off, which the driver remarks before it starts it again.
    also = RECOVERY + "|Expected to see disabled NIC|Issuing FW Reset|Error cqe|ERR CQE|TX timeout|[Rr]ecover|WQE DUMP|^[0-9a-f]{8}:|cqe|sq 0x"
    assert not (c := complaints(a, also)), "\n".join(c)

    a.control("firmware/lose-commands", count=1)
    start = time.monotonic()
    a.run("ethtool -S nic >/dev/null", check=False, timeout=100)
    took = time.monotonic() - start
    assert 50 < took < 90, took
    has(a.out("dmesg"), "timeout. Will cause a leak of a command resource")
    p.ping()
    has(a.out("ethtool nic"), "Speed: 400000Mb/s")
    print(f"ok a command that never ends: given up after {took:.0f} s, and the next work", flush=True)
    also += "|timeout. Will cause a leak of a command resource|No done completion"
    for l in (a, p.b):
        assert not (c := complaints(l, also)), "\n".join(c)
    print("ok no complaints but of what was broken")
