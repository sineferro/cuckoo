# Design decisions

Why cuckoo is built the way it is. Each entry has a choice that a reader might question, and the reason for it.
[Concepts](concepts.md) and [architecture](architecture.md) come first, and
[implementation notes](implementation-notes.md) say how the code keeps these choices.

## What cuckoo is for

**Software for such cards needs a card that fails.** A real one is scarce, and does not lose its link or its firmware when a test
says so. A stand-in for the driver would test that stand-in: the driver, its tools and what is built on them are to run as they
are.

**It is held to what the driver does, and not to a real card's speed.** What it shows of throughput or latency is your computer's
processor. What is right or wrong with it is whether the driver, the tools and RDMA work.

**A project of its own.** It runs beside QEMU and needs no simulator of a server: whoever only wants a card takes only this. It
follows the driver and QEMU, and has releases of its own.

## Data and code

**The file says which card it is, and the program how such a card behaves.** Names, numbers, addresses, the link and the defaults
of the settings are in the card file. A behaviour is not: it would take a language in the file, and could not be held to the
driver by a test.

**Where roost says the same, the card file says it in roost's form.** [Roost](https://github.com/sineferro/roost) describes real
machines, and has a form for a PCI function. So the numbers, the revision and the link are written as there, and the file has a
head and keys in the same style. A card can then be written off a description of a machine. Nothing of roost is linked.

**The file of the cards in the guest has the head and the names of the card file.** `psid` is what the kernel calls `board_id` and
the module `board`, and `speed` what they call `rate`. Its `revision` is the chip's, as `pci.revision` is, and not the board's.

**What is one unit's can come from outside of the file.** A server has several cards of a kind, and a lab many servers. With a
file for each card they would differ in three lines that somebody has to keep apart.

**A family is in the program.** It is what the driver and the tools take for granted of a generation, as the chip's number and
the major version of its firmware. A file that said it otherwise would describe a card that they refuse.

**The program that serves a function knows no card.** `internal/vfiouser` speaks the protocol, and asks a `Device` for the rest.
So the protocol is tested without a card, and the card without QEMU.

**The ConnectX family is the first, and others may follow.** The card file, the settings and the operator API are that family's,
and do not pretend to be for any device.

**A second kind is a model of its own.** The listed device has a file with keys of its own, and a document of its API. It shares
with the network card what both really have: the configuration space, how numbers and links are written, the acts of the bus, and
the form of a saved state. An option or an act of the other kind is refused, and does not do nothing.

**It is called a listed device, and not a GPU.** Being listed is all that it does. The name of a GPU would promise that a driver
of one may work, and nothing in the program is about GPUs: the class and the numbers in the file say what it passes for. So it
does for an accelerator or a storage controller too.

## The threat model

**A driver, a peer or a switch may malfunction, and is not an attacker.** So everything that comes in has [limits](bounds.md).
It is no sandbox: [security](security.md) says where the lines are.

**What the card lacks it does not claim.** The driver asks a card what it can do, and does without the rest. A claim that is half
true is a fault that shows far from its cause.

## The program

**One lock for the work of an adapter.** Queues, tables and connections refer to each other in all directions, and with a lock for
each their order would be a rule that nothing checks. So one goroutine works at a time, which is the worker but for a stop, a
reset and a fault. The price is speed, which is not what the card is for.

**The time is handed in.** A connection sends again after a time, and a test of that is to take no time and to end the same way
always.

**The flash is not synced to the disk.** The guest waits for the answer, and QEMU gives up a card that takes longer than 5
seconds, which a busy disk can. The price is that a crash of the computer may damage the card's state, which is made new by
deleting it. A crash of the program does not.

**A saved state is not converted.** One of another version is refused, as a snapshot is a test's, and is made anew. The adapter
reads the version before its own too, where what that lacks is right as zeros: a port without a limit.

**One line of JSON says that it serves.** Whoever starts it waits for that, and not for files to appear. It comes once all
sockets are there.

**A cable of the wrong kind is refused.** A port that cannot come up is otherwise found much later, in the guest. What the port is
follows from the settings in the card's flash too, as a real card's does, so they are asked and not only the file.

**The operator API is as at every layer above.** Tyto drives a machine and flightpath networks in the same way: an act is a
`POST` of a noun and a verb with all in its body, `status` says what is so, a refusal has a fixed word, and huma makes the
document of the code. Whoever has driven one can drive a card. HTTP goes over the Unix socket, whose rights are the guard: a
card is on the computer of its machine, and a port would need a token for nothing.

**The status shows a fault as the act that made it.** Its members are the acts by name with what is left of each. So a test sees
at once that nothing is broken, and nobody has to learn two words for one thing.

**A link that is mended is one whose body is empty.** What is left out is the best. A width of 0 is refused, since it means a
link that is down in tyto's API.

