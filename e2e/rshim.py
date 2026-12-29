#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""The function rshim of a BlueField-3 under the open driver: the console, the network and the boot of the card's own computer. The
script stands in for that computer. DEB may be Debian's package of the driver, for a disk that has it not."""
import binascii
import struct

from lab import *

CARD_FILE = HERE + "/../examples/bluefield-3-rshim.yaml"
DEV = "/dev/rshim0"
ARGUMENTS = "console=hvc0 quiet"
CONFIG = "NAME='of the push'\n"


class Server(Lab):
    """The server, with the function in a slot of its own, as QEMU has it."""

    def devices(self):
        return [*super().devices(), "-device", "pcie-root-port,id=slot1,chassis=2,slot=2,addr=0x7,x-speed=32,x-width=16",
                "-device", json.dumps(self.rshim()), "-device", "virtio-serial-pci,id=ports,addr=0x8"]

    def rshim(self):
        return {"driver": "vfio-user-pci", "id": "rshim", "bus": "slot1", "enable-migration": "on",
                "socket": {"type": "unix", "path": self.dir + "/card.sock.rshim"}}

    def misc(self, level=0):
        return self.out(f"echo DISPLAY_LEVEL {level} > {DEV}/misc && cat {DEV}/misc")

    def order(self, after, wait="20s"):
        text = self.ask("GET", f"computer/orders?after={after}&wait={wait}")
        return json.loads(text) if text else None

    def last(self):
        """The number of the last order, and whether the computer is to be held."""
        answer = json.loads(self.ask("GET", "computer/orders"))
        return answer["number"], answer.get("held", False)

    def push(self, stream, name):
        with open(f"{self.dir}/{name}", "wb") as f:
            f.write(stream)
        self.put(f"{self.dir}/{name}", f"/root/{name}")
        start = time.monotonic()
        self.out(f"cat /root/{name} > {DEV}/boot", timeout=600)
        return time.monotonic() - start


class Console:
    """The computer's end of the console. What comes is kept."""

    def __init__(self, path):
        self.sock = socket.socket(socket.AF_UNIX)
        self.sock.connect(path)
        self.came = b""
        threading.Thread(target=self.read, daemon=True).start()

    def read(self):
        while piece := self.sock.recv(4096):
            self.came += piece


class Peer:
    """The computer's end of the network, which is 192.168.100.2 and answers questions for that address and pings."""

    MAC = bytes.fromhex("020000000002")
    IP = bytes((192, 168, 100, 2))

    def __init__(self, base):
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_DGRAM)
        self.sock.bind(base + ".net-peer")
        self.to = base + ".net"
        threading.Thread(target=self.serve, daemon=True).start()

    def serve(self):
        while True:
            f = self.sock.recv(1 << 14)
            if answer := self.arp(f) or self.icmp(f):
                try:
                    self.sock.sendto(f[6:12] + self.MAC + answer, self.to)
                except OSError:  # the program is between two starts
                    pass

    def arp(self, f):
        if f[12:14] == b"\x08\x06" and f[20:22] == b"\0\1" and f[38:42] == self.IP:
            return f[12:20] + b"\0\2" + self.MAC + self.IP + f[22:32]

    def icmp(self, f):
        if f[12:14] == b"\x08\x00" and f[14] == 0x45 and f[23] == 1 and f[30:34] == self.IP and f[34] == 8:
            check = struct.unpack(">H", f[36:38])[0] + 0x800  # that of an answer, whose type is 0
            return f[12:26] + self.IP + f[26:30] + b"\0\0" + struct.pack(">H", (check & 0xffff) + (check >> 16)) + f[38:]


def installed(l, log, *lines):
    """Runs the driver's bfb-install with the image, as whoever starts the computer sees it. Once the script shows a first line the
    computer writes the others, until the script has ended. Gives its exit code and what it said."""
    ended, (number, _) = [], l.last()
    does = threading.Thread(target=lambda: ended.append(l.run(
        "bfb-install --bfb /root/image --config /root/bf.cfg --rshim rshim0", check=False, timeout=200)))
    does.start()
    while (order := l.order(number)) and order["order"] != "boot":
        number = order["number"]
    assert l.last() == (order["number"], True), "whoever asks anew is not told to hold the computer"
    for name in ("kernel", "initramfs"):
        l.ask("GET", f"computer/boot/{name}?number={order['number']}")
    assert l.last() == (order["number"], False)
    log.sendall(b"INFO installing\n")
    until(lambda: l.run("grep -q installing /tmp/bfb-install-rshim0.log", check=False)[0] == 0, 30, "the line")
    assert does.is_alive(), "the script did not wait"
    while does.is_alive():  # again and again, as it misses an error that it finds without a line of INFO
        log.sendall("".join(line + "\n" for line in lines).encode())
        does.join(2)
    return ended[0]


