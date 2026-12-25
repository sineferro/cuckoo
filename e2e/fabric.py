#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""InfiniBand ports of two machines at a switch that somebody else runs, with a subnet manager: see README.md."""
import shlex
from programs import *

port = int(sys.argv[1]) if len(sys.argv) > 1 else 21021
SWITCH = os.environ["SWITCH"]  # its address
GUIDS = ["0x" + g.replace(":", "").removeprefix("0x") for g in os.environ["GUIDS"].split()]  # as programs in the guest write them
assert len(GUIDS) == 2, "GUIDS has to have those that the switch knows two cards by"
CABLE, OTHER, PARTITION = (os.environ.get(n) for n in ("CABLE", "OTHER", "PARTITION"))
USUAL = "|".join((
    "", r"Port: 1 Link (INIT|ARMED)",  # which a port is until the manager has done with it, if a newer kernel looks then
    "mlx5_query_mad_ifc_port:.* err -67",  # somebody asked for the port during a reset, when the driver gives no commands
))


class Fabric(Pair):
    def __init__(self, port):
        text = open(EXAMPLE).read().replace("type: ethernet", "type: infiniband")
        super().__init__(port)
        for l, guid in zip((self.a, self.b), GUIDS):
            l.card, l.wire = l.dir + "/card.yaml", ["--switch", SWITCH]
            l.unit = [*l.unit, "--guid", ":".join(re.findall("..", f"{int(guid, 16):016x}"))]  # the last one counts
            with open(l.card, "w") as f:
                f.write(text)

    def address(self, l, mtu=2044):
        super().address(l, mtu)


class Other:
    """A machine whose InfiniBand is not this card's. OTHER is the command that runs one there."""
    def run(self, command, check=True, timeout=120):
        r = subprocess.run([*shlex.split(OTHER), command], stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=timeout)
        if check and r.returncode:
            raise RuntimeError(f"{command}: exit {r.returncode}\n{(r.stdout + r.stderr)[-3000:]}")
        return r.returncode, r.stdout + r.stderr

    out, put = Lab.out, None


def state(l):
    return re.search(r"State: (\w+)", l.out("ibstat"))[1]


def programs(a, b, d, e, to="10.7.0.1"):
    for what in ("ibv_rc_pingpong -c", "ibv_rc_pingpong -c -e", "ibv_rc_pingpong -c -g 0", "ibv_ud_pingpong -c -s 1024",
                 "ibv_ud_pingpong -c -s 1024 -g 0", "ibv_srq_pingpong -c"):
        both(a, b, f"{what} -d {d}", f"{what} -d {e} {to}")


def by_address(a, b, to="10.7.0.1"):
    both(a, b, f"rping -s -a {to} -C 20 -V", f"rping -c -a {to} -C 20 -V")
    both(a, b, "udaddy", f"udaddy -s {to}")


def group(a, b):
    group = "mckey -m 239.1.2.3 -C 10 -b $(ip -br -4 addr | grep -o '10[.]7[.]0[.][0-9]*')"
    both(a, b, group, group + " -s")


def stream(a, b, to="10.7.0.1"):
    """TCP whose data is checked."""
    b.out("head -c 50000000 /dev/urandom >/tmp/stream")
    both(a, b, "nc -l 5001 >/tmp/stream", f"nc -N {to} 5001 </tmp/stream")
    assert a.out("md5sum /tmp/stream") == b.out("md5sum /tmp/stream"), "TCP's data is not the same"


def partition(a, b, d, e):
    """One that is not the first of the ports, by verbs and with IP in it."""
    subprocess.run(shlex.split(PARTITION), check=True)
    for l, x, host in ((a, d, 1), (b, e, 2)):
        until(lambda: "0x8005" in l.out(f"cat /sys/class/infiniband/{x}/ports/1/pkeys/1"), 30, "the partition")
        l.out(f"echo 0x8005 >/sys/class/net/nic/create_child; ip link set nic.8005 up; "
              f"ip addr replace 10.8.0.{host}/24 dev nic.8005")
    until(lambda: a.run("ping -c 1 -W 1 10.8.0.2", check=False)[0] == 0, 30, "IP in the partition")
    has(a.out("ping -c 10 -i 0.1 10.8.0.2"), " 0% packet loss")
    stream(a, b, "10.8.0.1")
    for what in ("ib_send_bw", "ib_send_bw -c UD -s 1024", "ib_write_bw", "ib_read_bw"):
        both(a, b, f"{what} -F -n 1000 --pkey_index=1 -d {d}", f"{what} -F -n 1000 --pkey_index=1 -d {e} 10.7.0.1")
    try:
        both(a, b, f"ib_send_bw -F -n 100 --pkey_index=1 -d {d}", f"ib_send_bw -F -n 100 -d {e} 10.7.0.1", 10)
    except AssertionError:
        pass
    else:
        raise AssertionError("pairs of two partitions reach each other")
    for l in (a, b):
        l.out("echo 0x8005 >/sys/class/net/nic/delete_child")


