#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""What a driver may ask for that is more than the card has, or that takes the card away under it: none of it ends a port's work."""
from lab import *

port = int(sys.argv[1]) if len(sys.argv) > 1 else 21031
DEV, BUS = "pci/" + SLOT, "/sys/bus/pci/devices/"

# Sends or takes 4 MB by TCP over IPv6, with a header of options between, whose number in setsockopt is given.
EXTENDED = """
import hashlib, socket, sys
data = bytes(i * i % 251 for i in range(1 << 22))
if sys.argv[1] == "take":
    s = socket.create_server(("::", 5300), family=socket.AF_INET6); print("listens", flush=True)
    for _ in range(int(sys.argv[2])):
        c = s.accept()[0]; got = b"".join(iter(lambda: c.recv(1 << 20), b"")); c.sendall(b"yes" if got == data else b"no"); c.close()
else:
    s = socket.socket(socket.AF_INET6); s.settimeout(20)
    if sys.argv[2] != "0": s.setsockopt(41, int(sys.argv[2]), bytes([0, 0, 1, 4, 0, 0, 0, 0]))
    s.connect(("fd07::2", 5300)); s.sendall(data); s.shutdown(1); print(s.recv(9))
"""
ASKED = (  # what is said of a self-test, and of a mode that is refused
    r"Self test|\[\d\] \w+ Test|CREATE_FLOW_GROUP\(0x933\)|E-Switch: Failed to create send-to-vport flow group|"
    r"E-Switch: Tc chains and priorities|Failed to enable RoCE steering|command=.0x933 CREATE_FLOW_GROUP. status=0x3$"
)


def inside(n):
    return f"ip netns exec w{n} " if n else ""


def functions(l, count):
    l.out(f"echo {count} >{BUS}{SLOT}/sriov_numvfs", timeout=90)


def place(l, n):
    """Gives virtual function n a name space with the address 10.7.0.1n in it, or .2n on the other machine."""
    at, host = f"{BUS}0000:01:00.{n}/net", (1 if l is p.a else 2) * 10 + n
    until(lambda: l.run(f"ls {at}/*/address", check=False)[0] == 0, 60, "a virtual port")
    l.out(f"ip netns add w{n} 2>/dev/null; ip link set $(ls {at}) netns w{n} name vnic; {inside(n)} ip addr add 10.7.0.{host}/24 dev vnic; "
          f"{inside(n)} ip link set vnic up")


def verbs(n):
    """A program of rdma-core, at function n."""
    at = f"/sys/bus/pci/devices/0000:01:00.{n}/infiniband"
    gid = f"$(basename $(grep -ls ffff:0a07 {at}/*/ports/1/gids/* | head -1))"
    return inside(n) + f"ibv_rc_pingpong -c -d $(ls {at}) -g {gid}"


def reaches(l, n, to, seconds=20):
    until(lambda: l.run(inside(n) + f"ping -c 1 -W 1 {to}", check=False)[0] == 0, seconds, f"{n} to reach {to}")
    has(l.out(inside(n) + f"ping -c 5 -i 0.1 -W 1 {to}"), " 0% packet loss")


def too_long():
    """A frame that the receiver has no room for is lost, and only that."""
    b = p.b
    a.out(inside(2) + "ip link set vnic mtu 9000")
    for n, to in ((1, "10.7.0.11"), (0, "10.7.0.1")):
        reaches(a, 2, to)
        oversize = lambda: counter(a, "rx_oversize_pkts_buffer", inside(n), "vnic" if n else "nic")
        before = oversize()
        assert a.run(inside(2) + f"ping -M do -c 3 -i 0.1 -W 1 -s 4000 {to}", check=False)[0]
        assert oversize() == before + 3
        reaches(a, 2, to)
    for l in (a, b):
        l.out("ip link set nic mtu 9000")
    reaches(b, 0, "10.7.0.11")
    assert b.run("ping -M do -c 3 -i 0.1 -W 1 -s 4000 10.7.0.11", check=False)[0]  # from the wire, whose port takes it
    reaches(b, 0, "10.7.0.11")
    a.out("ip link set nic mtu 1500")
    reaches(b, 0, "10.7.0.1")
    before = counter(a, "rx_oversize_pkts_phy")
    assert b.run("ping -M do -c 3 -i 0.1 -W 1 -s 4000 10.7.0.1", check=False)[0]
    assert counter(a, "rx_oversize_pkts_phy") == before + 3
    b.out("ip link set nic mtu 1500")
    reaches(b, 0, "10.7.0.1")
    a.out(inside(2) + "ip link set vnic mtu 1500")


def big():
    """Segments are cut from as much as the kernel gives at once."""
    assert not (c := complaints(a, RECOVERY + "|" + ASKED)), "\n".join(c)
    a.out("ip link set nic gso_max_size 500000; ip link set nic gso_ipv4_max_size 500000")
    p.b.out("pkill iperf3; iperf3 -s -D")
    for to in ("10.7.0.2", "fd07::2"):
        before = [counter(a, "tx_tso_" + x) for x in ("bytes", "packets")]
        moved(a, "-c " + to, 3)
        octets, packets = [counter(a, "tx_tso_" + x) - n for x, n in zip(("bytes", "packets"), before)]
        assert octets / packets > 65536, f"{octets} bytes in {packets}, to {to}"
    assert counter(a, "tx_recover") == counter(a, "tx_cqe_err") == 0
    a.out("ip link set nic gso_max_size 65536; ip link set nic gso_ipv4_max_size 65536")
    if "field-spanning write" in (said := a.out("dmesg")):  # Linux 6.12, once, of its own way to take a header off
        assert said.count("WARNING") == 1, said
        a.out("dmesg -C")


