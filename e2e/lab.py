# SPDX-License-Identifier: Apache-2.0
"""A virtual machine with the simulated card in its slot. See README.md for what the environment has to give."""
import http.client, json, os, re, shutil, signal, socket, subprocess, sys, tempfile, threading, time

HERE = os.path.dirname(os.path.abspath(__file__))
QEMU, DISK, KEY = (os.environ[n] for n in ("QEMU", "DISK", "KEY"))  # an installation, a guest's disk, its key
CARD = os.environ.get("CARD", HERE + "/../bin/cuckoo")
EXAMPLE = HERE + "/../examples/connectx-7-ethernet.yaml"
SLOT = "0000:01:00.0"
PATIENCE = 20  # seconds for a program to be ready, or to end: one that hangs there has failed

signal.signal(signal.SIGTERM, lambda *_: sys.exit("stopped"))


class Qmp:
    def __init__(self, path):
        self.sock = socket.socket(socket.AF_UNIX)
        until(lambda: self.try_connect(path), 20, "QMP")
        self.lines, self.events = self.sock.makefile("r"), []
        json.loads(self.lines.readline())
        self("qmp_capabilities")

    def try_connect(self, path):
        try:
            self.sock.connect(path)
            return True
        except OSError:
            return False

    def __call__(self, execute, **arguments):
        self.sock.sendall((json.dumps({"execute": execute, "arguments": arguments}) + "\n").encode())
        while True:
            answer = json.loads(self.lines.readline() or '{"error": {"desc": "QEMU has gone"}}')
            if "event" in answer:
                self.events.append(answer)
            elif "error" in answer:
                raise RuntimeError(execute + ": " + answer["error"]["desc"])
            else:
                return answer["return"]

    def wait(self, event, seconds=30):
        def seen():
            self("query-status")
            hits = [e for e in self.events if e["event"] == event[0] and e["data"].get("device") == event[1]]
            self.events = [e for e in self.events if e not in hits]
            return hits
        until(seen, seconds, str(event))


def until(done, seconds, what):
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        if got := done():
            return got
        time.sleep(0.05)
    raise TimeoutError(what)