with Fabric(port) as p:
    a, b = p.a, p.b
    for l, guid in zip((a, b), GUIDS):
        until(lambda: state(l) == "Active", 30, "the port")
        has(l.out("ibstat"), f"Port GUID: {guid}", "Physical state: LinkUp", "Rate: 400", "Link layer: InfiniBand", r"Base lid: [1-9]")
        compiled(l, "rdma", "gcc")
    d, e = verbs(a), verbs(b)
    has(a.out(f"ibv_devinfo -v -d {d}"), "PORT_ACTIVE", r"max_mtu:\s+4096", r"GID\[ *0\]:\s+fe80:", r"link_layer:\s+InfiniBand")
    print("ok a subnet manager has brought the ports up", flush=True)
    lid = int(re.search(r"Base lid: (\d+)", b.out("ibstat"))[1])
    has(a.out(f"smpquery nodedesc {lid}; smpquery portinfo {lid}; perfquery {lid} 1"), "LinkState:\\.+Active", "PortXmitPkts:")
    has(a.out("sminfo; saquery -N"), GUIDS[0], GUIDS[1])
    has(a.out(f"l=$(cat /sys/class/infiniband/{d}/ports/1/lid); perfquery $((l)) 1; perfquery -x $((l)) 1"),
        r"PortXmitPkts:\.+[1-9]", r"PortUnicastRcvPkts:\.+[1-9]")  # which the driver leaves to the card
    print("ok management by queue pairs 0 and 1", flush=True)

    p.ping()
    p.ping("-s 9000 -c 20 -i 0.05")
    stream(a, b)
    a.out("iperf3 -s -D")
    print("ok IP over InfiniBand", int(moved(b, "-c 10.7.0.1")["bits_per_second"] / 1e6), "Mbit/s", flush=True)
    a.out("ping -6 -c 3 -i 0.1 fd07::2")
    programs(a, b, d, e)
    by_address(a, b)
    group(a, b)
    print("ok the programs of rdma-core", flush=True)
    contents(a, b, d, e, "0 1024 1 2", "0 1024 16 2 events", "0 4096 8 2 shared", "0 256 4 1 events", "0 1024 64 1 shared")
    print("ok the contents of everything", flush=True)
    both(a, a, f"/root/rdma {d} 0 4096 4 2", f"/root/rdma {d} 0 4096 4 2 to 10.7.0.1")
    print("ok within one card", flush=True)
    perftest(a, b, d, e, MANY)
    if PARTITION:
        partition(a, b, d, e)
        print("ok a partition that is not the first", flush=True)

    hosts(a, b)
    for n in (2, 4):
        out = ranks(a, n, d, LOG_LEVEL="info")
        chosen(out)
        print("ok", n, "ranks with what UCX chooses, rc_mlx5:", rates(out), flush=True)
    for way in ("rc_verbs,ud_verbs:aux", "ud_mlx5", "ud_verbs"):
        print("ok", way + ":", rates(ranks(a, 4, d, TLS=way + ",self")), flush=True)

    before = resent(b, e)
    for after, count in ((300, 1), (2000, 2), (5000, 3)):
        b.control("port/lose-frames", skip=after, count=count)
        contents(a, b, d, e, "0 1024 8 2")
    assert resent(b, e) > before, "nothing was sent again"
    print("ok lost frames are sent again", flush=True)
    late(a, b, lambda: contents(a, b, d, e, "0 1024 8 1"))
    print("ok frames that are late", flush=True)

    if CABLE:
        subprocess.run([*shlex.split(CABLE), "out"], check=True)
        until(lambda: state(a) == "Down", 20, "the port going down")
        assert "LOWER_UP" not in a.out("ip link show nic") and state(b) == "Active"
        subprocess.run([*shlex.split(CABLE), "in"], check=True)
        until(lambda: state(a) == "Active", 30, "the port coming up")
        until(lambda: a.run("ping -c 1 -W 1 10.7.0.2", check=False)[0] == 0, 30, "IP after that")
        contents(a, b, d, e, "0 1024 8 2")
        print("ok a cable out and in", flush=True)
    a.control("port/down")
    until(lambda: state(a) == "Down", 10, "the port going down")
    a.control("port/up")
    until(lambda: state(a) == "Active", 30, "the port coming up")
    until(lambda: a.run("ping -c 1 -W 1 10.7.0.2", check=False)[0] == 0, 30, "IP after that")
    print("ok a port that breaks and is well again", flush=True)

    for l in (a, b):
        l.out(f"systemd-run -q --unit=under -p RemainAfterExit=yes /root/rdma {verbs(l)} 0 1024 8 40 patient"
              + (" to 10.7.0.1" if l is b else ""))
        time.sleep(0.5)
    for l in (a, b):
        time.sleep(1)
        print("ok a snapshot of", round(l.snapshot(), 2), "s", flush=True)
    for l in (a, b):
        until(lambda: re.search(r"\(exited\)|failed", l.run("systemctl status under", check=False)[1]), 120, "the end")
        has(l.out("systemctl show -p Result under; journalctl -u under -o cat"), "Result=success", "all right")
    print("ok snapshots under everything", flush=True)

    before = p.recoveries(a)
    a.out(f"echo flr >/sys/bus/pci/devices/{SLOT}/reset_method; echo 1 >/sys/bus/pci/devices/{SLOT}/reset")
    p.recovers(a, before)
    until(lambda: verbs(a) and state(a) == "Active", 30, "the port after a reset")
    d = verbs(a)
    until(lambda: a.run("ping -c 1 -W 1 10.7.0.2", check=False)[0] == 0, 30, "IP after that")
    contents(a, b, d, e, "0 1024 8 1")
    print("ok a reset of the function", flush=True)

    if OTHER:
        o = Other()
        f = o.out("ls /sys/class/infiniband").split()[0]
        a.out("ping -c 5 -i 0.2 10.7.0.3")
        stream(a, o)
        stream(o, a, "10.7.0.3")
        for x, y, g, h, to in ((a, o, d, f, "10.7.0.1"), (o, a, f, d, "10.7.0.3")):
            programs(x, y, g, h, to)
            by_address(x, y, to)
            perftest(x, y, g, h, to=to)  # not MANY: pib loses more than seven tries can mend
        group(o, a)  # not the other way: what mckey sends to a group with pib never left that machine
        print("ok another maker's InfiniBand", flush=True)
    for l in (a, b):
        assert not (c := complaints(l, RECOVERY + USUAL)), "\n".join(c)
print("ok no complaints", flush=True)