def another_card(l, c):
    """Has the card be another as whoever swaps it in the server's slot does, while its own computer runs. That one is told to let go
    by its orders, and starts again. Gives how long the server's side waited."""
    serial, mac = "SIM0000077", "02:00:00:00:77:01"
    heard, (number, _) = [], l.last()

    def follows():
        after = number
        for _ in range(2):
            order = l.order(after, "60s")
            heard.append(order["order"])
            after = order["number"]
            if order["order"] == "hold":
                c.qmp("quit")
                c.qemu.wait(PATIENCE)
            else:
                c.boot()
    for name in ("rshim", "card0"):
        l.qmp("device_del", id=name)
        l.qmp.wait(("DEVICE_DELETED", name))
    until(lambda: not l.status()["attached"] and not l.status()["computer"]["rshim"]["attached"], 10, "the server to let go")
    asks, start = threading.Thread(target=follows), time.monotonic()
    asks.start()

    def told():
        try:
            l.control("card/identity", serialNumber=serial, mac=mac)
            return True
        except RuntimeError as e:
            assert " 409 " in str(e), e
    assert not told(), "the card is another while its computer has it"
    until(told, 30, "the other card")
    took = time.monotonic() - start
    l.qmp("device_add", **l.device())
    l.qmp("device_add", **l.rshim())
    asks.join()
    assert heard == ["hold", "reset"], heard
    until(lambda: l.run(f"test -e /sys/bus/pci/devices/{SLOT}/net", check=False)[0] == 0, 60, "the port")
    has(l.out(f"lspci -vvs {SLOT}"), r"\[SN\] Serial number: " + serial)
    assert l.out(f"cat /sys/bus/pci/devices/{SLOT}/net/*/address").strip() == mac
    c.up()
    c.named()
    assert c.out("cat /sys/class/net/cable/address").strip() == "02:00:00:00:77:02"
    has(c.out("lspci -vvs 01:00.0"), r"\[SN\] Serial number: " + serial)
    assert not l.last()[1]
    order, _ = l.last()
    l.control("card/identity", serialNumber=serial)
    assert l.last() == (order, False), "the same card once more gives an order"
    return took


def stream(images, config=""):
    """A boot stream: images with their heads, and the text of a bf.cfg."""
    b = b""
    for n, (number, data) in enumerate(images):
        follow = sum(1 << i for i, _ in images[n + 1:])
        data += bytes(-len(data) % 8)
        length = len(images[n][1])
        b += struct.pack("<QII", 0x13026642 | 1 << 32 | 2 << 36 | 3 << 52 | number << 56, length, binascii.crc32(data))
        b += struct.pack("<Q", follow) + data
    return b + config.encode()


def attached(l):
    until(lambda: l.run(f"test -e {DEV}/misc", check=False)[0] == 0, 30, DEV)


def pings(l):
    l.out("ip addr replace 192.168.100.1/30 dev tmfifo_net0; ip link set tmfifo_net0 up")
    until(lambda: l.run("ping -c 1 -W 1 192.168.100.2", check=False)[0] == 0, 20, "an answer")
    return has(l.out("ping -c 20 -i 0.05 -s 1400 192.168.100.2"), " 0% packet loss")


