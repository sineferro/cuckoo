#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""One fault of each kind, as the guest sees it."""
from lab import *

with Lab(int(sys.argv[1]) if len(sys.argv) > 1 else 20941) as l:
    l.start()
    show = lambda: l.out(f"lspci -vvvs {SLOT}")

    l.control("card/link", speed="8GT/s", width=8)
    has(show(), r"LnkSta:\s+Speed 8GT/s \(downgraded\), Width x8 \(downgraded\)")
    assert l.out(f"cat /sys/bus/pci/devices/{SLOT}/current_link_width") == "8\n"
    l.control("card/link")
    has(show(), r"LnkSta:\s+Speed 32GT/s, Width x16")
    print("ok a degraded link, and its repair")

    l.control("card/error", error="bad-tlp")
    has(show(), "CorrErr\\+ NonFatalErr-", r"CESta:.*BadTLP\+")
    l.control("card/error", error="completion-timeout")
    has(show(), "NonFatalErr\\+ FatalErr-", r"UESta:.*CmpltTO\+", "First Error Pointer: 0e")
    l.out(f"setpci -s {SLOT} ECAP_AER+4.l=ffffffff ECAP_AER+10.l=ffffffff CAP_EXP+a.w=000f")
    has(show(), "CorrErr- NonFatalErr- FatalErr-", r"CESta:.*BadTLP-", r"UESta:.*CmpltTO-")
    print("ok a correctable and an uncorrectable error, and their clearing")

    l.image("new.bin", size=65536)
    l.control("flash/fail", bytes=30000)
    code, out = l.run(f"mstflint -y -d {SLOT} -i new.bin b", check=False)
    assert code != 0 and "pending" not in l.status()["firmware"], out
    print("a failed burn says:", out.replace("\b", "").strip().splitlines()[-1])
    code, out = l.run(f"mstconfig -y -d {SLOT} set NUM_OF_VFS=3", check=False)
    assert code != 0, out
    print("a failed setting says:", out.strip().splitlines()[-1])
    l.control("flash/restore")
    l.out(f"mstflint -y -d {SLOT} -i new.bin b")
    assert l.status()["firmware"]["pending"] == "28.99.2000"
    print("ok a flash that does not write, and one that does again")

    l.control("card/fall-off")
    assert l.out(f"setpci -s {SLOT} CAP_EXP+12.w 0.l 2>&1; hexdump -n 4 -e '\"%08x\"' /sys/bus/pci/devices/{SLOT}/config").count("ffff") >= 1
    code, out = l.run(f"mstflint -d {SLOT} q", check=False)
    assert code != 0, out
    print("a card that fell off says:", out.strip().splitlines()[-1])
    l.control("card/power-cycle")
    l.reboot()
    has(l.out(f"mstflint -d {SLOT} q"), "28.99.2000")
    print("ok off the bus, and back with its power")
