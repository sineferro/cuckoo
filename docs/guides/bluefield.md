# A BlueField with its own computer

A BlueField is a network card with a computer on it. The server that it is plugged into sees a network card. The card's own
computer runs a system of its own, and in the usual mode everything that the server sends and gets goes through it. So a firewall,
a virtual switch or a tunnel can be there, where the server neither sees nor changes it.

cuckoo has the card, and the computer is a second virtual machine. Both are given functions of the same card. Everything here was
run with Debian 13 in both machines, and Linux's own driver.

## Start it

[The example](../../examples/bluefield-3-dpu.yaml) has `computer` in its card file. That gives the card two functions more:

```sh
bin/cuckoo serve --card examples/bluefield-3-dpu.yaml --flash /tmp/bf3 --socket /tmp/bf3.sock \
    --listen unix:/tmp/bf3.control --wire /tmp/bf3.wire --peer /tmp/other.wire
```

| Socket | Whose | What is there |
| --- | --- | --- |
| `/tmp/bf3.sock`, and `.vf1` and so on | The server | The network card that the server has |
| `/tmp/bf3.sock.port` | The card's computer | The cable |
| `/tmp/bf3.sock.server` | The card's computer | The server |

The line of JSON at the start has the last two in `computer`. [Attach](attach.md#qemu) the first to the server's machine, and the
two to the other machine, each in a slot of its own. That machine may be of another architecture: a real one is Arm, and
`qemu-system-aarch64 -machine virt` takes the same `-device` options. On a computer that is not Arm itself such a machine runs
without KVM, at a fraction of the speed.

## Pass something on

Nothing passes by itself. The server has a link and no answer from anybody, until the card's computer joins the two sides:

```sh
ip link add br0 type bridge
ip link set PORT master br0 up       # the function at the cable
ip link set SERVER master br0 up     # the function at the server
ip link set br0 up
```

`tcpdump -i br0` there shows what the server sends. A rule there is one that the server cannot see:

```sh
nft add table bridge f
nft add chain bridge f c '{ type filter hook forward priority 0; }'
nft add rule bridge f c ip protocol icmp drop
```

The server's link stays up, and its pings are lost.

## The mode

| Mode | Who has the port |
| --- | --- |
| `dpu` | The card's computer. The server's frames go through it |
| `nic` | The server, as with any network card. The computer's two functions stay, and have no link |

`computer.mode` in the card file is the default. The mode itself is a setting that the card keeps in its flash,
`INTERNAL_CPU_OFFLOAD_ENGINE`, so a tool in either machine can change it, and so can whoever runs the card:

```sh
mstconfig -y -d 01:00.0 set INTERNAL_CPU_OFFLOAD_ENGINE=1      # nic; 0 is dpu
curl -sS --unix-socket /tmp/bf3.control http://cuckoo/v0/card/mode -d '{"mode": "nic"}'
```

It is in force when the firmware starts again. Until then `status` has it as `computer.nextMode`. The firmware starts:

- when a machine gets the server's function, and by `card/power-cycle`;
- when the server is rebooted, if a tool has asked for that, which `mstconfig` does in either machine;
- with the card's computer by the same rules, but only while no server has the card.

## Who depends on whom

- **Neither machine resets the other.** The server can be rebooted, or its power taken, and the computer's functions go on. It is
  the same the other way. `card/power-cycle` takes the power of all functions, and both drivers find that out.
- **The server's link is up while a machine has the computer's function at it.** It stays up while that machine is rebooted
  or hangs, though nothing passes then. It goes down when the machine goes. The computer's link to the server is
  up in the same way.
- **What you break at the cable stays at the cable.** `port/down` and the other faults of the port are the port's in either mode.
  `port/fail-sends` and the faults of the firmware are those of the server's function, as are `card/fall-off` and `card/link`.
- **Addresses.** The computer's functions have the two MAC addresses and GUIDs that follow the card's own. The first is that at
  the cable. So leave two free behind each card. A node GUID that `card/identity` gives is the server's alone.
- **A change of the mode** loses the frames that are between the two machines at that moment.
- **One power cycle a minute.** Linux's driver recovers by itself from one, and from the next only a minute later
  (`grace_period` of `devlink health show`). Until then this does it, as for any card:
  `devlink health recover pci/0000:01:00.0 reporter fw_fatal`.
- **Snapshots.** Save and load both machines together, in any order. What is on the card for both, its flash and its settings,
  goes with the server's machine. A computer's machine that is loaded alone finds the mode as it is.

## What it has not

- **Offload.** The computer's kernel copies each frame. A real card can be told to pass a flow by itself, and has a port for each
  function of the server's there. Here `devlink dev eswitch set ... mode switchdev` is refused.
- The way from the server to the computer's console and boot (rshim), the mode in which a server may change nothing on the card,
  and storage. [What comes next](../next.md#what-a-bluefield-has-not) lists them.
- The devices of the real computer: a machine of QEMU's has QEMU's. So an image that is made for the real one is not expected to
  boot, and none was tried.

What is made up of all this is in [stand-ins.md](../stand-ins.md).
