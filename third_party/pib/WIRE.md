# What goes between a card of pib and its switch

This is for whoever writes another switch. It says what this directory's driver does. It was tried with two: the one in
`test/pibnetd`, and [flightpath](https://github.com/sineferro/flightpath) with `--data-listen` and `--data-port`.

## Datagrams

Each packet is one UDP datagram over IPv4. The switch listens on a port, 8432 by default, and the module's `addr` and `port` say
where. Each port of a card has a UDP socket of its own, at a port that the kernel picks. All numbers are big-endian.

| Bytes | What |
| --- | --- |
| 8 | LRH |
| 40 | GRH, only with LNH 3 |
| 12 | BTH, and after it the headers of its opcode, the payload, and 0 to 3 bytes of padding |
| 4 | the ICRC's place. A card sends 0 and does not look at it |
| 8 | the footer: the sending port's GUID, in the place of the VCRC |

The headers are those of the InfiniBand specification, volume 1, but for the order of the LRH's fields. There it begins
with the byte of the VL and that of the SL, and DLID, length and SLID follow. Here it is another:

- **LRH**: DLID (2 bytes); VL (4 bits) and link version (4 bits, 0); SL (4 bits), 2 bits reserved and LNH (2 bits); SLID (2
  bytes); 5 bits reserved and the length (11 bits). The length is in words of 4 bytes, from the LRH to the ICRC's place, and
  without the footer. So a datagram has 4 x length + 8 bytes, and a card drops one of another size. The most is 8196.
- **LNH**: 2 is BTH, 3 is GRH and BTH, and 0 is a command of the link, below. A card drops 1.
- **GRH**: its payload length and next header are 0. A switch has no need of them.
- **BTH**: opcode; solicited (1 bit), migration (1), padding (2) and version (4); P_Key (2 bytes); a reserved byte and the QP
  (3); the acknowledge bit and 7 reserved (1 byte) and the PSN (3).

The link version is that of this format, and is 0. It goes up when an older reader would take something for what it is not. A card
drops a datagram of another version, whatever else is in it, and says so once in the kernel's log. cuckoo's card beside QEMU
has the same format. [datagrams.txt](../../internal/infiniband/testdata/datagrams.txt) has examples, which the tests of both read.

A datagram of a payload of 4096 is above 4 KiB, so on a network with an MTU of 1500 IP cuts it into fragments. Whoever loses one
loses the packet.

A switch passes a datagram on as it came, with the first sender's footer, which a card does not look at. A card takes a datagram
only if it is from the address and port that `addr` and `port` name, so a switch sends from the socket that it listens on.

## The link

A command has LNH 0, both LIDs 0xFFFF, a length of 3, and 4 bytes after the LRH. It has no BTH and no ICRC. With the footer it
is 20 bytes. The last two below have a length of 5, a total of 8 bytes more, and 28 bytes with the footer.

| Command | From | What it does |
| --- | --- | --- |
| 1 CONNECT | card | Asks to be let in. The footer says who it is, and the datagram's source where it is |
| 2 CONNECT_ACK | switch | The port's link is up: physical state LinkUp, state Init |
| 3 DISCONNECT | card | It goes: the module is unloaded |
| 4 DISCONNECT_ACK | switch | The port's link is down |
| 5 SHUTDOWN | switch | The same, unasked: a cable that is pulled |
| 6 WAITS | card | It keeps to credits, and has sent so many bytes in all. This driver never says so |
| 7 CREDIT | switch | A card that says WAITS may have sent so many bytes in all. This driver passes over it |

The last two are of a switch that limits its cables. cuckoo's card beside QEMU has them, and
[flightpath's page](https://github.com/sineferro/flightpath/blob/main/docs/reference/credits.md) says how a card keeps to them.

- **Joining.** A port that is down sends CONNECT at once and then each second until there is an answer. The switch keeps the
  GUID and the source address, gives it a port, and answers. A second CONNECT of a GUID that it knows is from a card that was
  reset: it takes the new address, and has its own side of the link go back to Init.
- **Leaving.** The card sends one DISCONNECT and waits for nothing. A guest that is killed sends none.
- **Link lost.** At SHUTDOWN or DISCONNECT_ACK the port is Down and Polling, LinkDowned goes up by one, and programs hear
  PORT_ERR if it was Active. It then asks with CONNECT each second. A switch whose cable is out leaves that unanswered, and has
  it back in by CONNECT_ACK, unasked or as the answer.
- A CONNECT_ACK to a port whose link is up changes nothing of the link. It tells the card that the switch is there.
- **A switch that repeats itself is missed.** One may send a card CONNECT_ACK again and again, unasked, at least each second.
  After 3 seconds without one the card sends CONNECT each second, also while its link is up, until there is an answer. Nothing of
  the link changes by that. So a switch hears where the card is after it was started anew, or after a NAT on the way changed the
  card's address. Other packets do not count, as a card gets its own multicast back.
- **One that does not is never asked again** by a card whose link is up, as it may take a CONNECT for a card that was reset:
  `pibnetd` does. The exception is one CONNECT after an answer that came twice. When it is gone the card keeps its state. After
  a new start such a switch does not know its cards: their modules have to be loaded again, or it has to keep each card's address
  and send SHUTDOWN and then CONNECT_ACK.

## A port's state

Init comes with the link. The subnet manager sets Armed and then Active by Set(PortInfo), only in that order. When it asks for
Down on a link that is up, the link trains again at once, and the port is in Init. A port that is down stays so, whatever it
asks. The physical state in a Set is ignored. OpenSM asks for Down when a port's MTU or operational VLs are not what it set them
to, so a switch has to give back both as they were set. Bit 31 of PortInfo's attribute modifier is no part of the port's number.

In Init and Armed a port sends and takes only packets to QP 0. In Active it sends and takes all. A LID from 0xC000 on is
refused.

## What a switch has to do

- **Unicast**, a DLID of 1 to 0xBFFF: by its forwarding table, which the manager sets. A card sends the switch what is for
  itself too, and has to get it back.
- **Multicast**, from 0xC000 to 0xFFFE: to each port in the table but the one that it came by. The card gives its own programs
  their copy itself.
- **Management.** SMPs go to QP 0 with DLID 0xFFFF by directed route, or by LID. The switch answers for itself NodeInfo,
  NodeDescription, SwitchInfo, PortInfo, the forwarding tables and the P_Key tables, does the hops of the others, and sends the
  manager trap 128 when a link comes or goes. PerfMgt goes to its LID at QP 1.
- **P_Keys**: a card checks them, as below. `pibnetd` does not.

A card drops what is not for its LID, counts what has a P_Key that is not in its table, and compares by partition: the low 15
bits are the same, and one of the two is a full member. QP 0 has no check. To begin with its table has 0xFFFF alone.

## What a card sends

RC and UD, by the specification's opcodes. No UC, RD, XRC or atomics on other sizes than 8. What differs from a real one:

- Opcode 0x80 is pib's own. A requester sends one for each 22 answers of RDMA READ that come, wanted or not, and the
  responder waits for one after 65 answers. It is a BTH with no more after it.
- A sender has at most 65 packets on the way for a QP, and then waits for an answer. But each RDMA WRITE begins the count anew,
  and so does whatever the program posts. So many small messages are bounded by the length of its queue alone.
- A NAK for a sequence error has the PSN that was expected. It acknowledges what is before that, and comes once
  for a gap. A gap in the answers of a READ has the requester ask again from there.
- The MSN in an AETH is always 0.

## What is lost

UDP may lose, double and reorder. RC notices each of these and sends again, by a NAK or after the QP's timeout, so a switch may
drop what it will. UD and the management datagrams are not sent again. A burst can be megabytes: give the socket of a switch a
receive buffer of 32 MiB, or many packets go there. This driver has no flow control by credits, and none of its counters shows
one.