with Server(int(sys.argv[1]) if len(sys.argv) > 1 else 22391, card=CARD_FILE) as l:
    l.start()
    base = l.dir + "/card.sock"
    has(l.out("lspci -nn -s 02:00.0"), r"\[0801\]: .*\[15b3:c2d4\]")
    if deb := os.environ.get("DEB"):
        l.put(deb, "/root/rshim.deb")
        l.out("apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq /root/rshim.deb", timeout=600)
    l.out("modprobe -a cuse tun && systemctl restart rshim")
    attached(l)
    has(l.misc(1), r"BOOT_MODE +1 ", r"DEV_INFO +BlueField-3\(", "OPN_STR +SIM-BF3-1R", r"UP_TIME +\d+\(s\)")
    assert l.status()["computer"]["rshim"]["attached"]
    print("ok the driver has it as", DEV, flush=True)

    c, peer = Console(base + ".console"), Peer(base)
    l.out(f"systemd-run -q --unit=line sh -c 'exec 3<>{DEV}/console; echo from the server >&3; head -n 1 <&3 > /root/line'")
    until(lambda: b"from the server\n" in c.came, 20, "the server's line")  # with which it has the console open
    c.sock.sendall(b"a line of the computer\n")
    until(lambda: l.out("cat /root/line") == "a line of the computer\n", 20, "the computer's line")
    print("ok text on the console, both ways", flush=True)
    pings(l)
    print("ok pings over tmfifo_net0", flush=True)

    kernel, initramfs = os.urandom(300001), os.urandom(500003)
    good = stream([(1, b"firmware"), (59, ARGUMENTS.encode()), (62, kernel), (63, initramfs)], CONFIG)
    number, held = l.last()
    assert not held
    assert l.order(number, "1s") is None
    heard = []
    asks = threading.Thread(target=lambda: heard.append(l.order(number)))
    asks.start()
    took = l.push(good, "good")
    asks.join()
    assert heard == [{"number": number + 1, "order": "hold"}], heard
    boot = l.order(number + 1)
    assert boot == {"number": number + 2, "order": "boot", "arguments": ARGUMENTS}, boot
    file = lambda name: l.ask("GET", f"computer/boot/{name}?number={boot['number']}")
    assert file("kernel") == kernel, "another kernel"
    got = file("initramfs")
    assert got.startswith(initramfs + bytes(1) + b"070701"), "another initramfs"
    with open(l.dir + "/bf.cpio", "wb") as f:
        f.write(got[len(initramfs) + 1:])
    l.put(l.dir + "/bf.cpio", "/root/bf.cpio")
    assert l.out("cpio -i --quiet --to-stdout etc/bf.cfg < /root/bf.cpio") == CONFIG
    has(l.misc(2), r"INFO\[MISC\]: the stream is whole")
    print(f"ok a push: hold, then boot with both files and a bf.cfg ({len(good) / took / 1e6:.2f} MB/s with the reset)", flush=True)

    broken = good[:-400000] + bytes(8) + good[-400000 + 8:]
    l.push(broken, "broken")
    until(lambda: not l.status()["computer"]["rshim"]["pushing"], 10, "the end of it")
    assert l.order(boot["number"]) == {"number": number + 3, "order": "hold"} and l.order(number + 3, "2s") is None
    assert l.last() == (number + 3, True)
    has(l.status()["computer"]["rshim"]["refused"], "checksum")
    has(l.misc(2), r"ERR\[MISC\]: CRITICAL ERROR: the stream is refused: .*checksum")
    print("ok a broken one: hold, and the reason", flush=True)

    l.out(f"echo SW_RESET 1 > {DEV}/misc")
    assert l.order(number + 3) == {"number": number + 4, "order": "reset"}
    assert l.last() == (number + 4, False)
    print("ok a reset from the disk", flush=True)

    before = l.out("pidof rshim")
    l.snapshot()
    until(lambda: l.status()["computer"]["rshim"]["attached"], 10, "the machine")
    c = Console(base + ".console")
    pings(l)
    has(l.misc(1), "OPN_STR +SIM-BF3-1R")
    assert l.out("pidof rshim") == before, "the driver has started again"
    first, held = l.last()
    assert first > number + 4 and not held and l.order(number + 4) == {"number": first}, "there is an order"
    print("ok a snapshot, over which the driver goes on", flush=True)

    l.out(f"systemd-run -q --unit=push sh -c 'cat /root/good /root/good /root/good > {DEV}/boot'")
    until(lambda: l.status()["computer"]["rshim"]["pushedBytes"] > 100000, 30, "the push")
    l.snapshot()
    second, held = l.last()
    assert second > first and held and l.order(first) == {"number": second, "order": "hold"}
    has(l.status()["computer"]["rshim"]["refused"], "snapshot")
    until(lambda: l.run("systemctl is-active push", check=False)[1].strip() != "active", 60, "the driver's end of it")
    assert l.last() == (second, True)
    l.push(good, "good")
    assert l.order(second + 1)["order"] == "boot"
    print("ok a snapshot in a push, which is refused, and the next", flush=True)

    l.snapshot()
    third, held = l.last()
    assert held and l.order(second + 2) == {"number": third, "order": "hold"}
    has(l.status()["computer"]["rshim"]["refused"], "snapshot")
    print("ok a snapshot before anybody has got the files, which are lost", flush=True)

    with open(l.dir + "/bf.cfg", "w") as f:
        f.write(CONFIG)
    with open(l.dir + "/image", "wb") as f:
        f.write(good[:-len(CONFIG)])
    for name in ("bf.cfg", "image"):
        l.put(f"{l.dir}/{name}", "/root/" + name)
    log = socket.socket(socket.AF_UNIX)
    log.connect(base + ".log")
    code, said = installed(l, log, "INFO DPU is ready")
    assert code == 0, said
    has(said, r"INFO\[MISC\]: installing", r"INFO\[MISC\]: DPU is ready", "'pv' command not found")
    print("ok bfb-install, which ends by the computer's word", flush=True)
    code, said = installed(l, log, "INFO verifying", "ERR CRITICAL ERROR: no disk")
    assert code == 0, said
    has(said, r"ERR\[MISC\]: CRITICAL ERROR: no disk")
    print("ok bfb-install shows an error of the computer's, and ends with 0 as well", flush=True)
    log.close()

    number, _ = l.last()
    code, said = l.run("bfb-install --bfb /root/broken --rshim rshim0", check=False, timeout=60)
    assert code == 0, (code, said)  # 124 is of one that does not end
    has(said, r"INFO\[MISC\]: the stream is over", r"ERR\[MISC\]: CRITICAL ERROR: the stream is refused: .*checksum")
    assert l.last() == (number + 1, True)
    print("ok bfb-install with a damaged image, which says why and ends", flush=True)

    l.qmp("chardev-add", id="log", backend={"type": "socket", "data": {
        "addr": {"type": "unix", "data": {"path": base + ".log"}}, "server": False}})
    l.qmp("device_add", driver="virtserialport", id="log0", chardev="log", name="log", bus="ports.0")
    until(lambda: l.run("test -e /dev/virtio-ports/log", check=False)[0] == 0, 20, "the port")
    l.out("echo WARN by a port > /dev/virtio-ports/log")
    until(lambda: re.search(r"WARN\[MISC\]: by a port", l.misc(2)), 20, "its line")
    print("ok a line by a serial port of QEMU's", flush=True)
    third, _ = l.last()

    odd = complaints(l, "a stream is refused|mlxbf|function=rshim")
    assert not odd, odd  # after a loss of power there are, of the network card's driver

    l.out(f"systemd-run -q --unit=lost sh -c 'cat /root/good /root/good /root/good > {DEV}/boot'")
    until(lambda: (r := l.status()["computer"]["rshim"])["pushing"] and r["pushedBytes"] > 100000, 30, "the push")
    l.ask("POST", "card/power-cycle")
    assert l.order(third + 1) == {"number": third + 2, "order": "reset"} and l.last() == (third + 2, False)
    until(lambda: l.run("systemctl is-active lost", check=False)[1].strip() != "active", 60, "the driver's end of it")
    l.push(good, "good")
    assert l.order(third + 3)["order"] == "boot"
    print("ok a loss of power in a push, which the driver gets over, and the next", flush=True)

    before = l.out("cat /proc/sys/kernel/random/boot_id")
    gone = lambda: int(l.out("dmesg | grep -c 'mlx5.*PCI slot is unavailable' || true"))
    seen = gone()
    l.out(f"systemd-run -q --unit=end sh -c 'cat /root/good /root/good /root/good > {DEV}/boot'")
    until(lambda: (r := l.status()["computer"]["rshim"])["pushing"] and r["pushedBytes"] > 100000, 30, "the push")
    stop(l.server)
    assert l.server.returncode == 0, l.server.returncode
    until(lambda: l.run("true", check=False)[0] == 0, 30, "the guest")  # which stands still while QEMU waits for an answer
    l.serve()
    until(lambda: gone() > seen, 30, "the driver's word")  # before which it waits a minute for an answer if its card is taken
    for name in ("rshim", "card0"):
        l.qmp("device_del", id=name)
        l.qmp.wait(("DEVICE_DELETED", name))
    l.qmp("device_add", **l.device())
    l.qmp("device_add", **l.rshim())
    l.out("systemctl restart rshim")
    attached(l)
    assert not l.last()[1], "a new program knows of a hold"
    number, _ = l.last()
    l.push(good, "good")
    assert l.order(number + 1)["order"] == "boot"
    assert l.out("cat /proc/sys/kernel/random/boot_id") == before
    print("ok the card's end in a push, which the server outlasts, and a new one in its place", flush=True)

    l.out(f"systemd-run -q --unit=off sh -c 'cat /root/good /root/good /root/good > {DEV}/boot'")
    until(lambda: (r := l.status()["computer"]["rshim"])["pushing"] and r["pushedBytes"] > 100000, 30, "the push")
    l.qmp("quit")
    l.qemu.wait(PATIENCE)
    until(lambda: not l.status()["computer"]["rshim"]["attached"], 10, "the server's end")
    number, held = l.last()
    assert held
    l.boot()
    l.up()
    l.out("modprobe -a cuse tun && systemctl restart rshim")
    attached(l)
    assert l.last() == (number, True) and l.order(number, "1s") is None, "a server that starts ends the hold"
    has(l.status()["computer"]["rshim"]["refused"], "machine has gone")
    has(l.misc(2), r"BOOT_MODE +0 ", r"ERR\[MISC\]: CRITICAL ERROR: the stream is refused: .*machine has gone")
    l.push(good, "good")
    assert l.order(number + 1)["order"] == "boot"
    print("ok a server that is switched off in a push and on again: the computer is held until the next", flush=True)

    for name in ("kernel", "initramfs"):
        l.ask("GET", f"computer/boot/{name}?number={l.last()[0]}")
    with Computer(l.port + 1, l) as c:
        c.boot()
        c.up()
        print(f"ok another card while its computer runs, which lets go and starts again ({another_card(l, c):.1f} s)", flush=True)