def extended():
    """The transport's header is found behind others."""
    for l in (a, p.b):
        l.out(f"cat >/root/extended.py <<'EOF'\n{EXTENDED}\nEOF")
    p.b.out("systemd-run -q --unit=take -p StandardOutput=file:/root/take python3 /root/extended.py take 3")
    until(lambda: "listens" in p.b.out("cat /root/take"), 20, "the other end")
    for kind in (0, 59, 54):  # none, of the destination, of each hop
        assert "yes" in a.out(f"python3 /root/extended.py send {kind}"), kind
    has(p.b.out("nstat -az TcpInCsumErrors"), r"TcpInCsumErrors +0 ")


def legacy():
    """The mode with a port for each function is refused, and the port works on."""
    code, out = a.run(f"devlink dev eswitch set {DEV} mode switchdev", check=False)
    assert code and "Failed setting eswitch to offloads" in out, out
    has(a.out(f"devlink dev eswitch show {DEV}"), "mode legacy")
    p.address(a)
    p.ping()
    p.b.out(f"systemd-run -q {verbs(0)}")
    until(lambda: "1000 iters" in a.run(f"timeout 20 {verbs(0)} 10.7.0.2", check=False)[1], 30, "RDMA after it")


def legacy_with_functions():
    """So it is with virtual functions, whose links the driver takes down for it, until they are made anew."""
    legacy()
    for n in (1, 2):
        until(lambda: "NO-CARRIER" in a.out(inside(n) + "ip link show vnic"), 10, "the link to go down")
    functions(a, 0)
    functions(a, 2)
    for n in (1, 2):
        place(a, n)
        reaches(a, n, "10.7.0.2")


def reset_above():
    """A reset of the physical function resets those that it has, and all drivers find out."""
    for n, to in ((1, ""), (2, " 10.7.0.11")):  # connections of RDMA between the virtual functions
        a.out(f"systemd-run -q --unit=connected{n} {verbs(n)} -n 100000000{to}")
        time.sleep(1)
    assert "failed" not in a.run("systemctl is-active connected1 connected2", check=False)[1]
    before = p.recoveries(a)
    a.out(f"echo flr >{BUS}{SLOT}/reset_method; echo 1 >{BUS}{SLOT}/reset", timeout=90)
    until(lambda: p.recoveries(a) >= before + 3, 120, "three drivers to recover")
    p.address(a)
    p.ping()
    for n in (1, 2):
        place(a, n)
        reaches(a, n, "10.7.0.2", 60)
    reaches(a, 1, "10.7.0.12")
    a.run("systemctl kill -s KILL connected1 connected2", check=False)
    a.out(f"systemd-run -q {verbs(1)}")
    until(lambda: "1000 iters" in a.run(f"timeout 20 {verbs(2)} 10.7.0.11", check=False)[1], 60, "RDMA after it")


def without_bus():
    """No memory is read or written and no interrupt comes while a function may not, and then it goes on."""
    power = int(re.search(r"\[([0-9a-f]+)\] Power Management", a.out(f"lspci -vs {SLOT}"))[1], 16) + 4
    for n, own, to in ((0, 1, 2), (1, 11, 2), (1, 11, 12)):
        at = f"0000:01:00.{n}"
        irqs = lambda: a.out(f"grep mlx5_comp.*{at} /proc/interrupts")
        # Without power it has no registers either: its driver would ring in vain, and wait. So then only the other end asks.
        for register, off, on, l, asks in (("4", "0:4", "4:4", a, f"{inside(n)} ping 10.7.0.{to}"),
                                           (f"{power:x}", "3:3", "0:3", p.b, f"ping 10.7.0.{own}")):
            a.out(f"setpci -s {at} {register}.w={off}")
            before = irqs()
            assert " 100% packet loss" in l.run(asks + " -c 5 -i 0.1 -W 1", check=False)[1], f"{at} {register}"
            assert irqs() == before
            a.out(f"setpci -s {at} {register}.w={on}")
            reaches(a, n, f"10.7.0.{to}")


def tools():
    """ethtool's own test passes, there is no clock for PTP, and frames are counted by their size."""
    for n, name in ((0, "nic"), (1, "vnic")):
        has(a.out(f"{inside(n)} ethtool -t {name}"), "result is PASS", r"Loopback Test\s+0")
    out = a.out("ethtool -T nic; cat /sys/class/ptp/*/clock_name 2>/dev/null || true")
    assert "hardware" not in out.replace("Hardware", "").replace("hardware-raw-clock", "raw") and "mlx5" not in out, out
    p.b.out("ping -c 20 -i 0.02 -s 958 10.7.0.1")  # 1004 bytes with the checksum
    assert counter(a, "rx_512_to_1023_bytes_phy") >= 20


with Pair(port, vfs=2) as p:
    a, failed = p.a, []
    print("kernel", a.out("uname -r").strip(), flush=True)

    def check(*which):
        for f in which:
            try:
                f()
                print("ok", f.__doc__, flush=True)
            except (AssertionError, RuntimeError, TimeoutError, TypeError) as e:
                failed.append(f.__name__)
                print("FAILED", f.__name__, repr(e)[-1500:], flush=True)

    check(legacy)
    functions(a, 2)
    for n in (1, 2):
        place(a, n)
        reaches(a, n, "10.7.0.2")
    check(tools, extended, big, without_bus, too_long, reset_above, legacy_with_functions)
    for l in (a, p.b):
        if c := complaints(l, RECOVERY + "|" + ASKED):
            failed.append("\n".join(c))
    assert not failed, "\n".join(failed)
    print("ok no complaints")
