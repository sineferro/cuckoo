#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""RDMA between two joined machines: with itself, across a snapshot, over losses, and with Linux's own in software."""
from programs import *

port = int(sys.argv[1]) if len(sys.argv) > 1 else 20981
SOFTWARE = "|infiniband rxe0: (set active|added nic)"  # what rdma_rxe says when it is made


def programs(p, a, b, to="10.7.0.1"):
    for what in ("ibv_rc_pingpong -c", "ibv_rc_pingpong -c -e", "ibv_ud_pingpong -c -s 1024", "ibv_srq_pingpong -c"):
        for gid in (1, 2):
            both(p.a, p.b, f"{what} -d {a} -g {gid}", f"{what} -d {b} -g {gid} {to}")
    both(p.a, p.b, f"rping -s -a {to} -C 20 -v", f"rping -c -a {to} -C 20 -v")
    both(p.a, p.b, "udaddy", f"udaddy -s {to}")


with Pair(port) as p:
    a, b = p.a, p.b
    for l in (a, b):
        p.address(l, 5000)
        until(lambda: verbs(l), 20, "RDMA's device")
        compiled(l, "rdma", "gcc")
    d, e = verbs(a), verbs(b)
    has(a.out(f"ibv_devinfo -v -d {d}"), "PORT_ACTIVE", r"GID\[ *1\]:\s+::ffff:10.7.0.1, RoCE v2", r"GID\[ *2\]:\s+fd07::1, RoCE v2")
    a.out("ip addr add 10.7.9.1/24 dev nic")
    until(lambda: "10.7.9.1" in a.out(f"ibv_devinfo -v -d {d}"), 5, "an address more")
    a.out("ip addr del 10.7.9.1/24 dev nic")
    until(lambda: "10.7.9.1" not in a.out(f"ibv_devinfo -v -d {d}"), 5, "one less")
    print("ok GIDs follow the addresses", flush=True)
    programs(p, d, e)
    print("ok the programs of rdma-core", flush=True)
    contents(a, b, d, e, "1 1024 1 2", "1 1024 16 2 events", "2 4096 8 2 shared", "2 256 4 1 events", "1 1024 64 1 shared")
    print("ok the contents of everything", flush=True)
    perftest(a, b, d, e, MANY, options="-x 1")

    for after, count in ((300, 1), (2000, 2), (5000, 3), (9000, 300)):
        before = resent(b, e)
        b.control("port/lose-frames", skip=after, count=count)
        contents(a, b, d, e, "1 1024 8 2")
        assert resent(b, e) > before, "nothing was sent again"
    print("ok lost frames are sent again", flush=True)
    late(a, b, lambda: contents(a, b, d, e, "1 1024 8 1"))
    print("ok frames that are late", flush=True)

    def snapshots():
        for l in (a, b):
            time.sleep(1)
            print("ok a snapshot of", round(l.snapshot(), 2), "s", flush=True)

    def without_bus():
        for l in (a, b, a):
            l.out(f"setpci -s {SLOT} 4.w=0:4; sleep 0.3; setpci -s {SLOT} 4.w=4:4; sleep 0.3")

    def under(name, rounds, disturb):
        for l, more in ((a, ""), (b, " to 10.7.0.1")):
            l.out(f"systemd-run -q --unit={name} -p RemainAfterExit=yes /root/rdma {verbs(l)} 1 1024 8 {rounds} patient{more}")
            time.sleep(0.5)
        disturb()

    for name, disturb in (("snapshots", snapshots), ("no-bus", without_bus)):
        under(name, 40, disturb)
        for l in (a, b):
            until(lambda: re.search(r"\(exited\)|failed", l.run("systemctl status " + name, check=False)[1]), 120, "the end")
            has(l.out(f"systemctl show -p Result {name}; journalctl -u {name} -o cat"), "Result=success", "all right")
        print("ok", name, "under everything", flush=True)

    before = p.recoveries(a)
    under("reset", 1000, lambda: a.out(f"echo flr >/sys/bus/pci/devices/{SLOT}/reset_method; echo 1 >/sys/bus/pci/devices/{SLOT}/reset"))
    p.recovers(a, before)
    for l in (a, b):
        l.run("systemctl kill -s KILL reset", check=False)
    p.address(a, 5000)
    until(lambda: verbs(a) and "PORT_ACTIVE" in a.out("ibv_devinfo -d " + verbs(a)), 30, "RDMA after the reset")
    d = verbs(a)
    contents(a, b, d, e, "1 1024 8 1")
    print("ok a reset of the function with connections open", flush=True)

    b.out("modprobe -r rpcrdma ib_iser; rmmod mlx5_ib; modprobe rdma_rxe; rdma link add rxe0 type rxe netdev nic")
    until(lambda: "PORT_ACTIVE" in b.out("ibv_devinfo -d rxe0"), 10, "the software's port")
    programs(p, d, "rxe0")
    contents(a, b, d, "rxe0", "1 1024 1 1", "1 1024 8 1 events", "2 4096 4 1 shared")
    b.out("systemd-run -q --unit=there /root/rdma rxe0 1 1024 4 1")
    has(a.out(f"/root/rdma {d} 1 1024 4 1 to 10.7.0.2"), "all right")
    print("ok the same with rdma_rxe", flush=True)
    for l in (a, b):
        assert not (c := complaints(l, RECOVERY + SOFTWARE)), "\n".join(c)
print("ok no complaints", flush=True)