**Who the card is can be said while it is served, and only by whoever has the slot.** A swap in a simulated machine gives the slot
another card, with numbers that the machine's side draws. The program could be started again with other options, but whoever plugs
the card in is often not who started it. So `card/identity` takes them. It says who the card is and does not swap the flash, as
that has a directory of its own, which can be given to a new server.

**A card in use stays who it is.** A driver reads the numbers once, so a change under way would be seen by half. It is refused,
and not kept for later: whoever asks would take it for done.

**The identity is not kept.** The file and the options say who a card is when it starts. A third place that wins over them would
have to be found and deleted by whoever wonders why.

## The card

**A program beside QEMU, over vfio-user.** So the computer that runs QEMU needs no driver, no kernel module and no root, and in
the guest is nothing of ours: the usual driver finds a PCI device.

**The judge is Linux's own driver, unmodified.** The checks in virtual machines run it, with the tools that people use.

**Facts from public sources, and no code from them.** [names.md](names.md) names the files. No vendor's binary, firmware or
driver package is fetched, run or shipped.

**What is made up is listed.** What a real card does and nobody has shown is in [stand-ins.md](stand-ins.md), and for the cards in
the guest in [their guide](guides/guest.md), so that nobody takes it for known.

**The card names no program at its other end.** What goes over a cable is all that a switch and the card share, so another
switch can be written from [that](../third_party/pib/WIRE.md).

**A card with a computer has three adapters, joined by cables.** The server's function and the computer's two are of machines that
start, stop and reset apart, so each has an adapter with its own port and lock. What joins them is a cable inside the program, and
the mode is where the cables end. One adapter for all would need each of its rules to ask which machine it is about. The price is
that nothing but frames goes between them: for offload the computer's side will have to rule the server's adapter.

**What the server does to that computer is an order that somebody asks for.** The computer's machine is another program's, and
cuckoo names none. So it does not reach out for one: it says at its control socket what is to happen, and whoever has the machine
asks. The price is a question that stays open. An asker that was away is told the last order alone, which is all that
counts. One that asks for the first time is told whether the computer is held, as nothing else would say so.

**A stream goes to files, and never into memory.** It may have a gigabyte and more, and comes in words of 8 bytes.

**The mode is a setting and nothing else.** A real card's tools change it as one, so a second place for it could disagree.

**The errors of PCI Express stay in the registers.** vfio-user has no message for a root port, so the guest's kernel does not hear
of one.

**A card without a credit waits in its queue pairs.** InfiniBand holds a packet back before it leaves, so nothing is lost for want
of room. Here a packet is not even made: its request stays in the program's queue, which fills up as a real one does, and what
waits takes no memory. Dropping it would leave the rest to the connections, which send again after a time and end when that
happens too often.

**Who waits goes on with the rest of its turn.** Credits come in pieces of any size. If a pair that ran out of them went behind
the others, or began a new turn, its share would hang on that size.

**The answer to a manager's question does not wait.** Where it needs a credit, as who asked did not use queue pair 1, and there is
none, it is dropped. It has no queue, and whoever asks for counters asks again.

**The wait for a lost packet is 16 ms at least**, whatever the program chose, for a machine whose processors have other work.

## In the guest

**What runs in the guest shares its command line and the reading of files with the card, and nothing else.** `internal/program`
and `internal/yamlfile` are the same for both, so that commands, exit codes, versions and what is wrong with a file are alike.

**The program is in the package of the driver.** The module takes its cards as options, one list for each property, and a mistake
in them shows late. `cuckoo-pib` checks a file and writes the options, and refuses a name that a real card may have. The unit
needs it at each boot, so it is in the one package, which is therefore one for each architecture. A script in its place would have
to read YAML.

**rdma-core's own provider.** The driver pib has the interface of QLogic's old cards, whose provider each distribution ships. One
of cuckoo's would be bound to one version of rdma-core, by an interface that is private, and would have to be built for each.

**The driver as source, by DKMS.** One package is then for all kernels that it supports, and for a new one it is built again.

**Copies of small things.** flightpath and owlet have `internal/program`, `internal/yamlfile` and `internal/reference` too. They
are too small to have one project depend on another for them, so a mend goes to all three. Of `internal/yamlfile` only
`decode.go` differs.

**A small copy around huma.** `internal/control` does in one file of its own what flightpath's package `operator` does for
larger APIs: the form of a refusal, and a document that has each of them. This API has no token, no names in a path, no query
and no types of others in it, which is most of that package. So a copy of what is left is less than a dependency on a project
that simulates networks.

## The repository

**A test holds the layers, and not depguard.** The table in `layers_test.go` is closed: a package that has no place there fails.

**The reference is generated.** A call, a key or an option says what it is where it is defined, and `make reference` writes the
page. So the page cannot say something else than the code.

**No cgo in `cuckoo-pib`**, so that one build does for every distribution.

**The changes to the driver pib are a patch too.** What was changed in the work of others can then be read, line by line, and a
test holds the patch to the files.
