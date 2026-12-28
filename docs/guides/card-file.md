# The card file

A card is described by a YAML file. The program knows how a family behaves; what tells one product or one card from another is
here. Unknown keys and a second document are errors. [examples](../../examples) has some: those whose `kind` is `Card`. This
page is about network cards. [A listed device](listed-device.md) has a file of its own.

[reference/card-file.md](../reference/card-file.md) has all keys.

It begins with `apiVersion: cuckoo/v0` and `kind: Card`: [what v0 promises](attach.md#what-v0-promises). Keys are camelCase.
What `pci` has is written as [roost](https://github.com/sineferro/roost) does in its `pci` files, so that it can be taken over
from a description of a machine: numbers in small hexadecimal letters without `0x` and in quotes, and a link's speed as its
transfer rate, `32GT/s`. The port's speed has its unit too: `400Gb/s`.

## Many cards of one kind

`unit` has what is one card's own: its serial number, MAC and GUID. Each can be given by an option in its place, which wins over
the file. So one file, with or without `unit`, does for all cards of a kind:

```sh
cuckoo serve --card examples/connectx-7-ethernet.yaml --flash card1 --socket card1.sock \
    --serial-number SIM0000011 --mac 02:00:00:00:71:11 --guid 02:00:00:03:00:00:71:11
cuckoo serve --card examples/connectx-7-ethernet.yaml --flash card2 --socket card2.sock \
    --serial-number SIM0000012 --mac 02:00:00:00:71:12 --guid 02:00:00:03:00:00:71:13
```

One that neither gives is an error. A card that is served already can be [given others](control.md#swap-it). Only there can a
card have a GUID of its own beside its port's, which it has otherwise. The GUIDs of ports go by two, as a switch such as
flightpath gives the adapter behind a port the number before its port's, and refuses two cards whose numbers follow each other.

## A BlueField's network controller

[An example](../../examples/bluefield-3-ethernet.yaml) is the network controller of a BlueField-3 as the server sees it, of the
family `bluefield-3`. With `computer` in its file such a card has a computer of its own, which is a second virtual machine:
[the guide](bluefield.md) starts one. Its port is Ethernet's. With `rshim: true` below that the server
[can reset and start it](bluefield.md#reach-it-from-the-server), as in [this example](../../examples/bluefield-3-rshim.yaml).

## Firmware

The firmware in the file is what the card came with. Once another image is burnt and started, that one tells its version.

A card has one port. Images are of the format of ConnectX-5 to ConnectX-7; those of the newer format that a real
ConnectX-8 uses are not known, so nothing can be burnt to a `connectx-8`.
