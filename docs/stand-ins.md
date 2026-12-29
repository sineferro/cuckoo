# Stand-ins: what is invented

What is assumed where nobody has shown what a real card does. Facts can be found in the public headers of Linux's mlx5 driver and
InfiniBand, the sources of `rdma_rxe`, rdma-core, mstflint, pib, the driver rshim and bfscripts, and the PCI Express and
vfio-user specifications ([names.md](names.md) names the files). Where they are silent, or a real value would be
someone's own, something was made up.

This page has what we know to be made up of the card beside QEMU, but not every size: [abilities.go](../internal/hca/abilities.go)
has all that the card tells its driver, and [bounds.md](bounds.md) the limits. [guest.md](guides/guest.md) is about the cards in
the guest.

Identities, in the example files:

- Names, part, serial and revision numbers, board configurations (`SIM...`), subsystem numbers (f001, f002, f004, f005, f006), and
  firmware versions (x.99.y) and dates. MAC addresses and GUIDs are of the locally administered kind.
- The vendor and device numbers are the real ones, since drivers and tools go by them.

- Of the listed device: its name, serial number, revision, subsystem number (f003), vital product data, and the ranges of memory
  with their sizes. The numbers of the vendor and the device are the real ones, since tools name it by them.

[The listed device](guides/listed-device.md) as a whole is a stand-in: a real one of the same numbers has something behind its
memory. That this reads as zeros is our choice, so that it differs from a device which has left the bus. So are the places of its
capabilities, and that it has no interrupts.

Behaviour of the network card:

- The sizes that the adapter claims. Those that a program meets first are 1024 queues of a kind, but 2048 completion queues and
  63 event queues; 1024 receivers and 1024 tables of up to 256 receive queues; 4096 domains and transport interfaces together; 128
  addresses for a port, and 128 more that are for many. A real card has far more.
- That it asks for 4 pages of memory to boot and 32 to start, and uses none of them. A real one asks for thousands.
- That an object which others use can be destroyed: an event queue with completion queues on it, a completion queue that a queue
  or a pair has, a table of receive queues that a receiver leads to, a domain with keys. Nothing is said of it, and what looks for
  it later finds nothing. An event queue made then may have the same number, and gets the events of the last one's completion
  queues. A real card is thought to refuse, so a driver that takes things down in a wrong order passes here.
- That the command by which a driver stops the card (`TEARDOWN_HCA`) changes nothing. Queues and flow tables that are left go on,
  and frames and events are written to them until they are destroyed or the function is reset. A real card is thought to end them.
- The numbers of objects, the order of events, and which error a bad request gets where more than one would fit.
- For RDMA: 4096 queue pairs, 1024 shared queues, 16 READs or atomics of a pair under way, messages of up to 1 GiB, 256 groups;
  at most 128 packets of a pair that are not acknowledged; an acknowledgement for 32 packets, or for a message, asked for or not;
  a READ that is asked for in parts of 32 packets, with two of them under way.
- That a packet is given up after twice the time that the driver chose, and after 16 ms at least; and that this time does not run
  out while the card's own queue to the cable is long, or while the switch of an InfiniBand port gives the pair no credit.
- That a wish for an event is not met at once for completions that the last event was already for. Programs of perftest rely on
  it.
- That the buffers of a shared queue are of that queue's protection domain, for datagrams as well. Of Linux's adapters in software
  `siw` and `rdmavt` have it so, and `rdma_rxe` takes the pair's.
- That a connection over Ethernet takes packets only from the address that its driver has named for the other end, as `rdma_rxe`
  has it, and drops others without a word. On InfiniBand the sender is not looked at.
- That a pair which has joined a group has none of its datagrams before it can receive, or after it has failed.
- That failed keys, and requests that fail on purpose, are errors of the kind "local operation" where no other is named.
- The health counter's pace (10 a second), the timer's (1 GHz), and the syndrome that firmware shows when it hangs.
- That a queue, or a queue pair, ends with one completion that tells of an error if its driver says that it holds more than it has
  room for, or if what it is to hold is nowhere in memory. A shared queue has no such state: the pair that wants a buffer ends.