class Lab:
    def __init__(self, port, vfs=0, card=EXAMPLE, accel="kvm", unit=()):
        self.dir = tempfile.mkdtemp(prefix="card-e2e-")
        self.port, self.vfs, self.card, self.accel, self.unit = port, vfs, card, accel, unit  # the last are options
        self.flash = ["--flash", self.dir + "/state"]
        self.wire = ["--wire", self.dir + "/wire", "--peer", self.dir + "/peer"]
        self.disk = self.dir + "/disk.qcow2"
        subprocess.run([QEMU + "/bin/qemu-img", "create", "-q", "-f", "qcow2", "-b", DISK, "-F", "qcow2", self.disk], check=True)
        shutil.copy(QEMU + "/share/qemu/edk2-i386-vars.fd", self.dir + "/vars.fd")
        self.server = self.qemu = None

    def __enter__(self):
        return self

    def __exit__(self, *failure):
        well = False
        try:
            try:
                stop(self.qemu)
            finally:
                stop(self.server)
            well = not failure[0]
        finally:
            if well:
                shutil.rmtree(self.dir)
            else:
                print("logs are in", self.dir)

    def serve(self):
        with open(self.dir + "/card.log", "a") as log:
            self.server = subprocess.Popen(
                [CARD, "serve", "--verbose", "--card", self.card, *self.flash, "--socket", self.dir + "/card.sock",
                 "--listen", "unix:" + self.dir + "/control", *self.wire, *self.unit],
                stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=log, text=True)
        late = threading.Timer(PATIENCE, self.server.kill)
        late.start()
        ready = self.server.stdout.readline()  # the line that says that all sockets are there
        late.cancel()
        if not ready:
            raise RuntimeError("the card is not served: see " + self.dir + "/card.log")

    def device(self, n=0):
        d = {"driver": "vfio-user-pci", "id": f"card{n}", "bus": "slot0", "enable-migration": "on",
             "socket": {"type": "unix", "path": self.dir + "/card.sock" + (f".vf{n}" if n else "")}}
        if self.vfs:
            d["addr"] = f"0x0.{n}"
        if n:
            d["sriov-pf"] = "card0"
        return d

    def devices(self):
        a = ["-device", "pcie-root-port,id=slot0,chassis=1,slot=1,addr=0x6,x-speed=32,x-width=16"]
        for n in [*range(1, self.vfs + 1), 0]:
            a += ["-device", json.dumps(self.device(n))]
        return a

    def boot(self, *more):
        qmp = self.dir + "/qmp"
        if os.path.exists(qmp):
            os.unlink(qmp)
        share = QEMU + "/share/qemu"
        a = [QEMU + "/bin/qemu-system-x86_64", "-L", share, "-machine", f"q35,accel={self.accel},memory-backend=m0",
             "-object", "memory-backend-memfd,id=m0,size=1536M,share=on", "-m", "1536", "-cpu", "max", "-smp", "2",
             "-nodefaults", "-no-user-config", "-display", "none",
             "-drive", f"if=pflash,unit=0,format=raw,readonly=on,file={share}/edk2-x86_64-code.fd",
             "-drive", f"if=pflash,unit=1,format=raw,file={self.dir}/vars.fd",
             "-drive", f"if=none,id=d0,format=qcow2,file={self.disk}", "-device", "nvme,drive=d0,serial=disk0,addr=0x11",
             "-netdev", f"user,id=n0,hostfwd=tcp:127.0.0.1:{self.port}-:22", "-device", "virtio-net-pci,netdev=n0,addr=0x5",
             "-device", "virtio-rng-pci,addr=0x1e",
             "-serial", f"file:{self.dir}/console.log", "-qmp", f"unix:{qmp},server=on,wait=off"]
        a += self.devices()
        with open(self.dir + "/qemu.log", "a") as log:
            self.qemu = subprocess.Popen(a + list(more), stdin=subprocess.DEVNULL, stdout=log, stderr=log)
        self.qmp = Qmp(qmp)

    def up(self):
        until(lambda: self.run("true", check=False, timeout=5)[0] == 0, 120, "the guest")
        return self

    def start(self):
        self.serve()
        self.boot()
        return self.up()

    def ssh(self, *more):
        return ["-i", KEY, "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "-o", "LogLevel=ERROR", *more]

    def run(self, command, check=True, timeout=120):
        a = ["ssh", *self.ssh("-p", str(self.port), "-o", "ConnectTimeout=3"), "root@127.0.0.1", command]
        try:
            r = subprocess.run(a, stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=timeout)
        except subprocess.TimeoutExpired:
            if check:
                raise
            return 124, ""
        out = r.stdout + r.stderr
        if check and r.returncode:
            raise RuntimeError(f"{command}: exit {r.returncode}\n{out[-3000:]}")
        return r.returncode, out

    def out(self, command, **k):
        return self.run(command, **k)[1]

    def put(self, path, to):
        subprocess.run(["scp", "-q", *self.ssh("-P", str(self.port)), path, "root@127.0.0.1:" + to], check=True)

    def reboot(self):
        before = self.out("cat /proc/sys/kernel/random/boot_id")
        self.run("systemctl reboot", check=False, timeout=20)
        until(lambda: (r := self.run("cat /proc/sys/kernel/random/boot_id", check=False, timeout=5))[0] == 0 and r[1] != before, 120, "reboot")

    def control(self, act, **body):
        """Has the card do an act of the operator API, such as port/down."""
        self.ask("POST", act, body)

    def status(self):
        return json.loads(self.ask("GET", "status"))

    def ask(self, method, path, body=None):
        c = http.client.HTTPConnection("cuckoo", timeout=30)
        c.sock = socket.socket(socket.AF_UNIX)
        try:
            c.sock.settimeout(c.timeout)
            c.sock.connect(self.dir + "/control")
            c.request(method, "/v0/" + path, None if body is None else json.dumps(body))
            answer = c.getresponse()
            text = answer.read()
        finally:
            c.close()
        if answer.status >= 300:
            raise RuntimeError(f"{path}: {answer.status} {text.decode()}")
        return text

    def image(self, name, **flags):
        path = f"{self.dir}/{name}"
        subprocess.run([CARD + "-mkimage", *(f"-{k}={v}" for k, v in flags.items()), path], check=True)
        self.put(path, "/root/" + name)

    def snapshot(self):
        """Saves the machine, ends it and the server, and has new ones go on. Gives the time without them."""
        file, start = self.dir + "/machine", time.monotonic()
        self.qmp("stop")
        self.qmp("migrate-set-parameters", **{"downtime-limit": 2000000})
        self.qmp("migrate", uri="file:" + file)
        self.migrated()
        self.qmp("quit")
        self.qemu.wait(PATIENCE)
        stop(self.server)
        self.serve()
        self.boot("-incoming", "file:" + file, "-S")
        self.migrated()
        self.qmp("cont")
        os.unlink(file)
        return time.monotonic() - start

    def migrated(self):
        def ended():
            s = self.qmp("query-migrate").get("status")
            if s in ("failed", "cancelled"):
                raise RuntimeError("migration " + s + ": " + str(self.qmp("query-migrate")))
            return s == "completed"
        until(ended, 60, "migration")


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


class Pair:
    """Two machines whose cards are joined, a at 10.7.0.1 and b at 10.7.0.2, both known as "nic"."""

    def __init__(self, port, **more):
        self.a = Lab(port, **more)
        self.b = Lab(port + 1, **more, unit=[
            "--serial-number", "SIM0000002", "--mac", "02:00:00:00:72:01", "--guid", "02:00:00:03:00:00:72:01"])
        self.b.wire = [self.a.wire[i] for i in (0, 3, 2, 1)]

    def __enter__(self):
        try:
            for l in (self.a, self.b):
                l.serve()
                l.boot()
            for l in (self.a, self.b):
                l.up()
                self.address(l)
            return self
        except BaseException:
            self.__exit__(*sys.exc_info())
            raise

    def __exit__(self, *failure):
        try:
            self.b.__exit__(*failure)
        finally:
            self.a.__exit__(*failure)

    def address(self, l, mtu=1500):
        until(lambda: l.run(f"test -e /sys/bus/pci/devices/{SLOT}/net", check=False)[0] == 0, 60, "the port")
        host = 1 if l is self.a else 2
        l.out(f"n=$(ls /sys/bus/pci/devices/{SLOT}/net); ip link set $n down; ip link set $n name nic; ip link set nic up mtu {mtu}; "
              f"ip addr replace 10.7.0.{host}/24 dev nic; ip addr replace fd07::{host}/64 dev nic nodad")
        until(lambda: "LOWER_UP" in l.out("ip link show nic"), 20, "the link")

    def recovers(self, l, before):
        """Waits for the driver to have set right what broke, and gives the port that it has made anew its name and addresses."""
        until(lambda: self.recoveries(l) > before, 120, "the driver's recovery")
        self.address(l)

    def recoveries(self, l):
        return int(l.out("dmesg | grep -c 'health recovery succeeded' || true"))

    def ping(self, more="-c 3 -i 0.1"):
        return has(self.a.out(f"ping {more} 10.7.0.2"), " 0% packet loss")


KNOWN = "|".join((  # what mlx5 says of a card that works
    "PTM is not supported by PCIe", "firmware version", "available PCIe bandwidth", "StrdRq", "renamed from", "Link (up|down)",
    r"E-Switch: (Total vports|(Enable|Disable|Unload vfs): mode|cleanup|(in|e)gress ACL is not supported by FW)",
    "Assigned random MAC", r"(enabling device|Module has invalid|Flow counters bulk query)",
    "CQ moderation is not supported",  # nor is it: the first completion after a driver's wish for one interrupts at once
    "invalid device_frequency_khz, aborting HW clock init",  # by which it says that there is no clock for PTP
    "Missing SyncE capability",  # for clocks that go by the wire
    r"Port: 1 Link (ACTIVE|DOWN)",  # that of RDMA, in newer kernels
    "Write combining is not supported",  # requests are taken from memory only, never from the bell's page
))
RECOVERY = (  # and of one that was reset, or whose firmware stopped, until it has set it right
    "Fatal error|health|resetting$|reset done$|handling bad device|teardown|error_sw_reset|slot_reset|vital counter|device state|nic_state|"
    "mlx5_wait_for_pages|cmd_status_err|health recovery succeeded"
)
# A call of vfio that is not needed, and a sysctl of this computer, which is not the card's.
REFUSED = "command=16 |the kernel lets few frames wait"


def complaints(l, also="nothing else"):
    """What the driver and those above it have said that is not expected, and what the card has refused."""
    out = l.out("dmesg | grep -E 'mlx5|infiniband|ib_[a-z]+|RDMA CMA|WARNING|BUG|Oops|csum|Call Trace' || true").splitlines()
    with open(l.dir + "/card.log") as f:
        log = [x.strip() for x in f if re.search("refused|level=(WARN|ERROR)", x)]
    return [x for x in out if not re.search(KNOWN + "|" + also, x)] + [x for x in log if not re.search(REFUSED + "|" + also, x)]


def moved(l, options, seconds=5, inside=""):
    """What iperf3 has moved. A loaded machine still does ten times the least; a queue that only timeouts wake does not do that."""
    r = json.loads(l.out(f"{inside} iperf3 -J -t {seconds} {options}", timeout=seconds + 60))["end"]
    s = r.get("sum_received") or r["sum"]
    assert s["bits_per_second"] > (2e7 if l.accel == "kvm" else 2e6), r
    return s


def counter(l, name, inside="", port="nic"):
    return int(re.search(rf"^ +{name}: (\d+)$", l.out(f"{inside} ethtool -S {port}"), re.M)[1])


def stop(p):
    if p and p.poll() is None:
        p.terminate()
        try:
            p.wait(PATIENCE)
        except subprocess.TimeoutExpired:
            p.kill()
            p.wait()
            raise


def has(text, *patterns):
    for p in patterns:
        assert re.search(p, text), f"no {p!r} in\n{text}"
    return text
