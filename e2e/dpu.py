#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""A BlueField-3 with a computer of its own, which is a second machine: what the server sends goes through that or past it."""
from lab import *

CARD_FILE = HERE + "/../examples/bluefield-3-dpu.yaml"


class Computer(Lab):
    """The card's own computer. The program that serves the card is the server's Lab's."""

    def __init__(self, port, server):
        super().__init__(port)
        self.of = server

    def serve(self):
        pass

    def devices(self):
        for slot, name in enumerate(("port", "server")):
            yield from ("-device", f"pcie-root-port,id=inner{slot},chassis={2 + slot},slot={2 + slot},addr={hex(7 + slot)}")
            yield from ("-device", json.dumps({
                "driver": "vfio-user-pci", "id": name, "bus": f"inner{slot}", "enable-migration": "on",
                "socket": {"type": "unix", "path": f"{self.of.dir}/card.sock.{name}"}}))

    def named(self):
        """Names the driver's ports by what is at them: the slots are found in their order."""
        for slot, name in (("01:00.0", "cable"), ("02:00.0", "host")):
            until(lambda: self.run(f"test -e /sys/bus/pci/devices/0000:{slot}/net", check=False)[0] == 0, 60, "a port")
            self.out(f"ip link set $(ls /sys/bus/pci/devices/0000:{slot}/net) down name {name}; ip link set {name} up")


class Server(Lab):
    """The server, with the cable's other end too: a card of QEMU's own, in a network namespace."""

    def far(self):
        end = lambda name, path: f"{name}.type=unix,{name}.path={path}"
        return ("-netdev", f"dgram,id=n1,{end('local', self.wire[3])},{end('remote', self.wire[1])}",
                "-device", "virtio-net-pci,netdev=n1,addr=0x9,mac=02:00:00:00:00:77")

    def named(self):
        until(lambda: self.run(f"test -e /sys/bus/pci/devices/{SLOT}/net", check=False)[0] == 0, 60, "the port")
        self.out(f"ip link set $(ls /sys/bus/pci/devices/{SLOT}/net) down name nic; ip addr add 10.7.0.1/24 dev nic; ip link set nic up; "
                 "ip netns add far; ip link set $(ls -d /sys/bus/pci/devices/0000:00:09.0/virtio*/net/* | xargs basename) netns far name other; "
                 "ip netns exec far sh -c 'ip addr add 10.7.0.2/24 dev other; ip link set other up; iperf3 -s -D'")

    def carrier(self):
        return self.out("cat /sys/class/net/nic/carrier").strip() == "1"

    def answered(self):
        return self.run("ping -c 1 -W 1 10.7.0.2", check=False)[0] == 0


def bridge(c):
    c.out("ip link add br0 type bridge; ip link set cable master br0; ip link set host master br0; ip link set br0 up")


def both_go_on(s, c):
    """Saves both machines, ends them and the card's program, and has new ones go on."""
    file = lambda l: l.dir + "/machine"
    for l in (s, c):
        l.qmp("stop")
    for l in (s, c):
        l.qmp("migrate-set-parameters", **{"downtime-limit": 2000000})
        l.qmp("migrate", uri="file:" + file(l))
        l.migrated()
        l.qmp("quit")
        l.qemu.wait(PATIENCE)
    stop(s.server)
    s.serve()
    s.boot("-incoming", "file:" + file(s), "-S", *s.far())
    c.boot("-incoming", "file:" + file(c), "-S")
    for l in (s, c):
        l.migrated()
    for l in (s, c):
        l.qmp("cont")