- That who has filled the cable's queue is behind the card's other functions when there is room again.
- That pairs which wait for credits take turns of 16 packets, whatever the length of these.
- That errors made by `port/errors` count as frames with a bad checksum and as bad symbols.
- What the limits are: 64 interrupts, BARs of 32 MiB and 2 MiB for a virtual function, at most 127 virtual functions, images
  of up to 32 MiB, 128 bytes for each piece of a download.
- Which settings there are: the number of virtual functions, the port's type and whether the link stays up without a machine, each
  with its defaults. A real card has hundreds more. Those of a boot ROM are kept and used by nothing, there being no ROM, and so
  is that for LLDP and DCBX.
- The places of the capabilities in the configuration space, and the values of those fields of them that no driver or tool
  was seen to need: latencies, payload size, the places of the MSI-X tables.
- Of a card with a computer of its own: that the server's link is up while a machine has the computer's function at it, whatever
  that machine does, and down without one. That the computer's functions are plain ones, a card's each, where a real computer has
  functions that rule the server's. Their addresses, which follow the card's own. That they stay in NIC mode, without a link. That
  the firmware starts with the server, and with the computer only where there is no server, and that this does not reset the
  other machine's functions.
- Of the function rshim, all that its open driver does not show:
  - Its number is `15b3:c2d4`. The driver takes `c2d5` for a BlueField-3 in the same way, and the list pci.ids has that one beside
    the network controller of our examples, and `c2d4` for a BlueField-3 Lx. Its BAR is of 32 bits, it has no interrupts, and
    its link is the card's.
  - The third scratchpad's place, which follows from those of the others. The driver has no name for it. What a scratchpad
    holds does nothing here, but for the card's mode in the second.
  - The number of cores (257), and that places without a register read as zeros.
  - That a register takes 4 bytes too, either half of it.
  - That a reset of the function leaves the registers of the computer as they are, and so does a new machine. That both free the
    log's semaphore, and empty the FIFOs of the console and the network.
  - That a reset of the computer empties the FIFOs and the log, whatever it is started from, and that the uptime starts again
    with it. By a comment in the driver it is that since the last reset of any kind.
  - That a computer which loses its power with the card starts from its disk, also where it was held or had not begun with what
    was pushed, and that a stream is lost then, a whole one too. That the server's machine has no part in that power, though the
    network controller starts its firmware with that machine.
  - That the computer takes each word at once, console and network alike, so that this FIFO is never full, also while no system
    runs there. A real one fills up, and the driver waits for it with everything else.
  - That nobody reads the boot FIFO while no stream is awaited, and that a stream that is refused is read to its end. A real
    boot ROM may well stop there, and the driver would wait for five minutes.
  - That the boot ROM takes the images of version 2, or of the highest below. The tool that makes streams speaks of a chip's
    version, and does not say which chip has which.
  - That a card is another without its computer's losing power: the computer is held and reset, where a real card that is pulled
    out takes its computer with it.
  - That a computer which is held stays so over a reset that is not the server's, such as one by its BMC.
  - That a computer whose stream is refused waits until the driver resets it or it loses its power, and that a stream
    without a kernel is refused.
  - All that a real computer's firmware does with a stream: it is passed over, and the kernel starts from the images. That the
    text behind them becomes `/etc/bf.cfg`, for root alone.
  - What is in the log: whether a stream was whole, and why it was not. The text is cuckoo's, and has `CRITICAL ERROR` in it for
    the driver's script. What the computer writes comes by a socket and is under no part of the firmware, `MISC`. That it is
    dropped where the driver leaves the log no room.
  - That the computer has no answer when the driver asks it for its address, its PXE identifier and its VLANs.
- When new settings and images are used: at a cold start, or at a warm reset that a tool has asked for by the reset
  register. For images this is what the tools say; that a new image asks for it by itself is a guess from what they print.
- Which status a refused register access gets, where more than one would fit.
- That an update which fails lets go of its lock, and that a lock is lost at a restart of the firmware.
- For an InfiniBand port: 128 partitions, 8 GUIDs, 8 lanes for data that all go one way, and one GUID for the system and the
  node, which is the port's where no other was told. That the card itself answers a manager's requests, with or without a
  driver, and only answers and what is for a manager reach the machine's queue pair 0. That it answers those for the port's
  counters at queue pair 1 too: the driver leaves an answer without its header there. That the driver is told of a new LID also
  for a new manager's, or a new MTU.
