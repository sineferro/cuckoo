#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""The other example: another family, an InfiniBand port that has no switch, and no virtual functions."""
from lab import *

with Lab(int(sys.argv[1]) if len(sys.argv) > 1 else 21041, card=HERE + "/../examples/connectx-8-infiniband.yaml") as l:
    l.wire = []
    l.start()
    has(l.out(f"lspci -nn -s {SLOT}"), r"\[0207\]", r"\[15b3:1023\]")
    has(l.out(f"lspci -vvvs {SLOT}"), "LnkCap:.*Speed 64GT/s, Width x16", r"\[SN\] Serial number: SIM0000002", "checksum good")
    has(l.out(f"mstvpd {SLOT}"), "SN: +SIM0000002")
    print("ok lspci and mstvpd")
    until(lambda: l.run("ibstat -p | grep .", check=False)[0] == 0, 20, "the driver")
    has(l.out("ibstat"), "CA type: MT4131", "Firmware version: 40.99.1000", "Node GUID: 0x0200000300008101", "State: Down",
        "Physical state: Polling", "Link layer: InfiniBand")
    print("ok a port, which is down")
    for _ in range(2):
        l.out("rmmod mlx5_ib mlx5_core && modprobe mlx5_ib")
        until(lambda: l.run("ibstat -p | grep .", check=False)[0] == 0, 20, "the driver")
    print("ok the driver again")
    has(l.out(f"mstflint -d {SLOT} q"), r"FW Version: +40.99.1000", r"PSID: +SIM0000000002", r"Base GUID: +0200000300008101")
    print("ok mstflint query")
    has(l.out(f"mstconfig -d {SLOT} q SRIOV_EN LINK_TYPE_P1"), r"SRIOV_EN +False\(0\)", r"LINK_TYPE_P1 +IB\(1\)")
    l.out(f"mstconfig -y -d {SLOT} set SRIOV_EN=1 NUM_OF_VFS=16")
    l.reboot()
    has(l.out(f"mstconfig -d {SLOT} q SRIOV_EN NUM_OF_VFS"), r"SRIOV_EN +True\(1\)", r"NUM_OF_VFS +16")
    assert l.status()["sriov"]["offeredVfs"] == 0, l.status()
    l.out(f"mstconfig -y -d {SLOT} set LINK_TYPE_P1=2")
    l.reboot()
    assert l.status()["sriov"]["offeredVfs"] == 16, l.status()
    until(lambda: l.run(f"test -e /sys/bus/pci/devices/{SLOT}/net", check=False)[0] == 0, 20, "an Ethernet port")
    print("ok settings, in force after a reboot, and virtual functions only of an Ethernet port")
    assert not (c := complaints(l)), "\n".join(c)
print("ok no complaints")
