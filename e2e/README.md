# Checks in virtual machines

Each script starts its own machine with the card in it, and may run beside the others. `make e2e` runs all, one by one,
but leaves out `fabric.py` if there is no `SWITCH`, and says so. Each has a port of your computer's loopback for ssh, and the next
one for a second machine, or one is given as the argument. The environment has:

- `QEMU`: an installation of QEMU, with `bin` and `share` in it, that has virtual functions and migration for vfio-user: the
  unpacked archive of [qemu-build](https://github.com/sineferro/qemu-build/releases) `11.1.3-sineferro-5`, or a later
  release of that project.
- `DISK`: a qcow2 disk of a guest that boots by UEFI and has mstflint, pciutils, iproute2, ethtool, iperf3, tcpdump,
  python3 and an ssh server. `rdma.py` also needs rdma-core with its programs, rdmacm-utils, perftest, gcc, libibverbs-dev and
  the module `rdma_rxe`, and `ucx.py` OpenMPI and UCX's programs. It is not written to.
  `listed.py` needs lshw, and a kernel with nouveau: Debian's cloud kernels have it not.
  `dpu.py` needs nftables.
  `rshim.py` needs cpio, the modules `cuse` and `tun`, and Debian's package `rshim`. If the disk has not got that, `DEB` can be
  the package's file: the script installs it into the machine, which gets what that needs from Debian, and leaves the disk alone.
  `virtual.py` needs a kernel with `CONFIG_MLX5_ESWITCH`: Debian's cloud kernels have it not.
- `KEY`: an ssh key with which root may log in there.

`fabric.py` needs a switch that runs already, with a subnet manager such as OpenSM: flightpath with
`--data-listen` and a `--data-port` for each card is one.
`SWITCH` is its address, and `GUIDS` are those of two ports that it knows. `CABLE` may be a command that pulls the first one's
cable when it is given `out`, and puts it back with `in`. `PARTITION` may be a command that has the manager give both ports
partition 5 as their second one, with IP in it. `OTHER` may be a command that runs one in a machine whose InfiniBand is somebody
else's, such as pib, and has 10.7.0.3 for its IP. If the switch is in a network namespace, `CARD` can be a script that enters
it.

| Script | What |
| --- | --- |
| `tools.py` | lspci, mstvpd, mstflint and mstconfig: query, set, reset, burn, a burn that is killed, a server that is killed |
| `listed.py` | a listed device, the example of a GPU: lspci, lshw, a driver that finds nothing, each fault, a snapshot, unplugged and plugged in |
| `infiniband.py` | the ConnectX-8 example, whose port has no switch there |
| `bluefield.py` | the example of a BlueField-3's network controller: the driver knows it and has a port, a burn with a reboot, a virtual function |
| `dpu.py` | a BlueField-3 with a computer of its own, a second machine: nothing passes by itself, a bridge, a rule, a snapshot of both, hung, rebooted and gone, NIC mode and back |
| `rshim.py` | the server's way to that computer, under the open driver rshim: the console, a network, a push, a broken one, a reset, a snapshot, one in a push and one before the files are taken, the driver's bfb-install with what the computer says and with a damaged image, a loss of power, the card's end in a push with a new one in its place, a server that is switched off in a push, and another card in its slot while the card's own computer, a second machine, runs |
| `lifetimes.py` | unplugged and plugged in five times, a function reset, two virtual functions and a snapshot with them |
| `faults.py` | one fault of each kind |
| `snapshots.py` | ten snapshots in a chain while settings are written and read |
| `ethernet.py` | two machines joined: TCP and UDP, jumbo frames, VLANs, groups, small queues, five reloads of the driver, a reboot |
| `rdma.py` | two machines joined: the programs of rdma-core and perftest, `rdma.c` that looks at every byte, lost frames, snapshots, `rdma_rxe` |
| `fabric.py` | two machines with InfiniBand ports at a switch: a subnet manager, IP, the programs of `rdma.py` and MPI, a partition, a cable, snapshots, another InfiniBand |
| `ucx.py` | two machines joined: MPI over UCX, by its own choice and by each transport; virtual functions, lost frames, snapshots |
| `virtual.py` | two virtual functions in each of two machines: all to all, virtual links, a snapshot, a reset of one |
| `bound.py` | tools at a card whose driver is at work: devlink's info, flash and reload, a reset, unplugged and plugged in five times |
| `broken.py` | faults of the port and the firmware, and how the driver gets over them; one takes a minute |
| `limits.py` | more than the card has: frames and segments too long, other headers, switchdev, no bus, a reset above virtual functions |
| `cable.py` | the cable goes and comes ten times, and what `ip monitor`, `ethtool` and the counters have of that |
| `dgram.py` | the cable's other end is a network card of QEMU's own |
| `joined.py` | twenty snapshots in a chain of either of two machines, under counted pings and TCP whose data is checked |

The rates that are printed are measurements. They fail a check only far below what a loaded machine does (`moved` in `lab.py`).

`SECONDS_OF_LOAD` is how long each load of `ethernet.py` lasts, 30 if not given; `ACCEL=tcg` has it run without KVM. Whatever mlx5
says in the guest's log that is not known and explained in `lab.py` or the script fails a check.

All have passed on Debian 13 (Linux 6.12, mstflint 4.31.0). `ethernet.py`, `virtual.py`, `bound.py`, `joined.py`, `broken.py`,
`limits.py`, `rdma.py`, `ucx.py` and `fabric.py` have also passed with the kernels of Ubuntu 24.04 (6.8) and of Debian's
backports (7.3) on the same disk. `fabric.py` was at flightpath with OpenSM, and with pib as the other InfiniBand on 6.12.

`cable.py` is the other end itself. It uses a switch that runs already, such as flightpath, if `WIRE` and `PEER` are the card's
end and the switch's of a cable, and `CABLE` is a command that pulls it when it is given `out`, and puts it back with `in`.

A failed run leaves its directory, and says where.