port = int(sys.argv[1]) if len(sys.argv) > 1 else 21291
with Server(port, card=CARD_FILE) as s, Computer(port + 1, s) as c:
    s.serve()
    s.boot(*s.far())
    c.boot()
    for l in (s, c):
        l.up()
        l.named()
    until(s.carrier, 20, "the server's link")
    assert not s.answered(), "the server is answered, and the computer passes nothing on"
    print("ok nothing goes past the computer by itself", flush=True)
    bridge(c)
    until(s.answered, 20, "an answer over the bridge")
    has(s.out("ping -c 20 -i 0.05 10.7.0.2"), " 0% packet loss")
    print("ok over its bridge", f"{moved(s, '-c 10.7.0.2')['bits_per_second'] / 1e9:.2f} Gbit/s", flush=True)

    c.out("nft add table bridge f; nft add chain bridge f c '{ type filter hook forward priority 0; }'; nft add rule bridge f c ip protocol icmp drop")
    assert not s.answered() and s.carrier(), "a rule of the computer's"
    c.out("nft delete table bridge f")
    until(s.answered, 20, "an answer without the rule")
    print("ok a rule there, of which the server sees nothing", flush=True)

    both_go_on(s, c)
    until(s.answered, 30, "an answer after a snapshot")
    print("ok a snapshot of both", flush=True)

    c.qmp("stop")
    time.sleep(1)
    assert s.carrier() and not s.answered(), "the computer hangs"
    c.qmp("cont")
    until(s.answered, 20, "an answer after it hung")
    c.reboot()
    assert s.carrier() and not s.answered(), "the computer was started again, and has no bridge yet"
    c.named()
    bridge(c)
    until(s.answered, 20, "an answer after its reboot")
    s.out("systemd-run -q --unit=busy ping -f -i 0.001 10.7.0.2")  # which is not to hide it
    stop(c.qemu)
    until(lambda: not s.carrier(), 20, "the server's link to go down with the computer")
    s.out("systemctl stop busy")
    c.boot()
    c.up()
    c.named()
    bridge(c)
    until(s.answered, 30, "an answer after its start")
    print("ok it hangs, is rebooted, and goes and comes", flush=True)

    has(c.out("mstconfig -d 01:00.0 q INTERNAL_CPU_MODEL INTERNAL_CPU_OFFLOAD_ENGINE"), r"MODEL +EMBEDDED_CPU\(1\)", r"ENGINE +ENABLED\(0\)")
    c.out("mstconfig -y -d 01:00.0 set INTERNAL_CPU_OFFLOAD_ENGINE=1")
    is_ = s.status()["computer"]
    assert (is_["mode"], is_["nextMode"]) == ("dpu", "nic"), is_
    assert s.answered(), "the mode has changed at once"
    s.reboot()
    s.named()
    until(s.answered, 20, "an answer in NIC mode")
    has(c.out("cat /sys/class/net/cable/carrier /sys/class/net/host/carrier"), "^0\n0\n")
    print("ok NIC mode, set by a tool there:", f"{moved(s, '-c 10.7.0.2')['bits_per_second'] / 1e9:.2f} Gbit/s", flush=True)
    s.control("card/mode", mode="dpu")
    has(s.out(f"mstconfig -d {SLOT} -e q INTERNAL_CPU_OFFLOAD_ENGINE"), r"DISABLED\(1\) +ENABLED\(0\)")
    s.reboot()
    assert s.status()["computer"]["mode"] == "nic", "the mode has changed, and no tool has asked for the firmware's start"
    s.control("card/power-cycle")
    assert s.status()["computer"]["mode"] == "dpu", s.status()["computer"]
    s.reboot()
    s.named()
    c.reboot()
    c.named()
    bridge(c)
    has(c.out("cat /sys/class/net/cable/carrier /sys/class/net/host/carrier"), "^1\n1\n")
    until(s.answered, 20, "an answer in DPU mode again")
    print("ok DPU mode, set by the operator and brought in by a power cycle", flush=True)
    for l in (s, c):
        found = l.out("dmesg | grep -E 'mlx5|WARNING|BUG|Oops|Call Trace' || true").splitlines()
        bad = [x for x in found if not re.search(KNOWN + "|" + RECOVERY + "|entered |S-tagged traffic", x)]
        assert not bad, "\n".join(bad)
    print("ok no complaints")
