# Cards in the guest

For a virtual machine that QEMU gives no device of cuckoo's: what is here is installed in the machine, and gives it InfiniBand
cards that no PCI device is behind. [Concepts](../concepts.md#which-one) says when to take which.

The package `cuckoo-pib` is for a virtual machine that has no real card. It has a kernel module, `pib`, that gives it InfiniBand
cards with verbs: programs send, write and read by them, MPI runs over them, and IP over InfiniBand too. The driver is
[pib](https://github.com/nminoru/pib) by Minoru NAKAMURA, [ported and repaired](../../third-party/pib/README.md).

| `cuckoo-pib` holds | |
| --- | --- |
| The source of the module | For DKMS, and Linux 5.15.37 to 7.3, or RHEL 9's 5.14 |
| The program `cuckoo-pib` | It makes the module's options of a file of cards. Static, for amd64 and arm64 |
| The unit `cuckoo-pib` | It loads the module with them, at each boot |

It is for Debian 12 and 13, Ubuntu 22.04 and 24.04, and RHEL 9 with its rebuilds. For RHEL 10 it is not: the changes of that
kernel were not looked at, and the build stops with an error that says so. Each
[release](https://github.com/sineferro/cuckoo/releases) has it, and `make packages` builds it into `local/packages`.
[reference/pib-cli.md](../reference/pib-cli.md) has the program's options, and
[reference/pib-exit-codes.md](../reference/pib-exit-codes.md) how it may end.

**Without a file of cards nothing happens.** The unit is always on and is then skipped, which is no failure. To turn it off:
`systemctl mask --now cuckoo-pib`. What you put into `/etc/cuckoo-pib` is yours, and stays when the package goes.

**It is a stand-in, for tests of what programs do.** The data goes over UDP to a program that is the switch, by one thread for
each card, so it is slow, and how slow is up to the computer: between two virtual machines on one, `perftest` had 50 to 600
MB/s, by what else ran there. On a computer with other work the rate sometimes drops for a while, whether or not a cable was
pulled. The speed that a card shows is what the file says, and nothing keeps to it. Nothing here says how
long a real card takes, or that one does the same in each case.

**Its switch is another program**: [flightpath](https://github.com/sineferro/flightpath) with `--data-listen`, and `--data-port`
for each card, which runs OpenSM too. `third-party/pib/test/pibnetd` is the one of the tests, and is in no package. With that a
subnet manager has to run on one of the machines, as `opensm`. What goes between a card and its switch is [written
down](../../third-party/pib/WIRE.md).

## Installing it

DKMS builds the module on the machine, for each of its kernels whose headers are there, and again for a new kernel. On RHEL and
its rebuilds `dkms` is in EPEL.

```sh
apt-get install linux-headers-$(uname -r) ibverbs-providers rdma-core ./cuckoo-pib_VERSION_amd64.deb      # Debian, Ubuntu
dnf install kernel-devel-$(uname -r) libibverbs rdma-core ./cuckoo-pib-VERSION.x86_64.rpm       # RHEL, with EPEL
```

By cloud-init: [an example for Debian and Ubuntu](../../examples/guest/user-data.pib.debian.yaml), and [one for
RHEL](../../examples/guest/user-data.pib.rhel.yaml). A package is there though no module could be
built, and says so. On RHEL and its rebuilds DKMS then makes the kernels' start images anew, which takes some minutes.

| | Has to be there |
| --- | --- |
| Debian 13 | The kernel `linux-image-amd64`. That of cloud images, `linux-image-cloud-amd64`, was not tried |
| Ubuntu 24.04 | `linux-modules-extra-$(uname -r)`, for `ib_umad` and IP over InfiniBand |
| AlmaLinux 9 | `kernel-modules-$(uname -r)`, for `ib_umad` and IP over InfiniBand |

**With Secure Boot** the kernel takes only modules that are signed by a key it knows. DKMS signs with a key that it makes on the
machine, and the firmware has to be told of it: `mokutil --import /var/lib/dkms/mok.pub` (on Ubuntu
`/var/lib/shim-signed/mok/MOK.der`), and then a question at the console during the next boot, which cloud-init cannot answer. So
for virtual machines leave Secure Boot off, or have the image bring a key that its firmware knows already. This was not tried.

## Which cards

`/etc/cuckoo-pib/cards.yaml` says it: the switch, and for each card its name, its GUID, its speed and what it says of itself.
[reference/guest-cards-file.md](../reference/guest-cards-file.md) has its keys. [The
example](../../internal/guest/testdata/pib.yaml) has two cards, and is `/usr/share/cuckoo-pib/cards.example.yaml` too.

```yaml
apiVersion: cuckoo/v0
kind: GuestCards
switch: {address: 192.0.2.1, port: 8432}      # IPv4. The port may be left out
cards:
  - {name: mlx5_0, guid: "02:ab:cd:ff:fe:00:01:01", speed: 400Gb/s, type: MT4131, firmware: 40.99.1000, revision: "0",
     psid: SIM0000000002}
```

**The GUID is the one that flightpath gives for the card**: that of its port, in the form that the card beside QEMU has in its
file. Some places write the same number without colons, as `0x02abcdfffe000101`: put one after every two digits. No two cards of
a fabric have one GUID, nor two that follow each other: the card's node has the number before its port's, which `ibstat` shows as
`Node GUID`.

`cuckoo-pib.service` turns the file into the module's options, by `cuckoo-pib options --cards FILE`, and loads the module with
them, at the boot and at the installation. **Without a file** you can write the options yourself, one of each for each card, and
have the module loaded. Its option `guid` is the node's, 16 digits without colons: one less than the port's.

```sh
echo 'options pib addr=192.0.2.1 name=mlx5_0,mlx5_1 guid=02abcdfffe000100,02abcdfffe000200 rate=400,400' > /etc/modprobe.d/pib.conf
echo pib > /etc/modules-load.d/pib.conf
```

`modinfo pib` has them all. A module takes its options as it is loaded, so after a change: `systemctl restart cuckoo-pib`, with no
program that uses a card. While one does, the module is not unloaded: the restart fails, the old cards stay, and the unit is
`failed`. Do it again once the program has ended. After a `stop` the unit is `failed` too in that case, but `systemctl stop`
itself reports no error: `systemctl status cuckoo-pib` says it, and `modprobe -r pib` then unloads the module later.

**A stop or a removal unloads `pib` alone.** `ib_umad`, `rdma_ucm` and `ib_ipoib`, which the unit loads beside it, stay until the
next boot.

**A name that the machine has already is refused**: `cuckoo-pib options` ends with 4 and names it, and the module is not loaded.
The kernel calls the first card of Mellanox's `mlx5_0`, and one of [cuckoo's own beside QEMU](attach.md) too. With
`rdma-core` it then often has another name, as `rocep1s0`. `ls /sys/class/infiniband` says what is taken. Beside such a card
give others in the file, as `mlx5_8`. The unit waits up to 30 seconds for the machine's devices to be found. A card that comes
later gets the next name that is free.

## What the network has to do

- **UDP from each machine to the switch**, at port 8432 or another, and back from there. The machines need no way to each other.
  Address translation on the way is no hindrance while it keeps its mapping, as the switch answers to where a card's datagrams
  come from. Where that changes, a card is reached again some 3 to 4 seconds later, if its switch is one that [says again and
  again that it is there](../../third-party/pib/WIRE.md#the-link), and else when the card sends.
- **The switch answers from the address and port that the file gives.** A card drops what comes from another, so its link
  stays down. A switch on a machine with several addresses has to listen on that one, and not on all. What is dropped is
  counted in `port_rcv_errors`.
- **An MTU of 9000 helps.** With 1500 a packet of 4096 bytes is cut in three, and the loss of one of them is that of all. It
  works all the same: jobs of MPI had whole data with packets out of order, doubled, damaged and lost, but with 1 % lost, or
  much out of order, the rate fell to a hundredth or less.
- **Two settings of the kernel's**, so that parts of lost packets do not hold up the rest: `net.ipv4.ipfrag_high_thresh=67108864`
  and `net.ipv4.ipfrag_time=2`. They are for all of the machine's IPv4. `cuckoo-pib.service` sets them after it has loaded the
  module, and leaves a larger room or a shorter time that is there already. They last until the next boot. If you load the module
  yourself, set them yourself. The machine of the switch needs the same two.
- **It is not encrypted, and nobody is asked who it is.** Have it on a network of its own.

## What was run

On Debian 13 (Linux 6.12), Ubuntu 24.04 (6.8) and AlmaLinux 9 (5.14), two virtual machines each: `ibstat`, `iblinkinfo`,
`perftest`, a test of the verbs that compares the data, IP over InfiniBand, and Open MPI over UCX, with a cable pulled for
three seconds and for good, two partitions, programs that are killed, and the module taken away while in use: that is refused
while a program has a card open, and done while only IP uses it. That was before the last repairs, which [the driver's
page](../../third-party/pib/README.md#the-changes) names. With them, machines with Linux 6.12, 6.8 and 7.3 at one switch ran
`perftest`, the test of the verbs, IP in a partition and Open MPI, and unloaded the module. Pulled cables and killed programs
were tried on 6.12 alone. For Debian 12 (6.1), Ubuntu 22.04 (5.15) and AlmaLinux 9 the driver was then built, and not loaded.
On arm64 it was not tried, nor were NCCL, storage over RDMA, and containers.

**The library is rdma-core's own**: programs use its provider for QLogic's old cards, `ipathverbs`, whose interface to the
kernel pib has, and which each of the three distributions ships. There is none of cuckoo's. A provider is bound to one version of
rdma-core, by an interface that is private and that no package of theirs has the headers of, so one of cuckoo's would have to be
built for each. It was run with rdma-core 50.0, 56.1 and 61.0. So `ibv_devinfo` says what the file says, but no program takes
this for a card of Mellanox's: there is no `mlx5` provider for it, and no `mlx5dv`.

## What they are not

- **No PCI device**, no `hw_counters`, no firmware that `mstflint` could ask.
- **A queue pair's own rights are not looked at.** A program that forgets `IBV_ACCESS_REMOTE_WRITE` at the queue pair works here,
  and fails on a real card. Those of the memory are held.
- **What a program sends to a multicast group may not leave the machine**: `mckey` with one of these cards as the sender was not
  heard on another machine. The cause is not known. IP over InfiniBand, which needs groups too, works.
- **`ibv_post_send` may give EFAULT for good memory**, with `IBV_SEND_INLINE` on a machine that is short of memory. Post it again.
- **RC and UD only.** No UC, XRC or DC, no memory windows, no fast registration, and so no NFS, iSER or NVMe over RDMA. No
  GPUDirect.
- **UCX has to be told**: `UCX_TLS=rc_verbs,ud_verbs,self` and `UCX_NET_DEVICES=mlx5_0:1`, or it may take TCP. In `perftest`,
  `-F`.
- **A switch that is started anew** does not get its cards back, unless it is one that [says again and again that it is
  there](../../third-party/pib/WIRE.md#the-link): they keep what they last knew. `systemctl restart cuckoo-pib`.
- **`iblinkinfo` says "Duplicate Port"** of the machine's own port. That is so for any card with one port: rdma-core's library
  asks twice for the port that it starts from.
- **A short timeout can run out** where the computer is loaded and drops packets: `ib_write_bw -b`, which gives up after half a
  second, now and then ended with status 12. `-u 18` gives it eight seconds, which may help.
- **A large transfer costs more than its size**: each packet looks for its place from the start of the
  registered memory.
- **At most 32 cards.** Each has a thread of the kernel's, which has a processor to itself while there is data.
