#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""The example of a BlueField-3's network controller, from the host's side: the driver knows its number, and has a port of it. Its
firmware is another after a burn and a reboot."""
from lab import *

with Lab(int(sys.argv[1]) if len(sys.argv) > 1 else 21191, vfs=2, card=HERE + "/../examples/bluefield-3-ethernet.yaml") as l:
    l.start()
    has(l.out(f"lspci -nnk -s {SLOT}"), r"\[0200\]", "BlueField-3", r"\[15b3:a2dc\]", "Kernel driver in use: mlx5_core")
    has(l.out(f"lspci -vvvs {SLOT}"), "LnkSta:.*Speed 32GT/s, Width x16", r"\[SN\] Serial number: SIM0000004", "checksum good")
    print("ok lspci, and the driver has it")
    port = until(lambda: l.out(f"ls /sys/bus/pci/devices/{SLOT}/net", check=False).strip(), 20, "the port")
    has(l.out(f"ethtool -i {port}"), "driver: mlx5_core", r"firmware-version: 32.99.1000 \(SIM0000000003\)", "bus-info: " + SLOT)
    has(l.out(f"cat /sys/class/net/{port}/address"), "02:00:00:00:a2:01")
    print("ok its port")
    has(l.out(f"mstflint -d {SLOT} q"), r"FW Version: +32.99.1000", r"PSID: +SIM0000000003")
    print("ok mstflint query")
    l.image("firmware.bin", family="bluefield-3", psid="SIM0000000003", size=65536)
    l.image("chip.bin", family="connectx-7", psid="SIM0000000003", size=65536)
    code, said = l.run(f"mstflint -y -d {SLOT} -i chip.bin burn", check=False)
    assert code != 0 and "pending" not in l.status()["firmware"], said
    print("ok an image for another chip is refused")
    l.out(f"mstflint -y -d {SLOT} -i firmware.bin burn")
    has(l.out(f"mstflint -d {SLOT} q"), r"FW Version: +32.99.2000", r"FW Version\(Running\): +32.99.1000")
    l.reboot()
    assert "Running" not in has(l.out(f"mstflint -d {SLOT} q"), r"FW Version: +32.99.2000", r"PSID: +SIM0000000003")
    port = until(lambda: l.out(f"ls /sys/bus/pci/devices/{SLOT}/net", check=False).strip(), 20, "the port")
    has(l.out(f"ethtool -i {port}"), r"firmware-version: 32.99.2000 \(SIM0000000003\)")
    print("ok another firmware, burnt and running after a reboot")
    l.out(f"echo 1 > /sys/bus/pci/devices/{SLOT}/sriov_numvfs")
    has(l.out("lspci -nnk -s 01:00.1"), r"\[15b3:101e\]", "Kernel driver in use: mlx5_core")
    print("ok a virtual function")
    assert not (c := complaints(l)), "\n".join(c)
print("ok no complaints")
