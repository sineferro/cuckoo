# Glossary

Words as cuckoo uses them. [names.md](../names.md) has what Linux's driver calls the things of the adapter.

| Word | Meaning |
| --- | --- |
| Act | A call of the operator API that changes the card, such as `port/down` |
| Adapter | The part of a card that a network driver talks to: `internal/hca`. In flightpath it is a whole network card |
| Cable | What joins a port to another one: a Unix datagram socket with one Ethernet frame in a message, or UDP |
| Boot stream, BFB | The file that a server pushes to start a BlueField's computer. [Its guide](../guides/bluefield.md#reach-it-from-the-server) |
| Card file | The YAML file that describes one card. [Its guide](../guides/card-file.md) |
| Cards file | `/etc/cuckoo-pib/cards.yaml`, which says what cards a guest has that no PCI device is behind |
| Cold start | The card gets power, and starts with the new settings and firmware |
| Completion | What the card writes to tell a driver that a request is done |
| Control socket | A Unix socket with the operator API. [Its guide](../guides/control.md) |
| Credit | How many bytes an InfiniBand port may have sent in all, as a switch with a limit tells it |
| Doorbell | A write to the BAR by which a driver tells that there is work |
| Fabric | InfiniBand ports with their switches and a subnet manager |
| Family | What the cards of a generation have in common: `connectx-7`, `connectx-8` or `bluefield-3` |
| Fault | What is broken in the card on purpose |
| Flash | What a card keeps without power: images and settings. It is the directory that `--flash` names |
| Function | What the bus sees as a device. The physical one is the card's, and virtual ones can be given to others |
| Gateway | The way from the vendor's capability in the configuration space to the card's inside, which firmware tools take |
| GUID, LID | The fixed name of an InfiniBand port, and the address that the subnet manager gives it |
| Guest | The inside of the virtual machine that the card is in: its system and programs |
| Host | Not used for a computer here. The one that runs QEMU is called just that, or your computer. In tyto and parliament the host is the computer inside a simulated machine, whose system the guest is. In flightpath it is a computer on a network |
| Identity | The numbers that make a card this one and no other of its kind: serial number, part number, MAC and GUID. `card/identity` gives it another |
| Image | A firmware's file. Those that [`mkimage`](../guides/bluefield.md#burn-another-firmware) makes hold no code |
| Invented | What was made up, as no public source says it. [The list](../stand-ins.md) |
| Key | What names a part of the machine's memory for RDMA |
| Level | Not used here. In roost and tyto it is the version of a controller's firmware, and in flightpath and parliament how far up a switch is in its network |
| Listed device | A device that a machine lists and that does nothing. [Its guide](../guides/listed-device.md) |
| Machine | The virtual machine that the card is in. In tyto it is the simulated server |
| MAD | A management datagram of InfiniBand |
| Operator API | The calls by which a person or a program looks at the card and breaks it: [the document](operator-api.json) |
| Order | What is to happen to the card's own computer: `hold`, `boot` or `reset`. Whoever has its machine asks for it |
| Pair | A queue pair of RDMA |
| Peer | What is at the other end of an Ethernet cable. The link is up while a program has its socket |
| pib | The kernel module that gives a guest InfiniBand cards with verbs, by others and changed here |
| RoCE | RDMA over Ethernet. The card has version 2 |
| rshim | The function by which a server resets and starts a BlueField's computer, and has a console and a network with it. Its driver has the same name |
| Shared queue | Buffers that several pairs take from |
| Slot | The PCI Express port of the machine that the card is in |
| Snapshot | A machine that is saved with its card, to be loaded later |
| Subnet manager | The program that gives InfiniBand ports their LIDs and brings them up, as OpenSM |
| Unit | One card of a kind, with its serial number and addresses. In roost it is one real machine, and in parliament a position in a rack |
| Verbs | The interface by which programs do RDMA |
| vfio-user | The protocol by which QEMU uses a PCI device that is another program |
| Warm reset | The machine starts anew and the power stays |
| Worker | The goroutine that does the work of the adapter, but for a stop, a reset or a fault |
