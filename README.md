# cuckoo

<img src="docs/cuckoo.svg" alt="" width="150" align="right">

[![ci][ci badge]][ci] [![integration][integration badge]][integration]
[![Belfry Nightly][nightly badge]][nightly] [![release][release badge]][releases]

[ci badge]: https://github.com/sineferro/cuckoo/actions/workflows/ci.yml/badge.svg?branch=main
[ci]: https://github.com/sineferro/cuckoo/actions/workflows/ci.yml?query=branch%3Amain
[integration badge]: https://github.com/sineferro/cuckoo/actions/workflows/integration.yml/badge.svg?branch=main
[integration]: https://github.com/sineferro/cuckoo/actions/workflows/integration.yml?query=branch%3Amain
[nightly badge]: https://github.com/sineferro/belfry/actions/workflows/nightly.yml/badge.svg?branch=main
[nightly]: https://github.com/sineferro/belfry/actions/workflows/nightly.yml?query=branch%3Amain
[release badge]: https://img.shields.io/github/v/release/sineferro/cuckoo
[releases]: https://github.com/sineferro/cuckoo/releases

Cuckoo simulates PCI Express cards for virtual machines. It is a program that runs beside QEMU and gives a virtual machine a card,
over vfio-user. The computer that runs QEMU needs no driver, no kernel module and no root for it, and faults can be simulated on
demand.

The cards are network cards of the ConnectX family. Linux's own unmodified driver works with them, over Ethernet, with virtual
functions, or over InfiniBand. They support RDMA, and work with firmware tools such as `mstflint`. There is a BlueField-3 too,
whose own computer is a second virtual machine. The server resets and starts that by the open driver `rshim`.

There is a second kind, [the listed device](docs/guides/listed-device.md): one that the machine lists and that does nothing. Its
example is a GPU, for software that takes stock of a server's hardware. No driver works on it.

**Use it** to test software that depends on such cards, such as driver tools, installers, agents and MPI jobs, when you have no
card, or need one that fails on command.

For a machine that cannot be given a device there is a second way: [the driver in the guest](docs/concepts.md#which-one), of the
package `cuckoo-pib`.

The card is made from public facts and has never been compared with a real one. [What is invented](docs/stand-ins.md) lists what
had to be made up.

## Where this fits

- **It needs** QEMU, any that has the device `vfio-user-pci`. It runs alone with that.
- **Used by** [tyto](https://github.com/sineferro/tyto), which simulates a server and can give the server's virtual machine
  this card, and [parliament](https://github.com/sineferro/parliament), which runs many such servers as one site.
- **Works with** [flightpath](https://github.com/sineferro/flightpath), which simulates networks and can be the switch at the
  other end of the cable, and with [owlet](https://github.com/sineferro/owlet), which shows a guest the state of its simulated
  server. [belfry](https://github.com/sineferro/belfry) has labs that use all of them.

## Start here

Read [the concepts](docs/concepts.md) first. Then pick what you want to do:

1. **Give a machine of QEMU's a card**: [attach it by hand](docs/guides/attach.md). It needs QEMU 10.1 or newer, for Linux. If
   `qemu-system-x86_64 -device help | grep vfio-user-pci` prints a line, yours is new enough. Debian 13 and Ubuntu 24.04 have
   older ones; [the guide](docs/guides/attach.md#qemu) says where there is another.
2. **Have a server with the card in a CI job**: [examples/ci](examples/ci/README.md) is a script that does all of it. It starts
   the server by [tyto](https://github.com/sineferro/tyto), which simulates the server's management controller (BMC).
3. **Describe another card**: [the card file](docs/guides/card-file.md).
4. **Have a machine list a GPU** that is not there: [a listed device](docs/guides/listed-device.md).
5. **Have a BlueField with a computer of its own**, which the server's traffic passes, and which the server can
   reset and start: [its guide](docs/guides/bluefield.md).
6. **Break the card**, or look at it: [the control socket](docs/guides/control.md).
7. **Run the card in a container**: [its image](docs/guides/container.md).
8. **Give cards to a guest without a PCI device**: [cards in the guest](docs/guides/guest.md).

A [release](https://github.com/sineferro/cuckoo/releases) has `cuckoo` for Linux and the BSDs, its container image, and
`cuckoo-pib` for the guest. Until there is a version 1, names, formats and exit codes may change with a release:
[what v0 promises](docs/guides/attach.md#what-v0-promises).

## The commands

```text
cuckoo serve --card FILE --flash DIR --socket PATH   serve a card to QEMU, until a signal
cuckoo serve --card FILE --socket PATH               serve a listed device, which has no flash

cuckoo-pib options --cards FILE                    in the guest: print the options by which the kernel's module pib makes
                                                   the cards of a file, which its unit does by itself
```

## Read

- Concepts: [what the pieces are](docs/concepts.md), [how it is put together](docs/architecture.md),
  [how data moves](docs/data-path.md), [security](docs/security.md), [bounds](docs/bounds.md),
  [design decisions](docs/design-decisions.md), [how it works, and why this way](docs/implementation-notes.md).
- What it is not: [what is invented](docs/stand-ins.md), and where it differs from a real card knowingly;
  [what comes next](docs/next.md), and what it has not; [the driver's names](docs/names.md), and where the facts are from.
- References: [commands](docs/reference/cli.md), [exit codes](docs/reference/exit-codes.md),
  [the card file's keys](docs/reference/card-file.md), [the operator API](docs/reference/operator-api.json),
  [the keys of a listed device's file](docs/reference/listed-device-file.md),
  [a listed device's API](docs/reference/listed-device-api.json),
  [the driver's commands](docs/reference/driver-commands.md),
  [the firmware's registers](docs/reference/firmware-registers.md), [glossary](docs/reference/glossary.md).
- References for the guest: [commands](docs/reference/pib-cli.md), [exit codes](docs/reference/pib-exit-codes.md),
  [the cards' file](docs/reference/guest-cards-file.md).
- Contributing: [CONTRIBUTING.md](CONTRIBUTING.md), [how cuckoo is laid out and tested](docs/development.md),
  [checks in virtual machines](e2e/README.md).

## Build and test

You need Go 1.27. `make check` needs Linux, a C compiler and python3 too, and a clone: an unpacked archive will not do, as some
checks ask git for the files.

```sh
go build -o bin/cuckoo ./cmd/cuckoo     # the card
make check                              # build, lint and test, and what else needs no virtual machine
make packages                           # the package for the guest, into local/packages
make help                               # all targets
```

## License

Apache-2.0, see [LICENSE](LICENSE) and [NOTICE](NOTICE), but for `third-party/pib`: GPL version 2 or the OpenIB.org BSD licence
(`GPL-2.0-only OR BSD-2-Clause`), as [its own text](third-party/pib/LICENSE) says. The package `cuckoo-pib` has that driver, and
a unit, scripts and an example that are under Apache-2.0. The names of cards, tools and drivers belong to their makers, who have
no part in this.
