#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Two machines with a card each, joined by their sockets: every kind of traffic, and drivers and machines that come and go."""
from concurrent.futures import ThreadPoolExecutor

from lab import *

SECONDS = int(os.environ.get("SECONDS_OF_LOAD", "30"))
port = int(sys.argv[1]) if len(sys.argv) > 1 else 20951


def rate(l, options):
    s = moved(l, "-c 10.7.0.2 " + options, SECONDS)
    lost = f", {s['lost_percent']:.2f}% lost" if "lost_percent" in s else ""
    return f"{s['bits_per_second'] / 1e9:.2f} Gbit/s{lost}"


def frames(l, *names):
    return sum(counter(l, name + "_phy") for name in names)


with Pair(port, accel=os.environ.get("ACCEL", "kvm")) as p:
    a, b = p.a, p.b
    sent = lambda: frames(a, "tx_packets") - frames(a, "tx_discards")

    def missing():
        """What has left one and has not come to the other, or None if more has left while the counters were read."""
        before, there = sent(), frames(b, "rx_packets", "rx_discards", "rx_oversize_pkts")
        return [before - there] if sent() == before else None

    steady = lambda: until(missing, 30, "a silent machine")[0]
    print("kernel", a.out("uname -r").strip(), flush=True)
    p.ping()
    has(a.out("ping -6 -c 3 -i 0.1 fd07::2"), " 0% packet loss")
    has(a.out("ethtool nic"), r"Speed: 400000Mb/s", "Link detected: yes")
    has(a.out("ethtool -i nic"), "driver: mlx5_core", r"firmware-version: 28\.99\.1000 \(SIM0000000001\)", "bus-info: " + SLOT)
    ahead = steady()  # sent before the other was there
    print("ok ping, ethtool", flush=True)

    b.out("iperf3 -s -D; iperf3 -s -D -p 5202")
    for what, options in (("TCP there", ""), ("TCP back", "-R"), ("UDP", "-u -b 1G")):
        print("ok", what, rate(a, options), "load", os.getloadavg()[0], flush=True)
    # Not by --bidir: iperf3 takes its two connections for each other if they are accepted in the other order, and stands still.
    with ThreadPoolExecutor() as both:
        print("ok TCP both ways", *both.map(lambda options: rate(a, options), ("", "-R -p 5202")), flush=True)

    for l in (a, b):
        p.address(l, 9000)
    has(a.out("ping -c 3 -i 0.1 -M do -s 8972 10.7.0.2"), " 0% packet loss")
    print("ok jumbo frames, TCP", rate(a, ""), flush=True)
    for l in (a, b):
        p.address(l)

    for n, l in enumerate((a, b), 1):
        l.out(f"ip link add link nic name tag type vlan id 77; ip addr add 10.8.0.{n}/24 dev tag; ip link set tag up; "
              f"ip link add link tag name inner type vlan id 5; ip addr add 10.9.0.{n}/24 dev inner; ip link set inner up")
    has(a.out("ping -c 3 -i 0.1 10.8.0.2; ping -c 3 -i 0.1 -s 1400 10.9.0.2"), "(?s) 0% packet loss.* 0% packet loss")
    # A frame for a stranger is only heard by who listens to all; one for a group by who has joined it.
    stranger = "ip neigh replace 10.7.0.99 lladdr 02:00:00:00:99:99 dev nic; ping -c 5 -i 0.1 -W 1 10.7.0.99 >/dev/null; true"
    for how, heard in (("-p", 0), ("", 3)):
        b.out("rm -f /root/dump; systemd-run -q bash -c "
              f"'timeout 6 tcpdump -Z root {how} -c 3 -i nic -n icmp and dst 10.7.0.99 >/root/dump 2>&1'")
        said = lambda words: words in b.out("cat /root/dump", check=False)
        until(lambda: said("listening on"), 5, "tcpdump to listen")
        a.out(stranger)
        until(lambda: said("packets captured"), 20, "tcpdump to end")
        assert said(f"{heard} packets captured"), b.out("cat /root/dump")
    b.out("sysctl -q net.ipv4.icmp_echo_ignore_broadcasts=0; ip addr add 239.7.7.7/32 dev nic autojoin")
    has(a.out("ping -c 3 -i 0.1 -I nic 239.7.7.7"), " 0% packet loss")
    print("ok VLANs, one in another, all frames, groups", flush=True)

    # Without checksums and segments made by the card all still fits together.
    a.out("ethtool -K nic tx off rx off tso off gso off gro off")
    print("ok without offloads", rate(a, ""), flush=True)
    a.out("ethtool -K nic tx on rx on tso on gso on gro on; ethtool -G nic rx 64 tx 64; ethtool -L nic combined 1")
    until(lambda: a.run("ping -c 1 -W 1 10.7.0.2", check=False)[0] == 0, 20, "the port after a change of its queues")
    print("ok small queues", rate(a, "-R"), flush=True)
    a.out("ethtool -L nic combined 2; ethtool -G nic rx 1024 tx 1024")

    assert (now := steady()) == ahead, f"{now - ahead} frames that nobody has counted"
    assert (count := frames(a, "tx_packets")) > 10000
    has(a.out("ip -s link show nic"), r"RX:.*\n +\d{6,} +\d{4,} +0 ")
    has(a.out("nstat -az TcpInCsumErrors UdpInCsumErrors"), r"TcpInCsumErrors +0 ", r"UdpInCsumErrors +0 ")
    print("ok counters of", count, "frames", flush=True)

    for n in range(5):
        a.out("modprobe -r mlx5_ib; modprobe -r mlx5_core && modprobe mlx5_core")
        p.address(a)
        p.ping()
    print("ok five reloads of the driver", flush=True)
    # Before a reboot forgets it. The driver remarks that it was made to hear all, and what then becomes of some tags.
    assert not (c := complaints(b, "promiscuous mode$|S-tagged traffic will be dropped")), "\n".join(c)
    b.reboot()
    p.address(b)
    p.ping()
    print("ok a reboot", flush=True)
    for l in (a, b):
        assert not (c := complaints(l)), "\n".join(c)
    print("ok no complaints")
