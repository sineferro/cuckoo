#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""A device that is listed and does nothing, the example of a GPU: what the guest lists, a driver that finds nothing, each fault."""
from lab import *

EXAMPLE = HERE + "/../examples/listed-gpu.yaml"
SYSFS = f"/sys/bus/pci/devices/{SLOT}/"


def resident(p):
    """The memory in MiB that a process has of its own."""
    with open(f"/proc/{p.pid}/status") as f:
        return int(re.search(r"RssAnon:\s+(\d+)", f.read())[1]) >> 10


with Lab(int(sys.argv[1]) if len(sys.argv) > 1 else 21091) as l:
    l.flash = l.wire = []
    l.card = l.dir + "/gpu.yaml"
    with open(EXAMPLE) as f, open(l.card, "w") as to:  # in a slot of eight lanes
        to.write(f.read().replace("  memory:", "  link: {width: 8}\n  memory:"))
    l.start()
    show = lambda: l.out(f"lspci -vvvs {SLOT}")
    read = lambda name: l.out("cat " + SYSFS + name).strip()

    has(l.out(f"lspci -nn -s {SLOT}"), r"3D controller \[0302\].*\[10de:2330\] \(rev 01\)")
    has(show(), r"LnkCap:.*Speed 32GT/s, Width x16", r"LnkSta:\s+Speed 32GT/s, Width x8 \(downgraded\)", "Part number: SIM-GPU",
        r"\[SN\] Serial number: SIM0000003", "checksum good", "Device Serial Number 02-00-00-03-00-00-91-01",
        r"Region 0: Memory at [0-9a-f]+ \(32-bit, non-prefetchable\).*size=16M",
        r"Region 1: Memory at [0-9a-f]+ \(64-bit, prefetchable\).*size=64G", r"Region 3: .*size=32M")
    assert (read("current_link_width"), read("max_link_width"), read("class")) == ("8", "16", "0x030200")
    print("ok lspci and sysfs, with 64 GiB in a machine of 1.5")
    has(l.out("lshw -quiet -class display"), "UNCLAIMED", "description: 3D controller", "bus info: pci@" + SLOT)
    print("ok lshw")
    for name, p in (("cuckoo", l.server), ("QEMU", l.qemu)):
        assert resident(p) < 512, f"{name} has {resident(p)} MiB"
    print("ok nothing of the ranges is in this computer's memory")

    code, out = l.run(f"modprobe -r nouveau; dmesg -C; modprobe nouveau; dmesg; readlink {SYSFS}driver", check=False)
    has(out, "unknown chipset")
    assert code != 0, out  # no driver has it
    print("ok a driver that looks at the device, and leaves it alone")

    l.control("card/link", speed="8GT/s", width=4)
    has(show(), r"LnkSta:\s+Speed 8GT/s \(downgraded\), Width x4 \(downgraded\)")
    assert read("current_link_width") == "4"
    l.control("card/link")
    has(show(), r"LnkSta:\s+Speed 32GT/s, Width x8")
    print("ok a degraded link, and its repair")

    l.control("card/error", error="completion-timeout")
    has(show(), r"NonFatalErr\+ FatalErr-", r"UESta:.*CmpltTO\+")
    l.out(f"setpci -s {SLOT} ECAP_AER+4.l=ffffffff CAP_EXP+a.w=000f")
    has(show(), r"NonFatalErr- FatalErr-", r"UESta:.*CmpltTO-")
    print("ok an error, and its clearing")

    l.control("card/link", width=4)
    l.control("card/error", error="bad-tlp")
    l.snapshot()
    has(show(), r"Width x4 \(downgraded\)", r"CESta:.*BadTLP\+")
    l.control("card/link")
    print("ok a snapshot")

    l.control("card/fall-off")
    has(show(), "Unknown header type 7f")
    assert l.out(f"setpci -s {SLOT} 0.l") == "ffffffff\n"
    l.control("card/power-cycle")
    l.reboot()
    has(show(), r"Width x8", "Region 1: Memory at.*size=64G")
    print("ok off the bus, and back with its power")

    l.qmp("device_del", id="card0")
    l.qmp.wait(("DEVICE_DELETED", "card0"))
    assert l.run("test -e " + SYSFS, check=False)[0] != 0
    until(lambda: not l.status()["attached"], 10, "the machine to let go")
    l.qmp("device_add", **l.device())
    until(lambda: l.run(f"test -e {SYSFS}", check=False)[0] == 0, 20, "the device")
    has(show(), r"Region 1: Memory at [0-9a-f]+ \(64-bit, prefetchable\).*size=64G")
    print("ok unplugged, and plugged in")
    assert not (c := complaints(l)), "\n".join(c)
print("ok no complaints")
