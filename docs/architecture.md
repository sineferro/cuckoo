# Architecture

How cuckoo is put together. [Concepts](concepts.md) says what the pieces are, and [the data path](data-path.md) how a frame goes
through them. [How it works, and why this way](implementation-notes.md) has the mechanisms.

## The shape

```text
  the guest: Linux with mlx5_core and mlx5_ib, or a tool
       |  configuration space, BAR, memory, interrupts
     QEMU (vfio-user-pci)
       |  a Unix socket for each function
  +----|---------------------------------------- cuckoo ---+
  |  vfiouser                                              |
  |    |                                                   |
  |  device ---- pci, gateway, registers ---- flash -------|---- the card's directory
  |    |                                                   |
  |   hca ---- steering, offload, transport                |<--- control: HTTP, a Unix socket
  |    |       roce or infiniband                          |
  |   wire                                                 |
  +----|---------------------------------------------------+
       |
  a Unix datagram socket (Ethernet), or UDP to a switch (InfiniBand)
```

## The program beside QEMU

From the top down. `layers_test.go` has what each package may import, and fails where one does otherwise. What is not of a card
comes from [libhootl](https://github.com/sineferro/libhootl), which other projects are built on too: its packages here are
`program`, `yamlfile`, `operator`, `duration`, `unixsocket`, `vfiouser`, `configspace`, `clock` and, for tests, `reference`.

- **The command.** `cmd/cuckoo` opens what its options name, and serves until a signal. libhootl's `program` is what its
  command line has in common with those of other projects.
- **What others reach.** libhootl's `vfiouser` serves one PCI function over the vfio-user protocol, and knows no card.
  `internal/control` serves the operator API at the control socket. `internal/cardfile` reads the card file, and
  `internal/listedfile` that of a listed device.
- **The card.** `internal/device` puts its functions together, with what they share.
- **A card with a computer of its own.** `internal/dpu` has three adapters in the place of one, and joins them by the mode.
- **The server's way to that computer.** `internal/rshim` is the function of that name: its registers, its FIFOs and the orders
  for the computer. `internal/tmfifo` is the form of what goes through its FIFOs, `internal/bootstream` takes a stream apart that
  is pushed, and `internal/console` is the computer's end of the console and of the log. Its network has `internal/wire`.
- **The listed device.** `internal/listed` is all of it: a configuration space, and memory with nothing behind it. It uses
  nothing of the network card's, whose packages are those below but for `pci`.
- **What both kinds use.** `internal/pcitext` has the words for the bus in a file and at the operator API, such as `32GT/s`, and
  `internal/state` the form of a saved state.
- **The configuration space.** libhootl's `configspace` has its registers, capabilities, vital product data and errors.
- **The firmware's management side.** `internal/gateway` is the way there from the configuration space, and `internal/registers`
  has the registers by which tools ask, set and burn. `internal/flash` keeps what outlasts the power, and `internal/image` reads
  a firmware image.
- **The adapter.** `internal/hca` is what a network driver talks to. The next section has its files.
- **What it uses.** `internal/steering` takes frames apart and runs them through flow tables, and `internal/offload` does
  checksums and cuts long frames. `internal/bits` reads and writes fields.
- **RDMA.** `internal/transport` is InfiniBand's transport: headers from the base header on, and a reliable connection. It asks
  for memory, queues and time through `Host`, which `pairhost.go` is. `internal/roce` is what goes around its packets on
  Ethernet, with the invariant CRC, and `internal/infiniband` what goes around them between a port and its switch. None of the
  three knows another.
- **Underneath.** `internal/wire` is the cable, and libhootl's `clock` gives the card its time.

### The adapter

| Files of `internal/hca` | What |
| --- | --- |
| `hca.go` | The adapter, its functions, its locks and the worker |
| `segment.go`, `command.go` | The initialization segment, and the command interface |
| `abilities.go` | What it says that it can do |
| `tables.go` | The driver's objects by their numbers, and how many there may be |
| `objects.go`, `traffic.go` | Queues, and the frames that go through them |
| `flow.go` | Flow tables, and the spreading of flows |
| `port.go`, `counters.go` | The port, its registers and counters |
| `vport.go` | The switch between functions |
| `keys.go`, `pairs.go`, `pairhost.go`, `shared.go`, `datagrams.go` | RDMA: memory keys, queue pairs, what a pair has of the adapter, shared receive queues, and addresses, groups and datagrams |
| `fabric.go`, `management.go` | An InfiniBand port: the link and the packets, and what a manager and the driver ask of the port |
| `faults.go` | The faults that can be set |
| `state.go` | Saving and loading |

## In the guest

The cards in the guest are apart from all this. `third_party/pib` is the kernel module, `cmd/cuckoo-pib` makes its options of the
cards' file, which `internal/guest` reads, and `packaging` has the package of both.

## Rules that shape it

- **What runs in the guest and the card share their command line's package**, libhootl's `program`, the reading of a file
  that people write, its `yamlfile`, and nothing else.
- **The driver is the judge.** The adapter is held to what Linux's own driver does with it, unmodified.
- **One lock for all the work of the adapter.** The worker, a goroutine, holds it while it works, and a stop, a reset or a fault
  does its part under it. An access of the BAR takes another, and a doorbell only leaves a note.
- **A server knows no card, and an adapter no server.** `vfiouser.Device` and `hca.Host` are what joins them.
- **What goes over a cable is all that a switch and the card share.** The card names no program that is its switch.
- **The time comes from outside**, so that tests drive it.
- **Bounded everywhere.** Each place where bytes enter has its limits: [bounds](bounds.md).
