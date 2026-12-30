# Bounds

What cuckoo takes in at most, and what happens past it. A driver, a peer or a switch may send nonsense or nothing, and no input
is to end the process or take its memory. [Security](security.md) says against whom. Files that you write yourself are trusted.

Each bound is named by the constant that holds it, package and name; those of `hca` are in `internal/hca` and so on. Those of
`vfiouser` are in [libhootl](https://github.com/sineferro/libhootl), which does not export each. Many are
sizes that the card tells its driver. Those are [invented](stand-ins.md), as a real card's are others.

## The machine: vfio-user

libhootl's package `vfiouser`, whose constants are on [its own
page](https://github.com/sineferro/libhootl/blob/main/docs/bounds.md#qemu-and-its-devices). A message over its limit has the
client cut off. A request over its limit is refused.

| What | At most | Constant | Past it |
| --- | --- | --- | --- |
| A message | 64 KiB of data, and 256 bytes | libhootl's | The client is cut off |
| Descriptors with a message | 8 | libhootl's | The client is cut off |
| Data in one access | 64 KiB, inside of its region | `vfiouser.MaxTransfer` | EINVAL |
| Pieces of the machine's memory | 1024, which do not overlap | libhootl's | ENOSPC, and EEXIST for an overlap |
| Interrupts of a function | 2048 of any device; the card has 64 | libhootl's, `hca.Vectors` | EINVAL |
| Time for a client at the end of the program, to take its last answer and then to see the end | 1 s for each | libhootl's | It is cut off |
| Time for a client to say its version, as its first word | 2 s | libhootl's | It is cut off |
| A saved function, each way | 256 MiB | `vfiouser.MaxState` | EFBIG, and EIO where it is to be saved |

A piece of memory has to lie inside of its file. Where a page of it cannot be had later, as the file has shrunk or the computer
has no memory left for it, the access fails and the process goes on. One machine is served at a time for each function, and a
second waits. A client is a machine once it has said its version: one that only connects gets no card powered on, and holds the
place for no longer than the time above. The machine's memory is mapped here and is not the program's own.

A function near the bounds below can hold more than may be saved. The machine cannot be saved or moved then. The card stays as it
was, and goes on when QEMU lets the machine run again. In a saved state all lists of memory keys at their longest are 192 MiB of
pages in the lowest terabyte, some 128 GiB in pages of 4 KiB, or 320 MiB of parts. The firmware images of the card are beside
them, and up to 400 KiB for each queue pair with all its requests under way.

## The card file

| What | At most | Constant | Past it |
| --- | --- | --- | --- |
| The file | 1 MiB | `cardfile.maxBytes` | It is refused |
| The file of a listed device | 1 MiB | `listedfile.maxBytes` | It is refused |
| One of such a device's ranges | 1 TiB, and none of it is this computer's memory | `listedfile.maxSize` | The file is refused |

## The driver: commands and doorbells

| What | At most | Constant | Past it |
| --- | --- | --- | --- |
| A command, each way | 256 KiB | `hca.maxCommand` | It is not delivered, with an error for its length |
| Doorbells that nobody has heard yet, of a function | 8192, one for each queue and kind, of which it can have 7231. Those for commands and for a restart always have room | `hca.maxBells` | They are lost |
| Kinds of complaints in the log, each said once | 1024 | in `hca`'s `complain` | Nothing is said |

## The driver: objects

Of each function. Past a number the driver gets the status for "no resources", and past a size that for a bad parameter.

| What | At most | Constant |
| --- | --- | --- |
| Send queues, receive queues, shared queues, receivers, tables of receive queues | 1024 of each | `hca.logQueues` |
| Completion queues | 2048 | `hca.logQueues`, doubled |
| Protection domains, transport domains and interfaces, and what else is only a number | 4096 together | `hca.logQueues`, times four |
| Event queues | 63 | `hca.logEQs` |
| Entries of an event or completion queue | 4194304 | `hca.logQueueSize` |
| Pages of all queues together, 4 GiB of the smallest | 1048576 | `hca.maxPages` |
| Requests of a work queue | 32768 | `hca.logWorkSize` |
| A request to send | 1024 bytes, of which its own length can tell 1008 | `hca.maxRequest` |
| A request to receive | 2048 bytes | `hca.maxStride` |
| Receive queues that a hash chooses among | 256 | `hca.logTable` |
| Sets of counters | 255 | `hca.maxCounters` |
| Addresses of a port's own, and of groups | 128 of each | `hca.logUnicast`, `hca.logMulticast` |
| Queue pairs | 4096 | `hca.logPairs` |
| Memory keys | 131072 | `hca.logKeys` |
| Pages or parts of a key, and of all keys together: they are kept here, in 256 MiB at most | 16777216 | `hca.logUnits` |
| Keys that are made of other keys | 4 deep | `hca.maxDepth` |
| Parts of keys that are passed for one piece of memory, of all depths together | 16777216 | `hca.maxUnits` |
| RDMA addresses of a port, where one past it is a bad index | 256 | `hca.maxAddresses` |
| Groups, and members of one | 256 and 256 | `hca.logGroups`, `hca.maxMembers` |
| A message of RDMA | 1 GiB | `transport.MaxMessage` |
| Flow tables, and groups in one | 1024 of each | `steering.maxTables` |
| Entries of a flow table | 65536 | `steering.maxEntries` |
| Groups of all flow tables together, their entries, and where these lead | 16384, 131072 and 262144 | `steering.maxAllGroups`, `steering.maxAllEntries`, `steering.maxAllDestinations` |

A key whose list no longer has room beside the others gets the status for "no resources", or, where a request in a queue makes
it longer, an error for that request. A key past its depth, or with more parts on the way, is refused as a wrong key is.
A longer message ends in an error, on whichever side it is asked for, and a longer buffer counts as one of 1 GiB. The queues lie
in the machine's memory, and the card keeps only where each of their pages is.

Linux's driver stays far below what all queues and all tables have together, by reckoning and not by a test: also with its longest
rings, a channel for each event queue and eight classes of traffic, or with every VLAN, many rules of `ethtool` and all virtual
functions.

## Frames and packets

| What | At most | Constant | Past it |
| --- | --- | --- | --- |
| What a socket takes for one frame | 16 KiB | `wire.MaxFrame` | It is cut off |
| A frame that comes, with its checksum | the port's MTU, 9022 bytes at first | `hca.maxMTU` | Dropped and counted |
| A frame before it is cut into segments | 525312 bytes | `hca.maxPacket` | The queue ends with an error |
| Flow tables that a frame goes through, on all ways that it takes together | 64 | `steering.maxSteps` | It goes only where those before have led |
| Pieces of one | 65536 | `offload.MaxSegments` | Dropped, and counted as `failedOffloads` |
| The packet in a piece | 65535 bytes, without the header if it is IPv6 | the length in its header | The same |
| Frames that wait for the cable, each way | 512 | `wire.depth` | Who sends waits, or the kernel's queue fills |
| Frames that wait in the kernel for the socket at an end of an Ethernet cable | `net.unix.max_dgram_qlen`, as it is where and when the socket is made: 512 where systemd has raised it, [10 in a new container](guides/container.md) | the kernel's | As for an end that does not take frames, below |
| Time that a function goes on sending once it is to stand still | half a second | `hca.stopIn` | The rest is sent when it goes on, and forgotten if it is reset |
| Time for the pieces of one request | half a second | `hca.requestIn` | The rest is lost |
| Frames that wait for a function that stands still | 1024, and none more once they have 2 MiB | `hca.maxHeld`, `hca.maxHeldBytes` | Dropped |
| Frames that `port/delay-frames` keeps on their way | 32 MiB, and one second | `hca.maxLateBytes`, `hca.maxDelay` | Lost; a longer delay is refused |
| Data of a packet of RDMA | 4096 bytes | `transport.MaxMTU` | A pair that is made for more has this |
| Requests of a pair under way | 256 | `transport.maxQueue` | The next waits |
| Packets of a pair that are not acknowledged | 128 | `transport.window` | The next waits |
| READs and atomics that a pair owes an answer | 64 | `transport.maxAnswers` | Dropped, and the other side asks again |
| Partitions of an InfiniBand port | 128 | `hca.maxPartitions` | The manager's request is invalid |
| GUIDs of one | 8 | `hca.maxGUIDs` | They are not looked at |

A request to send stays here until it is acknowledged, with the places of its data, of which the longest request has room
for 62. No bound of its own holds what that comes to. A program that fills all pairs of a function with such requests, against
another end that is silent, would have it take some GiB. That is an estimate and was not measured. It ends as the pairs give up.

An end of a cable that does not take frames is waited for once, for a millisecond, or a second where it is a switch. Then its
frames are dropped until it takes one again.

## The firmware

| What | At most | Constant | Past it |
| --- | --- | --- | --- |
| An image | 32 MiB | `image.MaxSize` | The update is refused |
| Sections of one | 64 | `image.maxSections` | The rest is not looked at |
| A piece of a download | 128 bytes | `registers.maxDownload` | The register is refused |

## The way to the card's own computer

For a card whose file has `rshim`. What the driver does never waits for the computer's end.

| What | At most | Constant | Past it |
| --- | --- | --- | --- |
| What the computer sent and the server's driver has not read | 64 KiB with heads | `rshim.maxWaiting` | A frame or a piece of text is lost |
| How much of that the driver is told of at a time | 256 words of 8 bytes | `rshim.fifoWords` | It is told of the rest later |
| A frame of that network, each way | 1536 bytes | `tmfifo.MaxFrame` | Dropped |
| A piece of text on the console, each way | 4096 bytes | `tmfifo.MaxText` | From the driver it is dropped, and from the computer it is cut into pieces |
| Text that a client of the console sends at a time | 4 KiB | `console.maxPiece` | It is taken in pieces |
| Pieces of text that wait for that client | 256 | `console.depth` | Lost |
| Words that wait in the boot FIFO while no stream is awaited | 512 | `rshim.bootWords` | The FIFO shows that it is full, and words are lost |
| Words of the log that the driver shows | 128 | `rshim.logWords` | The log starts anew |
| Messages for the log while the driver has it | 127 words together | `rshim.logWords` | Those that wait are lost, and later ones are kept |
| The text of a message in it | 1008 bytes | `rshim.maxSaid` | The rest is cut off |
| A line that a client of the log sends, with its level | 1 KiB | `console.maxLine` | The rest is cut off |
| Images in a stream | 256 | `bootstream.maxImages` | The stream is refused |
| A kernel | 256 MiB, in a file | `bootstream.maxKernel` | The stream is refused |
| An initramfs | 3 GiB, in a file | `bootstream.maxInitramfs` | The stream is refused |
| The kernel's arguments | 4096 bytes | `bootstream.maxArguments` | The stream is refused |
| The text behind the images | 1023 KiB, so that it adds at most 1 MiB to the initramfs with the heads of its archive | `bootstream.maxConfig` | The stream is refused |
| Time for a last word once the driver has ended a stream | 1 s | `rshim.lastWordIn` | The stream ends without it: the text behind the images lacks its last 1 to 7 bytes |
| Time for the computer to let go of the card that is to be another | 30 s | `rshim.letGoIn` | It is reset, and the card stays the one that it is |
| Time after the end of a stream in which a word is told as one that came too late | 1 min | `rshim.lateWordIn` | Nothing is said |

Images that are passed over have no bound but the four gigabytes that a head can tell, and are kept nowhere.

## The control socket

Only the user who runs the program can connect, and root. The bounds are for a client that hangs, or a script that starts too
many. Those of connections and of time are of httpserver and operator in libhootl.

| What | At most | Constant | Past it |
| --- | --- | --- | --- |
| A body | 4096 bytes | `control.maxBody` | `too-large` |
| Time that a call waits for an order | 1 min | `control.maxWait` | `bad-body` |
| Time for each MiB of a file of an order | 60 s | `control.answerIn` | The client is cut off |

## The cards in the guest

| What | At most | Constant | Past it |
| --- | --- | --- | --- |
| The file of the cards | 1 MiB | `guest.maxBytes` | The file is refused |
| Cards in the file | 32 | `guest.maxCards` | The file is refused |

The kernel module has bounds of its own: [its page](../third_party/pib/README.md) has them.
