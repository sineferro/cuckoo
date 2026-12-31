# How it works, and why this way

What the mechanisms guarantee that a contributor is most likely to trip on, and what breaks if they are made simpler.
[Design decisions](design-decisions.md) has the choices behind them.

## One lock for the work, and doorbells that only leave a note

**Guarantee.** An access of the BAR never waits for work. A doorbell leaves a note and wakes the worker.

**How.** The adapter has two locks. The one of the front is for what an access needs: the segment and the notes. The other is for
all else, and whoever holds it may work. Mostly that is the worker. `Quiesce` does what is left of a function's commands and
requests on the goroutine that calls it, a reset may send a last word on the cable, and a fault of the port writes events. A
doorbell that rings again before it was heard is still one note.

**Trap.** So an access can wait for work after all: one of the configuration space that resets the function. It waits for
the worker's turn, which has a bound, and then for what the function had left to do. A queue of ordinary requests is thousands of
frames, and each may wait a millisecond for a slow end of the cable, which would be longer than the 5 seconds that QEMU waits for
the card. So `Quiesce` stops sending after `stopIn`, between two requests. The doorbell is noted again, is saved with the rest,
and is heard after `Resume`. One request alone has `requestIn` for its pieces, and those after that are lost. All this is safe
because nothing under the lock waits for the machine: its memory is mapped, an interrupt is a write to an eventfd, and the cable
drops what it has no room for. A `hca.Host` that asked the machine and waited would never have its answer.

**Trap.** The locks have an order. The adapter's comes before its front, and before the card's, since a command may reach the
card's registers. So the card asks nothing of an adapter with its own lock held, with one exception: `Master` takes no lock, and
is called under the card's, or the adapter could hear last of a command register that is no longer there. What tells an adapter
to stop or to go on has a lock for each function, which comes before all of these.

**Trap.** The card's lock is held while an image is checked and written. So an access of the BAR does not take it: whether the
card is on the bus is an atomic value of its own.

## Time

**Guarantee.** Nothing that the card does goes by the machine's clock but through the clock that it is given, one
of libhootl's package `clock`, and a test drives that. Only the deadlines of sockets are the machine's, and in libhootl's package
`program` the second in which another signal does not yet cut the clean-up short.

**Trap.** The worker looks at the time between any two turns, since its work has no end while a driver asks for it faster than it
is done.

## The end under a machine

**Guarantee.** A program that ends by a signal has each machine see an end of file at its socket, and never a reset, on which QEMU
11.2.0 aborts.

