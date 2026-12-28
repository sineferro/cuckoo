# Concepts

What the pieces of cuckoo are, in the words that the code, the options and the other pages use.
[The glossary](reference/glossary.md) has them in alphabetical order.

## Which one

There are two ways to a card here.

- **The card beside QEMU**, `cuckoo`: a PCI device for the usual driver and the firmware tools, with nothing of ours in the guest.
  Take it wherever QEMU can be given a device. [Attach it by hand](guides/attach.md) starts one.
- **The driver in the guest**, the package `cuckoo-pib`: InfiniBand cards with verbs, by a kernel module that sends over UDP. Take
  it where the machine cannot be given a PCI device, for example because it does not run on QEMU, but its programs have to send
  data, as MPI does.

[Cards in the guest](guides/guest.md) is about the second. The rest of this page is about the first.

`cuckoo` serves two **kinds** of device, and the file that it is given says which: a network card (`kind: Card`), or
[a listed device](#the-listed-device) (`kind: ListedDevice`).

## The card

Linux's unmodified `mlx5_core` finds an Ethernet or InfiniBand card in the guest. Of an Ethernet card it makes a network device,
with virtual functions if they are asked for. The other end of its cable is a Unix socket: another card, a switch, or QEMU's own
`-netdev dgram`. `ethtool`, `devlink`, `lspci`, `mstvpd`, `mstflint` and `mstconfig` work on it. A machine with the card can be
saved and loaded while traffic flows, and faults can be switched on.

Its Ethernet port does RDMA (RoCE v2) under the kernel's unmodified `mlx5_ib` and the libraries of rdma-core: reliable connections
with SEND, WRITE, READ and atomics, and datagrams, for each function. Frames go over the cable as RoCE v2 has them, and Linux's
`rdma_rxe` is one that can be at the other end.

A port of the InfiniBand kind joins a switch that takes whole InfiniBand packets by UDP, as flightpath does. A subnet manager
such as OpenSM finds the port behind it, gives it its LID and partitions, and brings it up. RDMA is as above, and `ib_ipoib` has
IP over it. It has no virtual functions.

- **The card file** describes one card: [its guide](guides/card-file.md). Options can take the place of what is **one
  unit's**, its serial number and addresses, so one file can describe many cards. A **family** is what the cards of a generation
  have in common, and is in the program.
- **The flash** is what the card keeps without power, its firmware images and its settings. It is the directory that `--flash`
  names.
- **A function** is what the bus sees: the **physical** one, and as many **virtual** ones as the file allows. Each has a socket.
- **The port** is one, and all functions share it. **The cable** is what joins it to another, and **a fabric** is what an
  InfiniBand port joins.
- **The card's own computer** is what a BlueField has. It is a second virtual machine, with functions of its own, between the
  server and the port or beside them: [its guide](guides/bluefield.md). The server can have a function too that is for that
  computer alone, **rshim**: its console, a network with it, its reset and its start. What is to happen to the computer is an
  **order**, which cuckoo gives to whoever has the machine and asks for it.
- **The control socket** has the card's **operator API**, for whoever wants to look at the card, break it or give it another
  identity: [its guide](guides/control.md). It has the form of tyto's for a machine.
- **An act** is a call of the operator API that changes the card. **A fault** is something that you broke on purpose.

## The listed device

A machine lists it, and it does nothing. Its file gives what the bus shows of a device: its numbers and class, its link, its
serial numbers and vital product data, and the ranges of memory that it asks for. Nothing is behind the ranges: they read as
zeros, and a write is lost. No driver works on it, and it does not pretend that one could.

It is for software that takes stock of hardware, or watches it. The device can fall off the bus, have a slower or narrower link,
and record errors, by the same acts as the network card. [Its guide](guides/listed-device.md) starts one that looks like a GPU.

## Power

The card has power while a machine is attached to its physical function. When the machine goes, the power goes, and the next one
finds the card cold-started. New settings and firmware are used after a cold start, or after a warm reset that a tool has asked
for. [What to know](guides/attach.md#what-to-know) says what that means for a machine of QEMU's.

## What it is made from

The card is made from public facts. They can be found in the headers of Linux's driver and of its InfiniBand, in its RoCE in
software (`rdma_rxe`), in the sources of rdma-core, mstflint, pib, the driver rshim and bfscripts, and in the specifications of
PCI Express and vfio-user: [names.md](names.md) names the files. It has been run with those drivers and tools in virtual
machines, and never been compared with a real card. It holds no firmware of anyone's. What had to be made up is listed in
[stand-ins.md](stand-ins.md).

**What the card lacks it does not claim** to the driver, which asks a card what it can do.
[What comes next](next.md) lists what is not there.
