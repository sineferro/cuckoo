# Security

What cuckoo protects, against what, and where the lines are drawn. [SECURITY.md](../SECURITY.md) says how to report a
vulnerability, and what is one.

## Threat model

- **It is for tests.** It is not meant to keep a hostile guest or network in check.
- **A driver, a peer or a switch may malfunction.** They may send nonsense, too much, or nothing. That is not to end `cuckoo`,
  hang it or take its memory: [bounds](bounds.md) has the limits.
- **Whoever starts it is trusted**, and so are the card file and the card's directory.
- **Whoever may write to the control socket may break the card.** That is what it is for. It asks for no token, and is never on
  the network. A client that hangs, or many at once, do not stop the card: [bounds](bounds.md#the-control-socket).

## The card beside QEMU

- **An ordinary user runs it.** It needs no root, no driver and no kernel module on the computer that runs QEMU.
- **It opens what the options name**, and nothing else: the card file, the card's directory, the sockets, and the switch's
  address.
- **Sockets are the user's alone.** They are made with a mask that lets no other user connect. If another program listens on
  a path, `cuckoo` refuses it, and a socket that a killed program left is used again. At its end the program removes the sockets
  that it made, and not what somebody has put in their place.
- **The card's directory** is made for the user alone, and so are the files in it. A lock keeps a second server out.
- **What a server pushes to a BlueField's computer**, the text of its `bf.cfg` too, is in the card's directory in files without a
  name, which are gone with the next order or with the program. The control socket gives it to whoever may open that.
- **The console of that computer** asks for no password: who may open its socket has what the computer's system lets a console do.
- **The machine's memory** is what QEMU shares, and no more. An access outside of it fails. A piece that goes past the end of its
  file is refused, and an access to a page that is gone fails.
- **An image is never run.** Its checksums and its chip are looked at, and
  [its signature is not](stand-ins.md).
- **A saved state is checked** before anything of it is used: a checksum over all of it finds damage, and the version, the card
  and the function have to be the right ones. The checksum is against damage and not against an author: whoever may write the
  file is trusted as the one who starts `cuckoo` is. The state holds the flash and what was on its way, and is as secret as the
  machine's memory.
- **The cable has no protection.** What an InfiniBand port sends goes over UDP as it is, and nothing shows who sent a packet.
  Keep that network to the lab.

## The cards in the guest

- **What is real is never hidden.** A card with the name of a device of the kernel's is refused.
- **Nothing happens where nothing is meant to.** Without the file no module is loaded.
- **Other users of the machine** can open the cards, as they can real ones. The driver is of 2013. It was
  [audited](../third_party/pib/README.md#its-audit) in December 2026, by an AI model and with random calls and datagrams, and
  what was found is mended. No way was found from there to the kernel's memory or to another program's. One user can still
  take what a card has for all: the numbers of its objects, and the places in a multicast group.
- **A card listens to its switch only**: a datagram from another address or port is dropped, and counted. No program without
  rights can send to a card's management, unless the switch is on the same machine and not running: then a program could have
  its port.
- **The options for the module** are held to letters, digits and a few signs, as modprobe parts them by spaces.
- **The cards of `cuckoo-pib` send over UDP**, not encrypted, and nobody is asked who it is. Have them on a network of their own.
  [The guide](guides/guest.md#what-the-network-has-to-do) says what that network has to do.

## What is built

- **Only listed modules are linked.** A program that links another is not released: `scripts/check-release-binary.sh` holds
  each to its own list.
- **A release refuses** a commit that is not on `main` or has not passed every workflow there. It is built from the sources alone,
  without a cache. Each build of `cuckoo` has an SBOM, and all files are in one list of checksums. They are attested where the
  repository is public.
- **Real data stays out.** Captures of real machines hold names, addresses, serials and secrets, and have no place in the code,
  the tests or an issue. [CONTRIBUTING.md](../CONTRIBUTING.md#keep-real-data-out) says how to speak of a value.