**How.** libhootl's `vfiouser` ends each connection so, as [its
notes](https://github.com/sineferro/libhootl/blob/main/docs/implementation-notes.md#a-pci-function-for-a-virtual-machine-pcievfiouser)
say. The program waits for this at all sockets. QEMU takes the end of file, but keeps its socket open, so the second that a client
has to go is mostly used up.

## The cable

**Guarantee.** A peer that has stopped does not stop the card. The first frame that it does not take is waited for, and those
after it are not, until one is taken again.

**How.** `Send` puts a frame into a queue, and a goroutine sends from there. `Busy` tells that the queue is more than half
full, and `Ready` that there is room again, so the worker does something else meanwhile.

**Trap.** Frames that come are not taken from the kernel while the card is busy. The other end then notices, as it would with a
wire.

## Credits

**Guarantee.** An InfiniBand port whose switch has a limit sends no more than it was allowed to, and never waits for good.

**How.** Both sides count all bytes since some moment. The port says how many it has sent, by `WAITS`, and the switch how many it
may have sent, by `CREDIT`: [the format](../third-party/pib/WIRE.md#the-link). The port says it after each word that the link is
there, and every 10 ms while a packet waits, so a word that is lost is made up for. After 3 s without a credit it goes on without
a limit, as the switch may be one that knows of none, and warns in the log. `internal/hca/credits.go` is all of this
but for the queue pairs.

**Trap.** `WAITS` goes through the cable's queue, behind the packets that it counts. If it overtook them the switch would count
them twice, and allow too much.

**Trap.** The 3 s begin when a packet has to wait, or with a credit, whichever is later. By the last credit alone, a card that had
nothing to send for a while would be free of its limit at once.

**Trap.** One packet that waits has all behind it wait, smaller ones too, or a long one might never have its turn. What does not
leave the port, and what is for a manager, goes on: else a manager could not mend a port that is held up.

**Trap.** `serve` tells the worker of more to do only for pairs that are not held back. Otherwise it would go round without an end
until the next credit.

**Trap.** The time of a connection for an answer stands still while its next packet waits, and begins anew when that is sent. It
would otherwise run out for a message whose end, which asks for the answer, is still here, and all of it would be sent again.

## The flash

**Guarantee.** A server that is killed at any moment leaves in the card's directory either what was before a change or what is
after it.

**How.** A file is written beside its place and renamed. An image has its checksum for a name, and `flash.json` names the
images that count. So the images are written first, then `flash.json`, and what it no longer names is removed last.

**Trap.** To check an image takes its whole length, for the longest tens of milliseconds and more, and a start of the card asks
for its version once for each function. So the flash holds an `image.Image`, which only a parse makes, and what it says of itself
is kept in it. Bytes that somebody would have to parse again have no place there.

**Trap.** Nothing is synced to the disk. The guest waits for the card's answer, and QEMU gives up a card that takes longer than
5 seconds, which a busy disk can. So a crash of the computer itself, unlike one of the server, may damage the flash. Then
delete the directory, and the card is as new.

**Trap.** The settings outlast the card file that they were made with. One that the file no longer allows, as more virtual
functions than there are, is left out at the start and logged. A saved state with such a setting is refused, as the machine has
already seen the card that goes with it.

**Trap.** An update takes the room of the pending image. So from its first moment there is none, whether the update ends well or
not.

## The state of a snapshot

**Guarantee.** A state that was damaged on its way is refused, and one of a version that is not known, or of another card or
function too, before the card has changed.

**How.** What the card saves is encoded by `encoding/gob`. libhootl's `vfiouser` puts the function's own part before that, with a
checksum and both versions, of which the card's is `stateVersion` in `internal/device`. It [looks at these
first](https://github.com/sineferro/libhootl/blob/main/docs/implementation-notes.md#a-pci-function-for-a-virtual-machine-pcievfiouser),
and only then does gob see the state. The adapter's part has a version too (`version` in `internal/hca`), and a check of its own,
`sound`, for the lengths of its queues.

**Trap.** What says that a state is sound is the checksum. `sound` does not look at everything, so a state that somebody makes up,
with a checksum that fits, may end the process.

**The card is the one that was saved**, by its name in the file and all of its identity, which stand together in the state. A
machine has read these numbers, and its driver keeps them, so with another MAC or GUID it would go on with half of each.

**Trap.** gob leaves out a field that it does not know, and says nothing. So whatever is saved for a snapshot changes the number
of the version, or an old state loads with zeros.
`TestSavedForm` of each package holds the fields that are saved, down to those of a connection in `internal/transport`, to that
number. It also finds a field that gob does not save at all, as one with a small letter.

## Another identity

**Guarantee.** A machine finds one card or the other, and never the serial number of one with the MAC of the other.

**How.** The numbers stand in the card, the registers and the adapter. `Card.Identify` holds all functions while it changes the
three, and a function says that it is attached before its adapter has the machine. So a machine that comes meanwhile waits, and
the power that it brings has the configuration space made anew.

**How, on InfiniBand.** The switch knows a port by its GUID. A port that goes says so, but not if the switch had never answered,
or if the link was held down. The adapter remembers that it has asked for the switch, and takes that back with the old GUID
before it has the new one. What the switch had sent to the old one is dropped.

## Turns

**Guarantee.** A function cannot keep the others from the cable.

**How.** A function does a part of its work and then the next has its turn, and the one that filled the cable's queue is behind
the others the next time.

## The version of a build

**Guarantee.** A program says the commit that it was built from, after its tag if it has one.

**How.** `scripts/version.sh` runs libhootl's script of that name, which asks git, or in an archive the file
`scripts/archived.txt`, which git fills in. The build hands that to the linker, as `stamped` of the package `main`. Without it
the program says what Go knows.

**Trap.** `-trimpath` keeps `-ldflags` out of what a program tells of its build. A stamp whose name is wrong is lost in
silence, so `go tool release check` looks for the version in the program itself.

## The driver pib

**Guarantee.** `third-party/pib/changes.patch` is what was changed in upstream's files.

**How.** `make pib-changes` takes upstream's files from the last commit, by undoing the patch there, and compares them with those
that are here. `TestPibChanges` fails where the patch and the files differ.

**Trap.** So a change to the driver and its patch belong in one commit.
