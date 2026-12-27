<!-- Generated from the code by make reference. Do not edit. -->

# The keys of the file of a listed device

[The guide](../guides/listed-device.md) says what the file is for.

| Key | Value | What |
| --- | --- | --- |
| `apiVersion` | text | The version of this format: `cuckoo/v0`. |
| `kind` | text | What the file describes: `ListedDevice`. |
| `name` | text | The name of the device, for the status and the log. The machine does not see it. |
| `pci.id` | text | The vendor and the device, as `"10de:2330"`: hexadecimal in small letters. Tools and drivers go by them. |
| `pci.class` | text | What the device is for the bus, as `"030200"` for a 3D controller: the base class, the subclass and the programming interface. |
| `pci.subsystem` | text | The vendor and the number of the board, in the form of `pci.id`. It may be left out, and is `"0000:0000"` then. |
| `pci.revision` | text | The revision, as `"00"`: two hexadecimal digits. It may be left out, and is `"00"` then. |
| `pci.maxLink.width` | number | The most lanes that the device can have: 1, 2, 4, 8 or 16. |
| `pci.maxLink.speed` | text | The highest transfer rate that it can have: `2.5GT/s`, `5GT/s`, `8GT/s`, `16GT/s`, `32GT/s` or `64GT/s`. |
| `pci.link.width` | number | The lanes that the link has when nothing is broken, as in a slot that has fewer. Left out, it is `pci.maxLink.width`. |
| `pci.link.speed` | text | The transfer rate that it has then. Left out, it is `pci.maxLink.speed`. |
| `pci.memory` | list | The ranges of memory that the device asks for, if any. Nothing is behind them: a read gives zeros, and a write is lost. |
| `pci.memory[].bar` | number | Which base address register it is of, 0 to 5. One of 64 bits takes the next register too. |
| `pci.memory[].size` | text | Its size, a power of two from `4KiB` to `1TiB`. One over `2GiB` has 64 bits and is prefetchable, or no bridge has room. |
| `pci.memory[].bits` | number | The width of its address, 32 or 64. |
| `pci.memory[].prefetchable` | true or false | Whether it says that it can be read ahead. It may be left out, and is false then. |
| `vpd` | object | The vital product data. All of it may be left out: the device then has none. |
| `vpd.name` | text | The name of the product. |
| `vpd.fields` | list | Its fields, but for SN, which is `unit.serialNumber`. |
| `vpd.fields[].key` | text | The field's name: two capitals or digits, the first a capital. |
| `vpd.fields[].value` | text | Its text. |
| `unit.serialNumber` | text | The board's serial number, SN in the vital product data where there is any. `--serial-number` wins over it, and has to be given where the file has none. |
| `unit.pciSerialNumber` | text | The serial number of PCI Express, eight bytes with colons. `--pci-serial-number` wins over it. A device without one has none. |
