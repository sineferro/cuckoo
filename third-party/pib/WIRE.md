# What goes between a card of pib and its switch

This is for whoever writes another switch. It says what this directory's driver does. It was tried with two: the one in
`test/pibnetd`, and [flightpath](https://github.com/sineferro/flightpath) with `--data-listen` and `--data-port`.

## Datagrams

Each packet is one UDP datagram over IPv4. The switch listens on a port, 8432 by default, and the module's `addr` and `port` say
where. Each port of a card has a UDP socket of its own, at a port that the kernel picks.

The format is that of libhootl's package iblink, whose
[comment](https://github.com/sineferro/libhootl/blob/main/net/iblink/doc.go) has the bytes of each header and
the numbers of the commands. cuckoo's card beside QEMU has the same one, and the tests of both read its
[examples](https://github.com/sineferro/libhootl/blob/main/net/iblink/testdata/datagrams.txt). Of this driver:

- It sends 0 in the ICRC's place, and does not look at it.
- It drops a datagram whose size is not what its LRH says, and one with an LNH of 1.
- It drops one of another version, whatever else is in it, and says so once in the kernel's log.
- **BTH**: opcode; solicited (1 bit), migration (1), padding (2) and version (4); P_Key (2 bytes); a reserved byte and the QP
  (3); the acknowledge bit and 7 reserved (1 byte) and the PSN (3).

A datagram of a payload of 4096 is above 4 KiB, so on a network with an MTU of 1500 IP cuts it into fragments. Whoever loses one
loses the packet.

A switch passes a datagram on as it came, with the first sender's footer, which a card does not look at. A card takes a datagram
only if it is from the address and port that `addr` and `port` name, so a switch sends from the socket that it listens on.

## The link

What each command of the link does:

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