- That such a port asks for its link each second while a machine is attached, and what a port does whose state is set to one that
  does not follow from its own: nothing. That a port stays active while its switch is gone without a word: it asks for it each
  second, and what is sent meanwhile is lost.
- That the lease of the manager's key has no end: a manager that is gone without giving its key back keeps others from the port,
  until the port is reset. And that a request to clear the counters of packets to one, or of those to many, by themselves clears
  nothing, though it is answered as if it did.
- That the port's own counters, unlike those of its functions, go on over a reset. With new power, so for another machine too, all
  begin anew.
- That a function which is not the bus's master, or sleeps (D3), loses the frames that come for it, and does what it was rung for
  when it may again. QEMU takes the registers of one that sleeps away: what a driver rings then is lost, and its queue waits until
  the driver's own timeout. Connections of RDMA go on too, unless the other end has given up by then.
- That a reset of the physical function resets the virtual ones too. Their interfaces show as disabled, as after a reset of their
  own, so their drivers recover.
- That a frame too long for the buffers of its queue is dropped and counted (`rx_oversize_pkts_buffer`), and leaves its buffer for
  the next. Between functions nothing else looks at an MTU. The port drops what is too long for its own (`rx_oversize_pkts_phy`).
  With RDMA it is an error of the queue pair, that its program is told of. The pair for management alone goes on.
- That a function hears its own frames, if they are for its address, only while it asks for them, as in a self-test.
- That a header of TCP or UDP behind options or a routing header that has done its work (IPv6) is found, and one behind others is
  not: then the checksum stays as the driver left it, and a frame that was to be cut is dropped. Both are counted:
  `failedOffloads` in the status.
- That a power cycle clears recorded errors and a reset does not, down to the masks.

Known differences from a real card:

- No image is checked for a signature, though the card says that its firmware is signed: tools use the way of burning that
  goes through the firmware only then. The parts of an image that a card would refuse are its checksums and chip.
- Images that `e2e/mkimage` and the tests make hold no code, and zeros for keys, signature and addresses.
- Vital product data cannot be written.
- There is no temperature, no cable module, no resource dump and no tracer: tools that ask for them are refused.
- The card does not say why a link is down. `ethtool` asks for that at each look at a port without one, and the driver then logs a
  refused `ACCESS_REG`. What `ethtool` shows of the link is right.
- New firmware is not started while drivers are at work (`devlink dev reload ... action fw_activate`): that is refused.
- InfiniBand packets go by UDP, one in a datagram, with the sender's GUID in the place of the variant CRC and nothing in that of
  the invariant one. Credits are there only with a switch that limits its cables, for all lanes together, and only for what the
  card sends. Else a switch or a port that is full loses packets, which InfiniBand does not. What is lost is sent again, and a
  pair whose packets are lost too often ends.
- An InfiniBand port has no virtual functions, whatever the settings say, and no offloads for IP: the driver then runs IP over it
  as over any adapter.
- RDMA is RC and UD only. UC, XRC pairs, DC, raw packets as queue pairs, memory windows, on-demand paging, tag
  matching, signatures and DevX are not claimed. The domains and shared queues of XRC are there, since `mlx5_ib` makes some at its
  start.
- Frames that are lost on a cable show in no counter of errors of the card at the other end, be it that a switch was told to lose
  them or that the card at this end was. A real cable that loses frames damages them, and the port counts what it cannot read.
  `port/errors` is there for that.
- There is no control of congestion: no marks are answered, and a sender goes on at the speed of the cable.
- There is no moderation of interrupts, no large receive (LRO, striding queues), no compressed completions, no data in
  completions, no pause frames or priorities, no clock for PTP, no switchdev mode and no encryption. None of it is claimed.
- The driver cannot be told that there is no switchdev mode. It tries, and fails on a rule for a field that the card does not
  compare. The port works on, but the driver has taken the links of virtual functions down, until they are made anew.
- A tool may lose sight of `devlink dev flash`: the kernel sends it a notice for each piece of 128 bytes, and one that is slow to
  listen ends with an error and no text. The kernel flashes on, and `devlink dev info` tells the outcome.
- The port has one speed. Autonegotiation, other speeds and forward error correction are not there.
- After a reset that its driver did not ask for, a function shows its interface as disabled, so that the driver finds out.
- A switch between functions delivers without the wire's limits, and a function's own frames are not paced to its speed.
