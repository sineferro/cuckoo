#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""MPI over UCX between two joined machines and their virtual functions, by the transport that it chooses and by the others."""
from programs import *

port = int(sys.argv[1]) if len(sys.argv) > 1 else 21001


def device(l, name):
    return l.out(f"rdma link | sed -n 's|^link \\(.*\\)/1 .* netdev {name} *$|\\1|p'").strip()


def functions(p):
    """Gives function n of machine m the address 10.8.n.m, and the name vfn."""
    for m, l in ((1, p.a), (2, p.b)):
        # Otherwise each port answers for the addresses of all, and frames go to a function that does not have the address.
        l.out("sysctl -q net.ipv4.conf.all.arp_ignore=1 net.ipv4.conf.all.arp_announce=2 net.ipv4.conf.all.accept_local=1")
        l.out(f"echo 2 >/sys/bus/pci/devices/{SLOT}/sriov_numvfs", timeout=60)
        for n in (1, 2):
            at = f"/sys/bus/pci/devices/0000:01:00.{n}/net"
            until(lambda: l.run(f"ls {at}/", check=False)[0] == 0, 30, "a virtual port")
            l.out(f"ip link set $(ls {at}) name vf{n}; ip link set vf{n} address 02:00:00:00:a{m}:0{n}; "
                  f"ip link set vf{n} mtu 5000 up; ip addr add 10.8.{n}.{m}/24 dev vf{n}")
            until(lambda: device(l, f"vf{n}"), 20, "its RDMA")


def contents(p, n, on="nic", *program, **settings):
    return ranks(p.a, n, device(p.a, on), *program, **settings)


def swaps(l):
    return int(l.out(f"cat /sys/class/infiniband/{device(l, 'nic')}/ports/1/hw_counters/rx_atomic_requests"))


def left(l):
    return int(re.search(r"^ +tx_packets_phy: (\d+)$", l.out("ethtool -S nic"), re.M)[1])


with Pair(port, vfs=2) as p:
    a, b = p.a, p.b
    for l in (a, b):
        p.address(l, 5000)
        until(lambda: device(l, "nic"), 20, "RDMA's device")
    hosts(a, b)
    there = set(re.findall(r"Transport: (\S*(?:rc|ud|dc)\S*)", a.out("ucx_info -d")))
    assert there == {"rc_verbs", "rc_mlx5", "ud_verbs", "ud_mlx5"}, f"it finds {there}"
    for n in (2, 4):
        out = contents(p, n, LOG_LEVEL="info")
        chosen(out)
        print("ok", n, "ranks with what UCX chooses, rc_mlx5:", rates(out), flush=True)
    for way in ("rc", "rc_mlx5,ud_mlx5:aux", "rc_verbs,ud_verbs:aux", "ud", "ud_mlx5", "ud_verbs"):
        print("ok", way + ":", rates(contents(p, 4, TLS=way + ",self")), flush=True)
    for settings in ({"RNDV_SCHEME": "put_zcopy", "RNDV_THRESH": 1024}, {"RNDV_SCHEME": "get_zcopy", "RNDV_THRESH": 1024},
                     {"RNDV_SCHEME": "am", "ZCOPY_THRESH": 512}, {"RNDV_THRESH": "inf", "ZCOPY_THRESH": "inf"},
                     {"RC_MLX5_TX_INLINE_RESP": 0}, {"RC_MLX5_RX_INLINE": 0}):
        contents(p, 4, "nic", "/root/mpi 300000", TLS="rc_mlx5,ud_mlx5:aux,self", **settings)
    print("ok short, copied and not, met by READ and by WRITE, completions of both lengths", flush=True)
    for what in ("tag_lat", "tag_bw", "ucp_am_lat", "ucp_put_lat", "ucp_get", "ucp_add", "ucp_fadd", "ucp_swap", "ucp_cswap"):
        for size in (8,) if re.search("add|swap", what) else (8, 100000):
            has(mpirun(a, f"-np 2 {MPI}--mca pml ob1 -x UCX_TLS=rc_mlx5,ud_mlx5:aux -x UCX_NET_DEVICES={device(a, 'nic')}:1 "
                          f"ucx_perftest -t {what} -s {size} -n 500"), "Final: +500 ")
    # Atomics were messages there. UCX's rc_mlx5 adds to the address of a card's own what only a key made by DevX takes off again.
    before = swaps(b) + swaps(a)
    for what in ("fadd", "cswap"):
        has(mpirun(a, f"-np 2 {MPI}--mca pml ob1 ucx_perftest -d {device(a, 'nic')}:1 -x rc_verbs -t {what} -n 500"),
            "Final: +500 ")
    assert swaps(b) + swaps(a) - before >= 1000, "the card has done no atomics"
    print("ok the ways of ucx_perftest", flush=True)

    functions(p)
    for n in (1, 2):
        a.out(f"ping -c 1 -W 5 10.8.{n}.2")
        print(f"ok virtual functions {n}:", rates(contents(p, 4, f"vf{n}", TLS="rc,self")), flush=True)
    a.out("echo 'shift $OMPI_COMM_WORLD_RANK; UCX_NET_DEVICES=$1:1 exec /root/mpi' >/root/each")
    before = left(a)
    out = has(mpirun(a, f"-np 2 --oversubscribe --mca btl self {OWN}"
                        f"-x UCX_TLS=rc,self sh /root/each {device(a, 'vf1')} {device(a, 'vf2')}"), "all right with 2")
    assert left(a) - before < 50, "what is between two functions went out"
    print("ok two functions of one card:", rates(out), flush=True)

    count = lambda: resent(a, device(a, "nic")) + resent(b, device(b, "nic"))
    before = count()
    # Of more in a row they may all be tries of one packet, and after 7 more than the first a pair gives up.
    for after, lost in ((2000, 1), (5000, 3), (9000, 7)):
        b.control("port/lose-frames", skip=after, count=lost)
        contents(p, 2)
    assert count() > before, "nothing was sent again"  # a lost acknowledgement alone needs that not
    print("ok lost frames are sent again", flush=True)

    # The journal takes only so many lines, and UCX's about flush(remote) are more than that.
    a.out("touch /root/more; systemd-run -q --unit=under -p RemainAfterExit=yes -p StandardOutput=file:/root/under "
          "-E HOME=/root -E PRTE_ALLOW_RUN_AS_ROOT=1 "
          f"mpirun --allow-run-as-root -np 4 {UCX}-x UCX_NET_DEVICES={device(a, 'nic')}:1 /root/mpi 70000 /root/more")

    def rounds():
        out = a.out("grep -av flush /root/under; systemctl show -p Result,SubState under")
        assert "SubState=running" in out, out[-3000:]
        return len(re.findall("is right", out))

    for l in (a, b, a):
        until(lambda n=rounds(): rounds() > n + 1, 60, "rounds")
        print("ok a snapshot of", round(l.snapshot(), 2), "s", flush=True)
    until(lambda n=rounds(): rounds() > n + 1, 60, "rounds after the last")
    a.out("rm /root/more")
    until(lambda: "SubState=exited" in a.out("systemctl show -p SubState under"), 60, "the end")
    has(a.out("systemctl show -p Result under; grep -av flush /root/under"), "Result=success", "all right with 4")
    print("ok snapshots under MPI", flush=True)
    for l in (a, b):
        assert not (c := complaints(l)), "\n".join(c)
print("ok no complaints", flush=True)
