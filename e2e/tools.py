#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""The tools of a distribution on the card: lspci, mstvpd, mstflint and mstconfig, over reboots and a new start of the machine."""
from lab import *


def check(l, name, ok, seen):
    if not ok:
        raise AssertionError(name + "\n" + str(seen))
    print("ok", name, flush=True)


def versions(l):
    out = l.out(f"mstflint -d {SLOT} q")
    find = lambda name: (re.search(rf"^{re.escape(name)}: +(\S+)$", out, re.M) or [None, None])[1]
    return find("FW Version"), find("FW Version(Running)")


def config(l, name):
    """The default, current and next value of a setting."""
    row = re.search(rf"^\*? +{name} +(\S+) +(\S+) +(\S+)", l.out(f"mstconfig -d {SLOT} -e q {name}"), re.M)
    return row.groups() if row else None


with Lab(int(sys.argv[1]) if len(sys.argv) > 1 else 20911) as l:
    l.start()
    out = l.out(f"lspci -vvvs {SLOT}")
    for p in ("ConnectX-7", "Speed 32GT/s, Width x16", r"\[SN\] Serial number: SIM0000001", "checksum good", "Count=64", "Vendor Specific",
              "Advanced Error Reporting", "Device Serial Number 02-00-00-03-00-00-71-01"):
        check(l, "lspci: " + p, re.search(p, out), out)
    check(l, "the driver is at work", "driver in use: mlx5_core" in l.out(f"lspci -ks {SLOT}"), out)

    out = l.out(f"mstvpd {SLOT}")
    check(l, "mstvpd", has(out, r"PN: +SIM-CX7-1E", r"SN: +SIM0000001", r"V0: +PCIeGen5 x16"), out)

    out = l.out(f"mstflint -d {SLOT} q full")
    check(l, "mstflint query", has(out, r"PSID: +SIM0000000001", r"Base MAC: +020000007101", "secure-fw", "PCIe 5.0 x16"), out)
    check(l, "the version it runs", versions(l) == ("28.99.1000", None), versions(l))

    out = l.out(f"mstconfig -d {SLOT} q")
    check(l, "all settings", has(out, r"SRIOV_EN +True\(1\)", r"LINK_TYPE_P1 +ETH\(2\)") and "-E-" not in out, out)
    check(l, "a setting", config(l, "NUM_OF_VFS") == ("2", "2", "2"), config(l, "NUM_OF_VFS"))
    l.out(f"mstconfig -y -d {SLOT} set NUM_OF_VFS=4 KEEP_ETH_LINK_UP_P1=1")
    check(l, "set, and not in force", config(l, "NUM_OF_VFS") == ("2", "2", "4"), config(l, "NUM_OF_VFS"))
    code, out = l.run(f"mstconfig -y -d {SLOT} set NUM_OF_VFS=9", check=False)
    check(l, "more VFs than the card has are refused", code != 0 and config(l, "NUM_OF_VFS")[2] == "4", out)
    l.reboot()
    check(l, "in force after a reboot", config(l, "NUM_OF_VFS") == ("2", "4", "4"), config(l, "NUM_OF_VFS"))
    check(l, "the other one too", config(l, "KEEP_ETH_LINK_UP_P1")[1] == "True(1)", "")
    l.out(f"mstconfig -y -d {SLOT} reset")
    check(l, "reset, and not in force", config(l, "NUM_OF_VFS") == ("2", "4", "2"), config(l, "NUM_OF_VFS"))
    l.reboot()
    check(l, "reset", config(l, "NUM_OF_VFS") == ("2", "2", "2"), config(l, "NUM_OF_VFS"))

    l.image("new.bin", size=65536)
    l.image("other.bin", size=65536, psid="SIM0000000009")
    code, out = l.run(f"mstflint -y -d {SLOT} -i other.bin b", check=False)
    check(l, "an image for another board is refused", code != 0 and "PSID" in out, out)
    l.out(f"mstflint -y -d {SLOT} -i new.bin b")
    check(l, "burnt, and not running", versions(l) == ("28.99.2000", "28.99.1000"), versions(l))
    l.reboot()
    check(l, "running after a reboot", versions(l) == ("28.99.2000", None), versions(l))
    out = l.out("dmesg | grep 'mlx5_core.*firmware version'")
    check(l, "the driver sees it", "28.99.2000" in out, out)

    l.image("newer.bin", size=65536, sub=3000)
    l.image("between.bin", size=65536, sub=2500)
    l.out(f"mstflint -y -d {SLOT} -i between.bin b")
    assert l.status()["firmware"]["pending"] == "28.99.2500", l.status()
    l.out(f"systemd-run -q --unit=burn mstflint -y -d {SLOT} -i /root/newer.bin b")
    # The new image goes to the place of the one that waits, which so is gone as soon as the first of it is written.
    until(lambda: "pending" not in l.status()["firmware"], 20, "the burn to begin")
    l.out("systemctl kill -s KILL burn")
    until(lambda: "Result=signal" in l.out("systemctl show -p Result burn"), 10, "the burn to end by that")
    l.reboot()  # the dead tool may have held the gateway's semaphore, which keeps out all others until a reset
    check(l, "a burn killed in the middle", versions(l) == ("28.99.2000", None), versions(l))
    code, out = l.run(f"mstflint -y -d {SLOT} -i newer.bin b", check=False)
    # Older tools free the lock of the dead one and go on; newer ones free it and give up.
    check(l, "the next one deals with its lock", code == 0 or "Device is busy" in out, out)
    l.out(f"mstflint -y -d {SLOT} -i newer.bin b")
    check(l, "the one after works", versions(l) == ("28.99.3000", "28.99.2000"), versions(l))

    l.out(f"mstconfig -y -d {SLOT} set LINK_TYPE_P1=1")
    l.run("poweroff", check=False)
    l.qemu.wait(60)
    l.server.kill()
    l.server.wait()
    l.wire = []  # the port is InfiniBand by the setting
    l.start()
    check(l, "all kept by a killed server", versions(l) == ("28.99.3000", None) and config(l, "LINK_TYPE_P1")[1] == "IB(1)", versions(l))
    out = l.out(f"lspci -ns {SLOT}")
    check(l, "InfiniBand by its class", "0207" in out, out)
