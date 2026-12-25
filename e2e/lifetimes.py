#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""The card is unplugged and plugged in five times, its function is reset, and it has virtual functions."""
from lab import *

port = int(sys.argv[1]) if len(sys.argv) > 1 else 20921

with Lab(port) as l:
    l.start()
    for n in range(1, 6):
        # What is set before the card goes is in force when it comes back, for it was without power.
        l.out(f"mstconfig -y -d {SLOT} set NUM_OF_VFS={n}")
        l.qmp("device_del", id="card0")
        l.qmp.wait(("DEVICE_DELETED", "card0"))
        until(lambda: l.run(f"test -e /sys/bus/pci/devices/{SLOT}", check=False)[0] == 1, 20, "the card to go")
        until(lambda: not l.status()["attached"], 10, "the server to see it")
        l.qmp("device_add", **l.device())
        until(lambda: l.run(f"test -e /sys/bus/pci/devices/{SLOT}", check=False)[0] == 0, 20, "the card to come")
        assert l.status()["sriov"]["offeredVfs"] == n, l.status()
        has(l.out(f"mstvpd {SLOT}"), "SIM0000001")
        print("ok unplugged and plugged in,", n, flush=True)

    l.out(f"mstconfig -y -d {SLOT} set NUM_OF_VFS=7")
    l.out(f"grep -q flr /sys/bus/pci/devices/{SLOT}/reset_method && echo flr >/sys/bus/pci/devices/{SLOT}/reset_method "
          f"&& echo 1 >/sys/bus/pci/devices/{SLOT}/reset")
    assert l.status()["sriov"]["offeredVfs"] == 5, l.status()
    has(l.out(f"mstvpd {SLOT}"), "SIM0000001")
    print("ok a reset of the function leaves settings alone")

with Lab(port, vfs=2) as l:
    l.start()
    has(l.out(f"lspci -vvvs {SLOT}"), "SR-IOV", r"Total VFs: 2, Number of VFs: 0", "Device ID: 101e")
    print("ok lspci shows SR-IOV")
    l.out(f"echo 2 >/sys/bus/pci/devices/{SLOT}/sriov_numvfs", timeout=60)
    out = l.out("lspci -nn -s 01:")
    assert out.count("[15b3:101e]") == 2, out
    has(l.out("lspci -vvvs 01:00.1"), "Virtual Function", "size=2M", "Count=64", "Speed 32GT/s, Width x16")
    l.snapshot()
    # All but the line of the gateway's counter, which each read moves on.
    config = "for n in 0 1 2; do hexdump -vC /sys/bus/pci/devices/0000:01:00.$n/config | grep -v ^000000c0; done"
    before = l.out(config)
    l.snapshot()
    assert l.out(config) == before and before.count("\n") > 700, before
    has(l.out("lspci -vvvs 01:00.2"), "Virtual Function", "size=2M", "Count=64")
    has(l.out(f"mstvpd {SLOT}"), "SIM0000001")
    print("ok a snapshot with them")
    l.out(f"echo 0 >/sys/bus/pci/devices/{SLOT}/sriov_numvfs")
    assert "101e" not in l.out("lspci -nn -s 01:")
    print("ok two virtual functions come and go")
