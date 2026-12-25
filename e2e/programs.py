# SPDX-License-Identifier: Apache-2.0
"""What programs of RDMA do between two joined machines, whatever joins them."""
import threading
from lab import *

MPI = ("--hostfile /root/hosts --map-by node:OVERSUBSCRIBE --mca btl tcp,self --mca btl_tcp_if_include nic "
       "--prtemca oob_tcp_if_include nic ")
# MPI knows devices by names like mlx5_0, which udev changes.
OWN = "--mca pml ucx --mca osc ucx --mca opal_common_ucx_devices any --mca opal_common_ucx_tls any "
UCX = MPI + OWN


def verbs(l, slot=SLOT):
    """The name of a function's RDMA device, or nothing."""
    code, out = l.run(f"ls /sys/bus/pci/devices/{slot}/infiniband", check=False)
    return "" if code else out.strip()


def both(a, b, server, client, seconds=60):
    """Runs the two ends of a program, and gives what the client says."""
    got = {}
    t = threading.Thread(target=lambda: got.update(r=a.run(f"timeout {seconds} {server}", check=False, timeout=seconds + 10)))
    t.start()
    time.sleep(1)  # programs without a try again
    code, out = b.run(f"timeout {seconds} {client}", check=False, timeout=seconds + 10)
    t.join()
    assert (code, got["r"][0]) == (0, 0), f"{client}: exits {code} and {got['r'][0]}\n{out[-1500:]}\n{got['r'][1][-1500:]}"
    return out


def compiled(l, name, how):
    l.put(f"{HERE}/{name}.c", f"/root/{name}.c")
    l.out(how + f" -O2 -Wall -Werror -o /root/{name} /root/{name}.c" + (" -libverbs" if name == "rdma" else ""))


def contents(a, b, d, e, *ways, to="10.7.0.1"):
    """Everything between devices d and e, looked at byte by byte. A way is a GID, an MTU, pairs, rounds, and more words."""
    for way in ways:
        has(both(a, b, f"/root/rdma {d} {way}", f"/root/rdma {e} {way} to {to}"), "all right")


MANY = "ib_write_bw -q 16 -b"


def perftest(a, b, d, e, *more, options="", to="10.7.0.1"):
    for what in ("ib_send_bw", "ib_write_bw", "ib_read_bw", "ib_atomic_bw", "ib_send_bw -c UD -s 1024",
                 "ib_send_lat", "ib_write_lat", "ib_read_lat", "ib_atomic_lat", "ib_send_lat -e", *more):
        what += f" {options} -F -n 1000 -d "
        out = both(a, b, what + d, what + e + " " + to)
        print("ok", what, " ".join(re.findall(r"^ *\d+ +\d+ +[\d. ]+", out, re.M)[-1].split()), "load", os.getloadavg()[0], flush=True)


def hosts(a, b):
    """Has MPI start from either machine on both."""
    keys = ""
    for l, name in ((a, "one"), (b, "two")):
        compiled(l, "mpi", "mpicc")
        l.out(f"hostname {name}; printf '10.7.0.1\\n10.7.0.2\\n' >/root/hosts; "
              "ssh-keygen -q -t ed25519 -N '' -f /root/.ssh/id_ed25519; echo 'StrictHostKeyChecking no' >/root/.ssh/config")
        keys += l.out("cat /root/.ssh/id_ed25519.pub")
    for l in (a, b):
        l.out(f"echo '{keys}' >>/root/.ssh/authorized_keys")


def mpirun(l, how, seconds=60):
    # UCX may say "flush(remote) is not supported" there: without DevX it has no key for that, whatever the card.
    command = "export PRTE_ALLOW_RUN_AS_ROOT=1; timeout {} mpirun --allow-run-as-root {} 2>&1"
    return l.out(command.format(seconds, how), timeout=seconds + 10)


def ranks(l, n, device, program="/root/mpi", **settings):
    more = "".join(f"-x UCX_{k}={v} " for k, v in settings.items())
    return has(mpirun(l, f"-np {n} {UCX}-x UCX_NET_DEVICES={device}:1 {more}{program}"), f"all right with {n}")


def chosen(out):
    """Has UCX chosen the card's own transport? It says so with LOG_LEVEL=info."""
    between = set(re.findall(r"inter-node cfg#\d+ (.*)", out))
    assert between and all("rc_mlx5/" in x and not re.search("tcp|verbs", x) for x in between), f"it has chosen {between}"


def rates(out):
    return "; ".join(re.findall(r"^rate (.*)$", out, re.M)) + f"; load {os.getloadavg()[0]:.0f}"


def resent(l, device):
    return sum(map(int, l.out(f"cd /sys/class/infiniband/{device}/ports/1/hw_counters; cat packet_seq_err local_ack_timeout_err "
                              "implied_nak_seq_err").split()))


def late(a, b, work):
    """Has what a sends be 20 ms late, while something works."""
    least = lambda: float(re.search(r"= ([\d.]+)/", b.out("ping -c 5 -i 0.1 10.7.0.1"))[1])
    a.control("port/delay-frames", delay="20ms")
    assert 20 <= least() < 40
    work()
    a.control("port/delay-frames", delay="0s")
    assert least() < 20
