#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Two joined machines with two virtual functions each, whose addresses the physical function sets: traffic between all."""
from lab import *

port = int(sys.argv[1]) if len(sys.argv) > 1 else 20961


def space(l, n):
    """The network name space of a virtual function, so that nothing goes past the card."""
    return f"ip netns exec v{n} "


def make(p, l):
    """Function n of machine m gets the address 02:00:00:00:am:0n and 10.7.0.mn."""
    m = 1 if l is p.a else 2
    l.out(f"echo 2 >/sys/bus/pci/devices/{SLOT}/sriov_numvfs", timeout=60)
    for n in (1, 2):
        at = f"0000:01:00.{n}"
        l.out(f"ip link set nic vf {n - 1} mac 02:00:00:00:a{m}:0{n}")
        l.out(f"echo {at} >/sys/bus/pci/drivers/mlx5_core/unbind; echo {at} >/sys/bus/pci/drivers/mlx5_core/bind")
        l.out(f"ip netns add v{n}")
        place(l, m, n)


def place(l, m, n):
    at = f"0000:01:00.{n}"
    until(lambda: l.run(f"ls /sys/bus/pci/devices/{at}/net/", check=False)[0] == 0, 30, "a virtual port")
    l.out(f"ip link set $(ls /sys/bus/pci/devices/{at}/net) netns v{n} name vnic")
    l.out(space(l, n) + f"sh -c 'ip addr add 10.7.0.{m}{n}/24 dev vnic; ip link set vnic up'")
    assert f"02:00:00:00:a{m}:0{n}" in l.out(space(l, n) + "ip link show vnic")


def ping(l, n, to, more="-c 3 -i 0.1"):
    return has(l.out((space(l, n) if n else "") + f"ping -W 2 {more} {to}"), " 0% packet loss")


def verbs(l, n, other, m):
    """Runs a program of rdma-core that checks its data, from function n of one machine to m of another."""
    def command(l, n):
        return (f"d=$(ls /sys/bus/pci/devices/0000:01:00.{n}/infiniband); g=$(grep -l ffff:0a07 /sys/class/infiniband/$d/ports/1/gids/* "
                f"2>/dev/null | head -1); {space(l, n)} timeout 20 ibv_rc_pingpong -c -d $d -g ${{g##*/}}")
    host = (1 if other is a else 2) * 10 + m
    other.out(f"({command(other, m)}) </dev/null >/dev/null 2>&1 &")
    time.sleep(1)
    has(l.out(command(l, n) + f" 10.7.0.{host}"), "1000 iters")


with Pair(port, vfs=2) as p:
    a, b = p.a, p.b
    for l in (a, b):
        make(p, l)
    print("ok two virtual functions in each, with the addresses that were set", flush=True)
    addresses = ["10.7.0.1", "10.7.0.11", "10.7.0.12", "10.7.0.2", "10.7.0.21", "10.7.0.22"]
    for l, first in ((a, 0), (b, 3)):
        for n in range(3):
            for i, to in enumerate(addresses):
                if i != first + n:
                    ping(l, n, to, "-c 2 -i 0.05")
    print("ok each reaches each", flush=True)

    sent = lambda l: int(re.search(r"^ +tx_packets_phy: (\d+)$", l.out("ethtool -S nic"), re.M)[1])
    before = sent(a)
    ping(a, 1, "10.7.0.12", "-c 200 -i 0.01")
    assert sent(a) - before < 50, "what is between two functions went out"
    b.out(space(b, 1) + "iperf3 -s -D")
    a.out(space(a, 2) + "iperf3 -s -D")
    for what, to in (("between machines", "10.7.0.21"), ("within one", "10.7.0.12")):
        r = moved(a, "-c " + to, inside=space(a, 1))
        print("ok TCP", what, f"{r['bits_per_second'] / 1e9:.2f} Gbit/s", "load", os.getloadavg()[0], flush=True)
    verbs(a, 1, b, 1)
    verbs(b, 2, a, 1)
    verbs(a, 1, a, 2)
    print("ok RDMA of virtual functions, between machines and within one", flush=True)
    has(a.out("ip -s link show nic"), r"vf 0 .*link/ether 02:00:00:00:a1:01")

    link = lambda l, n: "LOWER_UP" in l.out(space(l, n) + "ip link show vnic")
    a.out("ip link set nic vf 0 state disable")
    until(lambda: not link(a, 1), 10, "the first link down")
    assert link(a, 2)
    a.out("ip link set nic vf 0 state auto")
    until(lambda: link(a, 1), 10, "the first link up")
    a.control("port/down")
    until(lambda: not link(a, 1) and not link(a, 2), 10, "both links down")
    a.out("ip link set nic vf 0 state enable")
    until(lambda: link(a, 1), 10, "a link up without a port")
    a.control("port/up")
    until(lambda: link(a, 2), 10, "the other as well")
    print("ok the state of a virtual link", flush=True)

    a.snapshot()
    until(lambda: a.run(space(a, 1) + "ping -c 1 -W 1 10.7.0.21", check=False)[0] == 0, 20, "traffic after a snapshot")
    for n in range(3):
        ping(a, n, "10.7.0.22")
    print("ok a snapshot with them", flush=True)
    a.out("echo flr >/sys/bus/pci/devices/0000:01:00.1/reset_method; echo 1 >/sys/bus/pci/devices/0000:01:00.1/reset", timeout=90)
    until(lambda: p.recoveries(a) == 1, 60, "the driver's recovery")
    place(a, 1, 1)
    until(lambda: a.run(space(a, 1) + "ping -c 1 -W 1 10.7.0.21", check=False)[0] == 0, 90, "traffic after a reset")
    ping(a, 2, "10.7.0.11")
    print("ok a reset of one", flush=True)
    for l in (a, b):
        l.out(f"ip netns del v1; ip netns del v2; echo 0 >/sys/bus/pci/devices/{SLOT}/sriov_numvfs", timeout=60)
    p.ping()
    for l in (a, b):
        assert not (c := complaints(l, RECOVERY)), "\n".join(c)
    print("ok they go, without complaints")
