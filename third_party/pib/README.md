# pib, as cuckoo has it

A driver for Linux of an InfiniBand card that is not there: it sends over UDP to a program that is its switch. It is a stand-in
for tests. It is by Minoru NAKAMURA, from github.com/nminoru/pib at the commit `f2f508c685b28d51398c00fbe6407528fd8c5055`, and
is licensed as [LICENSE](LICENSE) has it, under the GPL version 2 or the OpenIB.org BSD licence, at your choice (SPDX:
`GPL-2.0-only OR BSD-2-Clause`). The rest of cuckoo has another licence.

cuckoo's `docs/guides/guest.md` says how it is installed and what it needs. [WIRE.md](WIRE.md) has what is on the wire. The
package has only these two pages. What they link is in the repository, github.com/sineferro/cuckoo, in `third_party/pib`.

## What is here

The driver, and in `test/pibnetd` upstream's switch, which is for tests and in no package. Files that were changed say so in their
first lines: "Changed for cuckoo".

**[changes.patch](changes.patch) has each change to upstream's files, line by line.** `patch -R -p1 < changes.patch` in a copy
of this directory gives them as they are at the commit above. A test holds the patch to the files, and `make pib-changes` writes
it anew.

Left out are upstream's `libpib`, `test` and packaging, `pib_easy_sw.c` (a switch in the module), `pib_dma.c`, and
`pib_debugfs.c`. New are `Makefile`, `pib_compat.h`, `pib_wire.h`, `test/wire_test.c`, `test/verbs_test.c`, and the two texts.

## The changes

Port, 2026: Linux 5.15.37 to 7.3, and the 5.14 of RHEL 9, which has by backport what the driver needs and Linux's own lacks.
What differs between kernels is in `pib_compat.h`. It takes the driver number of QLogic's cards, so that rdma-core's own
`ipathverbs` is its provider.

Repairs, 2026:

- **Locks and lifetimes.** A packet with a wrong P_Key left the device locked. A QP could be found before it was whole. A UD
  send kept the pointer to an address that its program may destroy, and entries of queues were freed outside of the lock. The
  socket's callback could come after the card had gone.
- **The wire.** A packet to the multicast QP at a unicast LID, or with an odd opcode, could stop the kernel by `BUG`. An SMP's
  return path was read out of its bounds. A packet's size has now to be what its header says, and the middle packets of an RDMA
  READ lose no 4 bytes.
- **Programs' memory.** Inline data is checked and copied as a user's. The table of a protection domain is charged to its user.
  Ranges are compared without an overflow. A READ from memory that is no longer registered fails, and does not go round for
  ever.
- **RC.** A compare-and-swap ran as fetch-and-add. What a fetch-and-add adds was sent, and looked for, in the place of what to
  compare with, so it was right only between two of these cards. The waits after RNR were wrong. Lost and reordered packets
  are now asked for by one NAK for each gap, or by asking again for the rest of a READ, and a window that is full and lost no
  longer hangs. A request that the network doubled, and that comes when its memory is gone, is dropped, and does not end the
  queue pair. One whose answer has still to be sent changes nothing, and an answer that is given again does not count against
  the peer's window. Each copy of an atomic had queued one more answer, and the next atomic or READ could be refused for a
  window that was not full.
- **Ports.** The state goes only the way that the specification has it. The VLs that a manager sets are given back: OpenSM had
  else each port's link train again at each sweep, and programs heard PORT_ERR of a card that nobody had touched. A Set of
  PortInfo with the bit for extended speeds is no longer refused. P_Keys match by membership, and only the first of a new table
  is there. A card whose switch repeats that it is there asks to be let in again when that ends, with its link as it is.
- **PortSamplesControl.** A Set keeps what it was given: the answer was cleared before the question was read. The tag and the
  selectors are where the specification has them, and not 4 bytes on, where the kernel's own struct has them.
- **What it says of itself.** The CA type, firmware, revision, board and rate are parameters, one for each card, as the names
  and GUIDs are. Data counters are in words of 4 bytes. The module's version is upstream's with
  `-cuckoo` after it. A line of the log for each MAD is gone.
- **Who is listened to.** A port takes datagrams from its switch's address and port only: any program on the machine could send to
  its socket, and be the switch. Only a subnet manager's queue pair sends to QP0 and is heard there, so no program without rights
  sets a card up. A connection takes packets only from the LID that it is with. On kernels before 6.4 the driver itself keeps the
  managers' Q_Keys to those with `CAP_NET_RAW`.
