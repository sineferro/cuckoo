# Attach the card to a machine by hand

For the card beside QEMU. [Concepts](../concepts.md#which-one) says when to take which. It was run on Linux only.

## The card

Build the card and start it. The directory of `--flash` is made if it is not there, and belongs to
one server at a time. So does each socket. If another program has the directory or a socket, `cuckoo` says which, and
ends with exit code 2. Start it again when that one has gone. A socket that a killed program left is used again.

```sh
go build -o bin/cuckoo ./cmd/cuckoo
bin/cuckoo serve --card examples/connectx-7-ethernet.yaml --flash /tmp/cuckoo-card --socket /tmp/cuckoo.sock \
    --listen unix:/tmp/cuckoo.control --wire /tmp/cuckoo.wire --peer /tmp/other.wire
```

When the card is ready for QEMU, `cuckoo` prints one line of JSON with the paths of its sockets. It then serves the card until you
stop it with Ctrl-C or another signal. Its log goes to stderr. Whatever starts `cuckoo` has to read that or send it to a file: a
pipe that is full, and that nobody reads, stops the card. One whose reader has gone does no harm.

```text
{"functions":["/tmp/cuckoo.sock","/tmp/cuckoo.sock.vf1",...],"api":"unix:/tmp/cuckoo.control","wire":"/tmp/cuckoo.wire"}
```

A second card is made of the same file, with [a serial number, a MAC and a GUID of its own](card-file.md#many-cards-of-one-kind).

## The cable

The cable has a datagram socket at each end, with one Ethernet frame in a message: `--wire` is this end, and `--peer` the other
one, which may come later. For two cards, start the second with the two paths exchanged.

**The link is up while a program has the socket at `--peer`.** The card looks four times a second. If the socket is not there, or
was left by a program that was killed, the driver is told that the link is down: `ip link` has `NO-CARRIER`, and `ethtool` has
`Link detected: no`. Once a program has it again, the link is up, and nobody has to do anything in the guest or at the card. So:

- **A switch** pulls a cable by removing its socket, and puts it back by making it anew.
  [flightpath](https://github.com/sineferro/flightpath) does so when a cable is pulled (`facts/path`), when the switch at the
  other end loses its power (`facts/feed`), and when it ends.
- **A switch that hangs** but still has its socket keeps the link up, as a real one may. So does a cable that loses frames.
- **A change that is over within a quarter of a second** may not be seen.
- **Another card or QEMU's** is there for as long as its program runs. The card does not see that the port at the other end is
  switched off.
- **To take the link away at this end** whatever the other does, there is [`port/down`](control.md).

For a network card of QEMU's own in another machine:

```text
-netdev dgram,id=n0,local.type=unix,local.path=/tmp/other.wire,remote.type=unix,remote.path=/tmp/cuckoo.wire
-device virtio-net-pci,netdev=n0,csum=off,guest_csum=off,host_tso4=off,guest_tso4=off,host_tso6=off,guest_tso6=off,mrg_rxbuf=off
```

An InfiniBand port has `--switch 192.0.2.1:8432` in the place of these two: the address of its switch, which can be
[flightpath](https://github.com/sineferro/flightpath) too. The card asks there for its link by its GUID, which the
switch has to know. Until a subnet manager says otherwise the port is not active.

Flightpath can [limit its cables](https://github.com/sineferro/flightpath/blob/main/docs/guides/infiniband.md#limit-the-cables).
The card then keeps to that by itself: where its cable is full, its queue pairs wait with their requests, and nothing is lost.
If the switch stops saying how much may be sent while a packet waits, the card goes on after 3 s without a limit, until the switch
says it again. The log then warns `the switch does not say how much may be sent`, and packets may be lost.
A switch that gives no limit, or does not know of any, has all as fast as it can take it. There is nothing to set, but for many
queue pairs with a limit of a few MB/s: the time that a packet waits in the switch counts for the connection's timeout, and what
was not lost is sent again. Take a longer timeout for the connections then, such as 18, or a higher limit.

The cable has to be of the port's kind, or the card is not served. If you change the kind by a setting (`LINK_TYPE_P1`), the
port loses its cable at the guest's next reboot: end the guest, and start the card again with the option for the other kind. The
setting is kept in the directory of `--flash`, and wins over the card's file.

## QEMU

QEMU needs `vfio-user-pci` and guest memory that can be shared. QEMU's own releases have that from 10.1 on, for Linux, and it is
enough for the card itself. This prints a line if yours has it, and nothing if it has not:

```sh
qemu-system-x86_64 -device help | grep vfio-user-pci
```

Debian 13 has an older one, and its backports one that will do. Ubuntu 24.04 has an older one: take the build that the next
sentences name, or build QEMU yourself. Two things need this project's own build of QEMU: virtual functions, and a card that is
saved and loaded with its machine. That is [qemu-build](https://github.com/sineferro/qemu-build/releases), its release
`11.1.3-sineferro-5` or a later one of the same project. For the second the device also needs `enable-migration=on`. Leave that
out with any other QEMU.

```sh
qemu-system-x86_64 -machine q35,accel=kvm,memory-backend=m0 -m 2G \
    -object memory-backend-memfd,id=m0,size=2G,share=on \
    -device pcie-root-port,id=slot0,chassis=1,slot=1,x-speed=32,x-width=16 \
    -device '{"driver": "vfio-user-pci", "id": "card0", "bus": "slot0",
              "socket": {"type": "unix", "path": "/tmp/cuckoo.sock"}}' \
    ... a disk and a network of the machine's own
```

The root port's `x-speed` and `x-width` are the slot's; a guest calls the card's link downgraded if they are lower.

For virtual functions QEMU has to have their sockets at its start. The card of the example offers two, so these three take the
place of its `-device`, the physical function last. More of them have the next `addr` and socket:

```sh
    -device '{"driver": "vfio-user-pci", "id": "card1", "bus": "slot0", "addr": "0x0.1", "sriov-pf": "card0",
              "socket": {"type": "unix", "path": "/tmp/cuckoo.sock.vf1"}}' \
    -device '{"driver": "vfio-user-pci", "id": "card2", "bus": "slot0", "addr": "0x0.2", "sriov-pf": "card0",
              "socket": {"type": "unix", "path": "/tmp/cuckoo.sock.vf2"}}' \
    -device '{"driver": "vfio-user-pci", "id": "card0", "bus": "slot0", "addr": "0x0.0",
              "socket": {"type": "unix", "path": "/tmp/cuckoo.sock"}}' \
```

## In the guest

```sh
lspci -vvvs 01:00.0
mstflint -d 01:00.0 q
mstconfig -y -d 01:00.0 set SRIOV_EN=1 NUM_OF_VFS=4
```

A setting is in force after a reboot. For another number of virtual functions a reboot is not enough: end QEMU, and start it with
the sockets of as many.

## What to know

- **Power.** The card has power while a machine is attached to it. Whoever only connects to the socket, as a check whether it is
  alive, is no machine, and is cut off after 2 s. Unplugging it, ending QEMU or killing the server is a loss of power; the next
  machine finds it cold-started. A reboot of the guest is a warm reset. New settings and firmware are used after a cold start, or
  after a warm reset if a tool asked for that, which `mstconfig` and `mstflint` do.
- **The end of cuckoo under a machine that runs** is a loss of the card for its guest, which runs on: reads give all ones,
  writes are lost, and mlx5 says `PCI slot is unavailable`. An access that was on its way holds the whole guest up until QEMU
  gives it up, after 5 s. A new cuckoo at the same sockets does not bring the card back: take the device out of the machine
  and put it in again (`device_del` and `device_add`), or start QEMU again. Wait with that until mlx5 has said its word, some
  seconds: a card that is taken out before is let go of a minute later. All this is of an end by Ctrl-C, SIGTERM or SIGHUP,
  which cuckoo puts off for a second so that QEMU sees it. If cuckoo is killed, or crashes, QEMU finds a reset connection
  instead where its driver was at work. QEMU 11.2.0 aborts on that, and the guest is lost. The QEMU of
  [qemu-build](https://github.com/sineferro/qemu-build/releases) outlasts it from `11.2.0-sineferro-4` on.
- **A cuckoo that stands still** and then goes on, as one that was stopped or had no processor, is late with its answers. Each
  access of the guest is given up after 5 s. The QEMU of [qemu-build](https://github.com/sineferro/qemu-build/releases) throws a
  late answer away from `11.2.0-sineferro-4` on, and the card goes on: mlx5 then makes its interface anew. An older QEMU loses the
  card, as above.
- **Virtual functions.** Each has a socket of its own, `cuckoo.sock.vf1` and so on, for as many as the card could ever
  have. [QEMU has to be given them](#qemu) at its start, and shows the SR-IOV capability only then.
  In the switch between them, the physical function's driver sets the rules (`ip link set ... vf ...`), which takes a kernel
  with `CONFIG_MLX5_ESWITCH`. Debian's cloud kernels have none.
- **The port.** It says the speed of the card file whatever it does; a few Gbit/s are what to expect. A receive queue without
  room, or another end that does not take its frames, costs frames, which the counters tell. Nothing holds a sender back.
- **RDMA.** Set the port's MTU before a connection's: a path MTU of 4096 needs one of 4200 in the guest, and the link drops what
  is longer. What a congested cable loses is sent again. If no later packet shows the loss, that takes 0.13 s with the usual
  timeout of 14. A program that chooses less waits 16 ms at least. With seven retries it gives up after 1.1 s, which is
  less than a snapshot of the other machine can take.
- **Snapshots.** The card first finishes what it was asked. Where a slow cable would make that long, the rest is saved and sent
  later. Frames that have arrived are saved too. A snapshot that fails leaves the card as it was, and the machine can go on. What
  others send while the machine is away is lost, as with any cable that is pulled. The state that QEMU saves holds the flash with
  its images. A machine that is loaded gets a server with the same card file and options, and a directory of its own, which is
  overwritten. A card with another name, serial number, part number, MAC, GUID or node GUID refuses the state, so a card that was
  given [another identity](control.md#swap-it) has to be given it again first. The faults in force are saved too, all but a
  failing flash, and take the place of those that were set at the new server.
- **A burn through the configuration space is slow**: less than 10 KB each second. Test images are best small.
  [How to make one](bluefield.md#burn-another-firmware) is the same for a ConnectX-7, but with
  `-family connectx-7` and the PSID of that card.
- **One machine at a time.** A second one waits until the first has gone.

## What v0 promises

The operator API is below `/v0/`, and the card file is `cuckoo/v0`. Until there is a v1, names, formats, exit codes and the line
of JSON at the start may change in any 0.x release, and that release's notes say so. Additions come at any time: a program has to
ignore a member that it does not know.

## Where to go on

- [The commands](../reference/cli.md), and [how the program may end](../reference/exit-codes.md)
- [The card file](card-file.md), to describe another card
- [The control socket](control.md), to look at the card and break it
- [A server with the card in a CI job](../../examples/ci/README.md)
