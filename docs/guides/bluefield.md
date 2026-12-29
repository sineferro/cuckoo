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

## Reach it from the server

A server has a function more of a real BlueField, by which it resets the card's computer, starts it from a file, and has a console
and a network with it. The open driver [rshim](https://github.com/Mellanox/rshim-user-space) makes `/dev/rshim0` of that, and
Debian has it as the package `rshim`. It was run here as it is, in version 2.2.2.

[Another example](../../examples/bluefield-3-rshim.yaml) has `rshim: true` below `computer` in its card file. The function has a
socket of its own, and the computer's end of it has others:

```sh
bin/cuckoo serve --card examples/bluefield-3-rshim.yaml --flash /var/tmp/bf3 --socket /tmp/bf3.sock \
    --listen unix:/tmp/bf3.control --wire /tmp/bf3.wire --peer /tmp/other.wire
```

| Socket | What is there |
| --- | --- |
| `/tmp/bf3.sock.rshim` | The function, for the server's machine: [attach](attach.md#qemu) it in a slot of its own |
| `/tmp/bf3.sock.console` | The computer's console: a stream socket at which cuckoo listens, for one client at a time |
| `/tmp/bf3.sock.log` | What the computer has to say in the log that `misc` shows: a stream socket, for one client at a time, with one message in a line |
| `/tmp/bf3.sock.net`, `.net-peer` | The computer's network with the server: datagram sockets as those of [the cable](attach.md), with one frame in each message. cuckoo has the first, and whoever is the computer makes the second |

The line of JSON at the start has them in `rshim`. In the server:

```sh
modprobe -a cuse tun
systemctl start rshim
cat /dev/rshim0/misc
```

The computer is no part of cuckoo, so what is at the other end is up to whoever has its machine. A machine of QEMU's has its
console there with `-chardev socket,id=c0,path=/tmp/bf3.sock.console` and a device for it, such as `virtconsole`, and a card with
`-netdev dgram,id=n0,local.type=unix,local.path=/tmp/bf3.sock.net-peer,remote.type=unix,remote.path=/tmp/bf3.sock.net`.

**The console** is `screen /dev/rshim0/console` in the server. What is written while nobody is at the other end is
lost. With `virtconsole` there, `systemctl start serial-getty@hvc0` in the computer gives a login.

**The log** is what the server sees in `misc` with `echo DISPLAY_LEVEL 2 > /dev/rshim0/misc`. A real computer's installer tells
there how far it is. A machine of QEMU's gets there by a port of its own, with `-device virtio-serial`,
`-chardev socket,id=c1,path=/tmp/bf3.sock.log` and `-device virtserialport,chardev=c1,name=log`, and in the computer:

```sh
echo "INFO Installing" > /dev/virtio-ports/log
echo "ERR the disk is full" > /dev/virtio-ports/log
```

`INFO`, `WARN` or `ERR` before the text is the level, and without one it is `INFO`. What is not plain ASCII becomes `?`, and
what is behind the 1008th character is left out. The log has little room, 1024 bytes for all, and starts anew when that is full.

**The network** is the port `tmfifo_net0` in the server. By custom the server is 192.168.100.1 and the computer 192.168.100.2:

```sh
ip addr add 192.168.100.1/30 dev tmfifo_net0
ping 192.168.100.2
```

**A push** starts the computer from a boot stream, a file that is called a BFB, with the settings for an installation behind it:

```sh
cat image.bfb bf.cfg > /dev/rshim0/boot
```

The driver resets the computer first, which waits then. cuckoo takes three things out of the stream: the kernel, the initramfs
and the kernel's arguments. The `bf.cfg` is added to the initramfs, so that the system finds it as `/etc/bf.cfg`. The firmware
in the stream is passed over. The `bf.cfg` can have up to 1023 KiB. A push goes at about 0.8 MB/s, each word of it being an
access of its own that leaves the machine.

**Room for a push.** What was taken is in files of the directory of `--flash`, which have no name there, so that `ls` does not
show them, and are gone with the next order or with cuckoo. They are as large as the kernel and the initramfs of the image: at
most 256 MiB and 3 GiB, so about 3.25 GiB for each card. Do not have that directory in a file system that is in memory, as `/tmp`
often is, and a `tmpfs` of a container always: they would take that much of the computer's memory, or of the container's.

The driver's script does the same, `bfb-install --bfb image.bfb --config bf.cfg --rshim rshim0`, and then shows the log until a
line says that the system is there, such as `DPU is ready` or `Linux up`. cuckoo never writes that: the system that was
pushed has to, [at the log's socket](#reach-it-from-the-server), or the script waits without an end. [names.md](../names.md) has
all of the words. `CRITICAL ERROR` is one of them, and the script ends with 0 for it too. That one cuckoo writes if it refuses
the stream, with the reason, so look at what the script says and not at its exit code. At each look it shows the log from the
first line of the level `INFO` on, and then clears it, so a line that is to end the script had better be one of `INFO`.
Its options `--rootfs` and `--runtime` are of no use here: the file of the first would be taken for more of the `bf.cfg`, and
for the second nobody reads the stream.

`echo SW_RESET 1 > /dev/rshim0/misc` resets the computer without a stream, or holds it while `BOOT_MODE` is 0. That is so where
the server was reset or switched off in the midst of a push: `echo BOOT_MODE 1 > /dev/rshim0/misc` comes first then.

**What becomes of it** is an order, which whoever has the computer's machine asks for at [the control socket](control.md):

| Order | When | What the machine is to do |
| --- | --- | --- |
| `hold` | The server reset the computer to push a stream, or [the card is to be another](#another-card) | Its system is gone, its power stays |
| `boot` | The stream was whole | Start once from what was pushed. The next reset is from the disk |
| `reset` | The server reset the computer and pushes nothing, or the computer was held or had not got both files, and the card lost its power or the server went back to a snapshot from before the push. And after the other `hold`, once the card is another | Reset |

```sh
card() { curl -sS --unix-socket /tmp/bf3.control "http://cuckoo/v0/$@"; }
N=$(card computer/orders | jq .number)          # what was before is over
card "computer/orders?after=$N&wait=30s"        # the next one, or nothing after 30 seconds
card "computer/boot/kernel?number=$M" -o kernel # with boot, whose number is M: this and computer/boot/initramfs
```

The numbers only tell one order from another, and cuckoo has others after each start. So one that was asked with a number from
before answers at once. The first answer has `"held":true` as well if the computer is to be held at that moment, because its
stream has not come yet or was refused, or because nobody has read both files of a `boot` to the end: then hold it, as with
`hold`. Whoever begins to ask between a `boot` and its files so loses that start, and the image has to be pushed again.

A hold is the server's doing, and outlasts all resets of the computer that are not: one by its own BMC, by its system, or a new
start of its machine. Only the next `boot` or `reset` ends it. Until then the first answer has `held`, while a stream runs and
after it broke.

A file that is on its way when another order comes is cut off before its end, and what came of it is of no use.

A stream that is damaged, that is cut off or that has no kernel gives no order, and the computer waits on. The reason is in
`status`, in `computer.rshim.refused`, in the log, and in the server with `echo DISPLAY_LEVEL 2 > /dev/rshim0/misc` before
`misc` is read.

The card's computer loses its power by `card/power-cycle` alone, so whoever has its machine makes that call when the machine loses
its AC, once it has ended. tyto does from `v0.16.0` on, for a machine whose settings name cuckoo's control socket as `orders`. A
computer that is held then gets the order `reset`, and a stream is lost even if it was whole. That order is over for a machine
without power: it starts from its disk when it is next on. The call takes the power of the server's functions too. A server that
is switched off, started, reset or given the function anew takes no power there: the computer stays held if it was, and
`BOOT_MODE`, the uptime and the log are as they were. A push that the server's end cut off is refused, and the computer waits for
the next. A new driver does not find what was halfway: text of the console and frames that nobody had read, and the log's
semaphore, if the last driver had it.

#### Another card

Whoever has the card in the server swapped tells cuckoo [who it is now](control.md#swap-it), which is refused with `attached`
while a machine has any function of the card. The card's own computer has two for as long as its machine runs. So if the server
has let go of the card, with the function rshim, and that computer has not, `card/identity` has it go too:

1. The order `hold` comes, and the answer is `attached` still.
2. The program that has the computer's machine ends it, as with any `hold`, and so its functions are free. The card then is the
   other one.
3. The order `reset` comes, and the computer starts as that of the new card, with its serial number and addresses.

Ask again until the answer is 204, which tyto does each half second. What can come between:

- Numbers that are changed at the server's tyto by `machine-identity`, and not by a replacement, get here as the server's machine
  next starts. That start then restarts the card's computer, once. So change them while you set the machines up. A replacement
  gets here at once, as the server lets go of the old card.
- tyto tells a GUID only where its machine has one for the port. Else the card has the new MAC address and the GUID that it had,
  which `status` and the PCI Express serial number show.
- The same identity as now is no change, and restarts nobody. If it comes in the midst of a swap, that is off.
- A computer that is held for a push has let go already: the card is another at once, and the hold stays.
- If the computer has not let go after 30 seconds, as nobody asks for its orders, the order is `reset` and the card stays the one
  that it was. The next try is once the computer has let go of a function by itself.
- If the server gets the card back, the swap is off, and the computer is reset once it has let go or the 30 seconds are over. If
  the server resets the computer or pushes a stream, or the card loses its power, the swap is off too, and the computer does what
  that asks for. The next `card/identity` begins anew.
- A card without `rshim` has no orders, so end its computer's machine by hand.

#### Snapshots

A snapshot of the server keeps its driver at work, but has nothing of what was pushed. A stream that was on its way is refused,
and so is a whole one of which nobody had read both files to the end. The order is `hold` once more, as it is where the computer
was held already. A snapshot from before a push, loaded at the same cuckoo while the computer is held or has not got both files,
gives the order `reset`, as nobody in that machine knows that it waits. A cuckoo that is started again without a snapshot has no
hold, whatever was before, and its first answer says so: it is without `held`. Whoever has the computer's machine may take that
for the end of the hold, and reset a computer that still waits.

All this is of snapshots that QEMU saves. One that tyto takes of a machine, or parliament of a site, has nothing of cuckoo's:
after a restore the flash with the mode, `BOOT_MODE` and a hold are as they are now, and not as they were then.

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

## Burn another firmware

`mstflint` works on the server's function as on any card. A vendor's image is never needed: a program of ours makes one that
has no firmware in it, for this card alone. It is in no release's files, but Go 1.27 builds and runs it without a clone. The PSID
has to be the one that the query shows, which is `SIM0000000006` in the example with rshim:

```sh
go run github.com/sineferro/cuckoo/e2e/mkimage@v0.5.0 -family bluefield-3 -psid SIM0000000006 -size 65536 firmware.bin
```

Copy the file into the server, and there, with Debian's `mstflint`:

```sh
mstflint -d 01:00.0 q                              # FW Version: 32.99.1000, and the PSID
mstflint -y -d 01:00.0 -i firmware.bin burn        # some seconds, as the image is small
mstflint -d 01:00.0 q                              # FW Version: 32.99.2000, FW Version(Running): 32.99.1000
reboot
mstflint -d 01:00.0 q                              # FW Version: 32.99.2000
```

The reboot is the reset: `mstfwreset`, which `mstflint` names too, refuses to work in a virtual machine. `card/power-cycle` at the
control socket does it without a reboot. `-sub 3000` gives the next image a version of its own, and an image for another board or
another chip is refused.

## Who depends on whom

- **Neither machine takes the other with it.** The server can be rebooted, or its power taken, and the computer's functions go
  on. It is the same the other way. Only by [rshim](#reach-it-from-the-server) does the server reset the computer.
  `card/power-cycle` takes the power of all functions, and both drivers find that out.
- **A cuckoo that was started again has neither machine.** Both have a dead card, and neither gets it back by itself or by a
  reboot. Take the server's functions out and put them in again, by `machine-reseat` of the card at the server's tyto or by
  [`device_del` and `device_add`](attach.md#what-to-know), and power the computer's machine off and on. cuckoo is the card of its
  options again: tyto tells it the machine's numbers as the server gets it back, and if those are others the computer restarts
  once more.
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
- The mode in which a server may change nothing on the card, and storage. [What comes next](../next.md#what-a-bluefield-has-not)
  lists them.
- The firmware of the real computer. A stream that is pushed starts a kernel at once, and what ATF and UEFI would do is left out.
- The devices of the real computer: a machine of QEMU's has QEMU's. So an image that is made for the real one is not expected to
  boot, and none was tried.

What is made up of all this is in [stand-ins.md](../stand-ins.md).
