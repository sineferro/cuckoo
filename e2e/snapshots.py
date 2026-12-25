#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Ten snapshots in a chain, under a loop that sets settings and reads them back. Machine and server are new after each."""
from lab import *

LOOP = f"""
n=0
while [ ! -e /root/stop ]; do
    n=$((n + 1))
    v=$((n % 8 + 1))
    mstconfig -y -d {SLOT} set NUM_OF_VFS=$v >/root/last 2>&1 || {{ echo "set $n"; cat /root/last; exit 1; }}
    mstconfig -d {SLOT} q NUM_OF_VFS >/root/last 2>&1 || {{ echo "query $n"; cat /root/last; exit 1; }}
    grep -qE "NUM_OF_VFS +$v " /root/last || {{ echo "wrong $n"; cat /root/last; exit 1; }}
    mstvpd {SLOT} | grep -q SIM0000001 || {{ echo "vpd $n"; exit 1; }}
    echo $n >/root/rounds
done
"""

with Lab(int(sys.argv[1]) if len(sys.argv) > 1 else 20931) as l:
    l.start()
    with open(l.dir + "/loop.sh", "w") as f:
        f.write(LOOP)
    l.put(l.dir + "/loop.sh", "/root/loop.sh")
    l.out("rm -f /root/rounds; systemd-run -q --unit=rounds -p RemainAfterExit=yes bash /root/loop.sh")
    rounds = lambda: int(l.run("cat /root/rounds", check=False)[1].strip() or 0) if l.run("test -s /root/rounds", check=False)[0] == 0 else 0
    until(lambda: rounds() > 0, 60, "the first round")
    for n in range(1, 11):
        before = rounds()
        l.snapshot()
        until(lambda: rounds() > before + 1, 60, "rounds after a snapshot")
        print("ok snapshot", n, "at round", rounds(), flush=True)
    l.out("touch /root/stop")
    until(lambda: "active (exited)" in l.run("systemctl status rounds", check=False)[1], 60, "the loop's end")
    out = l.out("systemctl show -p ExecMainStatus,Result rounds; journalctl -u rounds -o cat")
    has(out, "ExecMainStatus=0", "Result=success")
    print("ok", rounds(), "rounds without an error")
