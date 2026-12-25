#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""The card's wire ends in a network card of QEMU's own, by "-netdev dgram"."""
from lab import *

with Lab(int(sys.argv[1]) if len(sys.argv) > 1 else 21061) as l:
    l.serve()
    end = lambda name, path: f"{name}.type=unix,{name}.path={path}"
    l.boot("-netdev", f"dgram,id=n1,{end('local', l.wire[3])},{end('remote', l.wire[1])}",
           "-device", "virtio-net-pci,netdev=n1,addr=0x7,mac=02:00:00:00:00:77,csum=off,guest_csum=off,host_tso4=off,guest_tso4=off,"
                      "host_tso6=off,guest_tso6=off,mrg_rxbuf=off")
    l.up()
    until(lambda: l.run(f"ls /sys/bus/pci/devices/{SLOT}/net", check=False)[0] == 0, 30, "the port")
    l.out("ip netns add far; ip link set $(ls -d /sys/bus/pci/devices/0000:00:07.0/virtio*/net/* | xargs basename) netns far name other; "
          "ip netns exec far sh -c 'ip addr add 10.7.0.2/24 dev other; ip link set other up; iperf3 -s -D'; "
          f"ip link set $(ls /sys/bus/pci/devices/{SLOT}/net) name nic; ip addr add 10.7.0.1/24 dev nic; ip link set nic up")
    until(lambda: l.run("ping -c 1 -W 1 10.7.0.2", check=False)[0] == 0, 20, "an answer")
    has(l.out("ping -c 20 -i 0.05 10.7.0.2"), " 0% packet loss")
    for options in ("", "-R"):
        r = moved(l, "-c 10.7.0.2 " + options)["bits_per_second"]
        print("ok TCP", options, f"{r / 1e9:.2f} Gbit/s", "load", os.getloadavg()[0], flush=True)
    assert not (c := complaints(l)), "\n".join(c)
    print("ok no complaints")
