# What comes next

What is not done yet, and what is known to be too small. What the card has and differs from a real one is in
[stand-ins.md](stand-ins.md), and how it is built in [architecture.md](architecture.md).

## What an InfiniBand port has not

- Virtual functions: they need GUIDs, LIDs or GIDs of their own, and the driver's commands for the port of another function.
- The driver's own IP over InfiniBand (`ipoib_enhanced_offloads`), with checksums, segments and flow tables by the card.
- Traps to the subnet manager, and lanes that differ from each other.

## What RDMA has not

- Data in completions, for which those of 128 bytes have room: it is not claimed, and UCX then takes the data from its buffers.
- DevX, without which UCX's `rc_mlx5` cannot do the card's atomics: version 1.18 names an address for them that is right only with
  a key that it makes by DevX. MPI does its atomics by messages here; `rc_verbs` does the card's. A program that asks
  `rc_mlx5` for them itself changes the wrong memory. By UCX's source it would at any card without DevX.
- UC, XRC pairs, DC, memory windows, on-demand paging and DevX: none is claimed.
- Congestion control. Many pairs at once fill the cable's queue, and what is lost there is sent again.
- Moderation of completions.

## What the cards in the guest have not

- A check that runs the driver. `make test-pib` tries the reading of packets, and `make test-pib-package` builds the module for
  some kernels and installs it, but neither loads it. That, and [its own test](../third_party/pib/README.md#its-tests), is done by
  hand alone. So a fault in the driver may be in a release though all checks have passed.
- Multicast of programs that leaves the machine: [what they are not](guides/guest.md#what-they-are-not).
- An unloading that is safe at any moment: a switch that pulls the cable while the card is taken away may have the driver raise an
  event for a card that is going. This was read in the code, and not seen.

## What a BlueField has not

- Offload: the card's own computer passes on what the server sends by its kernel. The driver's switch mode `switchdev`, with a
  port for each function of the server's and rules that the card carries out, is refused.
- Of the function rshim: a setting by which the server does not get it, or loses it to the card's BMC; a reset of the card that
  the driver agrees to; and the answer to what the driver asks the computer for its address and its PXE identifier.
- Lines of the computer's own in the log of the function rshim. A tool of the server's that waits for them, as `bfb-install` does,
  waits for ever.
- The mode in which the server can change nothing on the card. Either machine can change the settings now.
- A disk for the server that the card's computer provides.
- InfiniBand with a computer.
- Not yet, and not looked into: the eMMC and the other devices of the real computer (`mlxbf`). An image made for a real BlueField
  is not expected to boot without them.

## What a listed device has not

- Anything behind its memory, interrupts, a boot ROM, ranges of I/O ports, or a second function, as a GPU's for sound.
- Virtual functions.
- A link that ends in the root port: the port's own registers show QEMU's, whatever the device's link is.

## Known limits

- An InfiniBand card whose switch does not answer logs nothing of it: its status has `port.up` false. An Ethernet card logs that
  nobody has the other end of its cable.
- One goroutine copies all frames, at some Gbit/s for all functions together.
- A frame is copied through a socket. Large transfers want whole messages, or memory that both ends share.
- Moderation of interrupts is not claimed. The driver says so once, and works without it.
- A frame that comes at the very moment when the machine is saved may be missing in what was saved, and come behind later ones in
  a machine that goes on. TCP and connections of RDMA get over it. A datagram may be lost, as it may be on any cable.
- A driver that asks for nonsense can keep the card busy for long: requests to cut long frames into pieces of a few bytes, a whole
  queue of them, or tables with very many entries that each frame has to go through. A reset or a snapshot then waits for the
  work that is left, maybe longer than the 5 seconds after which QEMU gives up the card. Linux's own driver does not ask for such.
- QEMU saves the functions of a card one after the other. If the card loses its power between two of them, by the operator API,
  one is saved from before that and the next from after it.
