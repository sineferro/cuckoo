<!-- Generated from the code by make reference. Do not edit. -->

# The file of the cards in the guest

`cuckoo-pib` has it at `/etc/cuckoo-pib/cards.yaml`. [The guide](../guides/guest.md) says which cards these are. A key that is not here is an error, and so is a second document.

| Key | Value | What |
| --- | --- | --- |
| `apiVersion` | text | The version of this format: `cuckoo/v0`. |
| `kind` | text | What the file describes: `GuestCards`. |
| `cards` | list | The cards, 1 to 32. |
| `cards[].name` | text | The name, as programs call the card, of at most 63 letters, digits, _ and -. No device of the kernel's may have it. |
| `cards[].type` | text | The type, as MT4131. |
| `cards[].firmware` | text | The version of the firmware. |
| `cards[].revision` | text | The chip's revision, as the kernel shows it. |
| `cards[].psid` | text | The board's configuration, which the kernel calls its id. |
| `cards[].guid` | text | The port's GUID, once on a fabric: eight bytes with colons, in quotes if YAML would take them for a number. The node's is the number before it. |
| `cards[].speed` | text | What the port says that it runs at: `10Gb/s`, `20Gb/s`, `40Gb/s`, `56Gb/s`, `100Gb/s`, `200Gb/s` or `400Gb/s`, which it is where it is left out. |
| `switch` | object | The switch that the cards are joined to. |
| `switch.address` | text | Where the switch is, an IPv4 address. |
| `switch.port` | number | Its UDP port. It may be left out, and is 8432 then. |
