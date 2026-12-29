<!-- Generated from the code by make reference. Do not edit. -->

# The keys of the card file

[The guide](../guides/card-file.md) says what the file is for.

| Key | Value | What |
| --- | --- | --- |
| `apiVersion` | text | The version of this format: `cuckoo/v0`. |
| `kind` | text | What the file describes: `Card`. |
| `family` | text | `connectx-7`, `connectx-8` or `bluefield-3`: the chip's number, the major version of its firmware, its fastest link. |
| `name` | text | The name of the card, as tools print it. |
| `description` | text | The product name in the vital product data, as tools print it. |
| `partNumber` | text | The board's part number, PN in the vital product data. |
| `boardRevision` | text | The board's revision, EC in the vital product data. That of its chip is `pci.revision`. |
| `vpd` | list | More fields of the vital product data. It may be left out. |
| `vpd[].key` | text | The field's name: two capitals or digits, the first a capital. |
| `vpd[].value` | text | Its text. |
| `pci.id` | text | The vendor and the device of the physical function, as `"15b3:1021"`: hexadecimal in small letters. |
| `pci.vfId` | text | The same of the virtual functions. The vendor is that of the physical one. |
| `pci.subsystem` | text | The vendor and the number of the board, in the same form. |
| `pci.revision` | text | The revision of the physical function, as `"00"`: two hexadecimal digits. It may be left out, and is `"00"` then. |
| `pci.maxLink.width` | number | The lanes of the link at best. |
| `pci.maxLink.speed` | text | The transfer rate of the link at best: `2.5GT/s`, `5GT/s`, `8GT/s`, `16GT/s`, `32GT/s` or `64GT/s`. |
| `firmware.version` | text | The version, such as 28.99.1000, starting with the family's major version. |
| `firmware.built` | text | The date of the firmware, such as 2026-01-31. |
| `firmware.psid` | text | The board's configuration, up to 16 characters: images for another are refused by the tools. |
| `port.type` | text | `ethernet` or `infiniband`, unless a setting says otherwise. An InfiniBand port has no virtual functions. |
| `port.speed` | text | What the port says that it runs at, such as `400Gb/s`. |
| `port.lanes` | number | Over how many lanes, such as 4. |
| `sriov.enabled` | true or false | The default of the setting SRIOV_EN. All of `sriov` may be left out: the card can then have no virtual functions. |
| `sriov.defaultVfs` | number | The default of the setting NUM_OF_VFS. |
| `sriov.maxVfs` | number | What NUM_OF_VFS can be raised to, up to 127. |
| `computer.mode` | text | The default of the setting INTERNAL_CPU_OFFLOAD_ENGINE. With `dpu` the computer has the port, and passes on what the server sends and gets. With `nic` the server has it. |
| `computer.rshim` | true or false | Whether the server has the function rshim, by which it resets that computer, starts it from a stream, and has a console and a network with it. It may be left out, and is `false` then. |
| `unit.serialNumber` | text | The board's serial number, SN in the vital product data. `--serial-number` wins over it. |
| `unit.mac` | text | The port's address: six bytes with colons, in quotes if YAML would take them for a number. `--mac` wins over it. |
| `unit.guid` | text | The port's GUID: eight bytes with colons, in quotes if YAML would take them for a number. `--guid` wins over it. |