- **Long queues.** A completion queue has up to 4194303 entries, as a program likes, and is made and freed without holding the
  processor. A shared receive queue is freed with interrupts on.
- **Keys and groups.** The keys of memory are random numbers of the kernel's. One queue pair more than a multicast group has room
  for is refused, and was let in before and got nothing.
- **Refused, not half done.** Second special QPs, memory of a wrong kind for atomics, and requests that RC here does not have,
  SEND with Invalidate among them: it was sent, and dropped at the other end as an unknown opcode.

## Its tests

`make test-pib` tries `pib_wire.h` with good and broken datagrams, and needs no kernel. `test/verbs_test.c` is for two machines
with a card each, and compares what arrives. It has the RC and UD operations, and what is refused. Nothing runs it but you:

```sh
cc -o verbs_test test/verbs_test.c -libverbs      # with libibverbs-dev, or rdma-core-devel on RHEL
./verbs_test mlx5_0                               # on one machine, which waits
./verbs_test mlx5_0 192.0.2.11                    # on the other, with the first one's address, by TCP port 18777
```

It ends with 1 if a check failed. It has no loss, no copies and no window that is full, and gives the queue pair all rights.
That a card drops what is not from its switch, and a connection what is not from its peer, no test here shows.

A change to the driver is worth a run in a kernel that checks itself: `CONFIG_KASAN`, `CONFIG_PROVE_LOCKING`,
`CONFIG_DEBUG_ATOMIC_SLEEP`, `CONFIG_DEBUG_OBJECTS` and `CONFIG_DEBUG_KMEMLEAK`. With Linux 6.12.117 made so, two machines ran
the test above, perftest and `rping`, IP in a partition, networks that lose, double and reorder datagrams (`tc ... netem`), cables
that were pulled, and `rmmod` right after programs were killed at full traffic. The kernel reported nothing. Nothing repeats
that run but you.

## Its audit

In December 2026 the driver was read line by line for faults of security, by an AI model in three parts: the calls of
programs, the datagrams and the thread that works on them, and management, unloading and the package. It was not an audit by
an independent firm. Two programs then ran against it on a Linux 6.12.117 that had the checks above and those for bounds and
shifts (`CONFIG_UBSAN`): one calls verbs at random, as a user without rights, from many threads and processes that are killed
at any moment, and one sends broken and hostile datagrams to the queue pairs of the first, over a million of them.

No way was found to write or read the kernel's memory, or another program's. What was found and is mended: any program on the
machine could be the card's switch, or be the subnet manager and set up cards, of other machines too; a user could have the
keys of managers on kernels before 6.4; a connection took packets from any port of the fabric; a multicast group that was full
let in more, which then got nothing; and a very long completion queue held a processor while it was made and freed.

What stays:

- **The numbers of a card's objects are for all of its users together**, so one can use them up, or a multicast group. Their
  memory is charged to who made them.
- **Who may send as the switch is believed.** Datagrams are not signed. That is whoever can forge the switch's address on the
  network, or can have its port on the computer where it runs.
- **Kernels other than 6.12** did not have the two programs. The driver as mended was loaded and tested on 6.8 and 7.3 too,
  and for 6.1, 5.15 and the 5.14 of RHEL 9 it was built.

## What it has room for

| What | At most | Where, in `pib.h` if no file is named |
| --- | --- | --- |
| Cards | 32 | `PIB_MAX_HCA` |
| A datagram | 8196 bytes. One of another size than its header says is dropped | `PIB_PACKET_BUFFER` |
| Packets that are received before those that wait to be sent have a turn | 64 | `PIB_MAX_CONTIG_RECV` |
| Protection domains, shared receive queues, completion queues, memory regions, of a card | 65535 of each, for all users together: one can take them all | `PIB_MAX_PD` and so on |
| Memory regions of a protection domain | 4096 | `PIB_MAX_MR_PER_PD` |
| Requests of a queue, posted and not completed | 16351 | `max_qp_wr` in `pib_main.c` |
| Atomics and READs of a queue pair on their way | 16, or what the program chose. A new one past it ends the queue pair | `PIB_MAX_RD_ATOM` |
| Groups that a queue pair is in | 129 | `pib_attach_mcast` in `pib_multicast.c` |
| Queue pairs in one multicast group | 128, of all users together. The next is refused | `PIB_MCAST_QP_ATTACH` |

There is no bound that is worth the name on queue pairs, which are numbered by 24 bits: what a program has the kernel keep is
charged to it.
