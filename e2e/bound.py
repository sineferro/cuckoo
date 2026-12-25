#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""What tools do to a card whose driver is at work: devlink, mstflint, mstconfig, a reset of the function, unplugging."""
from lab import *
import mfa2

port = int(sys.argv[1]) if len(sys.argv) > 1 else 21051
DEV = "pci/" + SLOT

with Pair(port) as p:
    a = p.a
    has(a.out(f"lspci -vvvks {SLOT}"), "Kernel driver in use: mlx5_core", "MSI-X: Enable\\+", r"SN\] Serial number: SIM0000001")
    has(a.out(f"mstconfig -d {SLOT} q"), r"LINK_TYPE_P1 +ETH\(2\)", r"NUM_OF_VFS +2")
    has(a.out(f"mstflint -d {SLOT} q"), r"FW Version: +28\.99\.1000", r"Base MAC: +020000007101")
    print("ok lspci, mstconfig, mstflint", flush=True)

    info = lambda: json.loads(a.out("devlink -j dev info " + DEV))["info"][DEV]["versions"]
    v = info()
    assert v["fixed"]["fw.psid"] == "SIM0000000001" and v["running"]["fw.version"] == v["stored"]["fw.version"] == "28.99.1000", v
    a.image("new.bin", size=65536)
    with open(a.dir + "/new.bin", "rb") as f, open(a.dir + "/new.mfa2", "wb") as out:
        out.write(mfa2.pack(f.read(), "SIM0000000001"))
    a.out("mkdir -p /lib/firmware")
    a.put(a.dir + "/new.mfa2", "/lib/firmware/new.mfa2")
    code, out = a.run(f"devlink dev flash {DEV} file new.mfa2", check=False)
    # The tool was once seen to give up on listening. The kernel is who flashes, and who knows.
    print("devlink says:", out.strip().splitlines()[-1], "exit", code, flush=True)
    until(lambda: "Firmware flash done" in a.out("dmesg"), 30, "the kernel to finish")
    v = info()
    assert (v["running"]["fw.version"], v["stored"]["fw.version"]) == ("28.99.1000", "28.99.2000"), v
    start = time.monotonic()
    code, out = a.run(f"devlink dev reload {DEV} action fw_activate", check=False)
    assert code != 0 and "requires reboot" in out and time.monotonic() - start < 3, out
    a.out(f"devlink dev reload {DEV}")
    p.address(a)
    p.ping()
    assert info()["running"]["fw.version"] == "28.99.1000"
    assert not (c := complaints(a, "mlxfw: (Initialize|Flashing component|Firmware flash done)")), "\n".join(c)  # which a reboot forgets
    a.reboot()
    p.address(a)
    v = info()
    assert v["running"]["fw.version"] == v["stored"]["fw.version"] == "28.99.2000", v
    print("ok devlink: info, flash, reload, and the new firmware after a reboot", flush=True)

    before = p.recoveries(a)
    a.out(f"echo flr >/sys/bus/pci/devices/{SLOT}/reset_method; echo 1 >/sys/bus/pci/devices/{SLOT}/reset")
    p.recovers(a, before)
    p.ping()
    print("ok a reset of the function, which the driver finds out about", flush=True)

    for n in range(1, 6):
        a.out("systemd-run -q ping -i 0.002 10.7.0.2")
        a.qmp("device_del", id="card0")
        a.qmp.wait(("DEVICE_DELETED", "card0"))
        until(lambda: not a.status()["attached"], 10, "the server to see it")
        a.qmp("device_add", **a.device())
        p.address(a)
        p.ping()
        print("ok unplugged and plugged in,", n, flush=True)
    assert not (c := complaints(a, RECOVERY)), "\n".join(c)
    print("ok no complaints")
