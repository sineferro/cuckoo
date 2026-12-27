# A listed device, such as a GPU

A virtual machine lists the device: `lspci`, `lshw` and `/sys/bus/pci` have it, with its link, serial numbers and memory. It does
nothing. No driver works on it, and none of a vendor's programs will find a GPU. It is for software that takes stock of a server's
hardware, or that has to notice when a device fails.

## Start one

[The example](../../examples/listed-gpu.yaml) looks like a GPU with 64 GiB of memory. It has no flash and no cable, so there is
less to say than for [a network card](attach.md):

```sh
go build -o bin/cuckoo ./cmd/cuckoo
bin/cuckoo serve --card examples/listed-gpu.yaml --socket /tmp/gpu0.sock --listen unix:/tmp/gpu0.control
```

One program serves one device. For more of a kind give each a socket and numbers of its own:

```sh
bin/cuckoo serve --card examples/listed-gpu.yaml --socket /tmp/gpu1.sock --listen unix:/tmp/gpu1.control \
    --serial-number SIM0000004 --pci-serial-number 02:00:00:03:00:00:91:02
```

QEMU takes it as it does [the network card](attach.md#qemu), by any build that has `vfio-user-pci`:

```sh
qemu-system-x86_64 -machine q35,accel=kvm,memory-backend=m0 -m 2G -cpu host \
    -object memory-backend-memfd,id=m0,size=2G,share=on \
    -device pcie-root-port,id=slot0,chassis=1,slot=1,x-speed=32,x-width=16 \
    -device '{"driver": "vfio-user-pci", "id": "gpu0", "bus": "slot0",
              "socket": {"type": "unix", "path": "/tmp/gpu0.sock"}}' \
    ... firmware, a disk and a network of the machine's own
```

## What the guest shows

This is of the example with `link: {width: 8}` below `pci`, as in a slot that has eight lanes. Lines are left out:

```console
$ lspci -vvvs 01:00.0
01:00.0 3D controller: NVIDIA Corporation GH100 [H100 SXM5 80GB] (rev 01)
        Region 0: Memory at 80000000 (32-bit, non-prefetchable) [size=16M]
        Region 1: Memory at 380000000000 (64-bit, prefetchable) [size=64G]
        Region 3: Memory at 381000000000 (64-bit, prefetchable) [size=32M]
                LnkCap: Port #0, Speed 32GT/s, Width x16, ASPM not supported
                LnkSta: Speed 32GT/s, Width x8 (downgraded)
                        [PN] Part number: SIM-GPU
                        [SN] Serial number: SIM0000003
        Capabilities: [150 v1] Device Serial Number 02-00-00-03-00-00-91-01
$ cat /sys/bus/pci/devices/0000:01:00.0/{current,max}_link_width
8
16
$ lshw -quiet -class display
  *-display UNCLAIMED
       description: 3D controller
       product: GH100 [H100 SXM5 80GB]
```

The names come from the list `pci.ids` in the guest, by the numbers. Nothing else in the example is a real card's:
[stand-ins](../stand-ins.md).

## Break it

The [control socket](control.md) has `status` and the acts that are of the bus, and refuses the others with `no-route`:

| Act | Body | What happens |
| --- | --- | --- |
| `card/power-cycle` | | The device loses power and gets it back |
| `card/fall-off` | | The device leaves the bus: all reads give ones, until a power cycle |
| `card/link` | `speed`, `width` | The link runs slower or narrower, and as in the file in what is left out. `{}` ends it |
| `card/error` | `error` | An error of PCI Express is recorded in the device's registers |

```console
$ gpu() { curl -sS --unix-socket /tmp/gpu0.control "http://cuckoo/v0/$1" "${@:2}"; }
$ gpu card/link -d '{"speed": "8GT/s", "width": 4}'
$ gpu status | jq -c .faults
{"cardLink":{"speed":"8GT/s","width":4}}
```

A device that fell off stays in the guest's list, as the kernel is told of nothing: `lspci` then says `Unknown header type 7f`. To
take it out of the list, unplug it from QEMU with `device_del`. The power goes with that. A slower link stays, for the next
machine too.

[The document of the API](../reference/listed-device-api.json) has every member.

## Swap it

`card/identity` has the program serve another device of the kind, as after a swap. Take it out of the machine first with
`device_del`:

```console
$ gpu card/identity -d '{"serialNumber": "SIM0000004", "partNumber": "SIM-GPU"}'
$ gpu status | jq -c .unit
{"serialNumber":"SIM0000004","pciSerialNumber":"02:00:00:03:00:00:91:01"}
```

What is left out stays, and so does the serial number of PCI Express, which only the file and `--pci-serial-number` give. A
`mac`, `guid` or `nodeGuid` is refused with `unsupported`, as the device has no port, and so is a `partNumber` where the file
has no `vpd`. Where `vpd` has no field `PN`, it gets one. The rest is as [for a network card](control.md#swap-it): a device that
a machine has is refused with `attached`, and a program that is started again has what its file says.

## Describe another

[All keys of the file](../reference/listed-device-file.md). It is of the kind `ListedDevice`, with keys of its own: those of a
network card, such as `port` or `firmware`, are errors, and so are the options `--flash`, `--mac`, `--guid`, `--wire`, `--peer`
and `--switch`. The class can be another one, so the same file can describe an accelerator (`120000`). A bridge is refused, as
it would need more than a list.

**Take the class `030200` for a GPU, unless you mean the one that has the screen.** With `030000`, a VGA controller, Linux takes
it for the display that the machine started with if there is no other (`boot_vga`). Nothing hung in either case.

Drivers that go by the vendor and the class look at the device and give up. Linux's nouveau says `unknown chipset (00000000)`, and
amdgpu ends with error -12 for a device with a number of AMD's. The device has no driver after that.

## Large memory

Nothing is behind the ranges, so they cost no memory, neither the guest's nor your computer's. They do take addresses, and the
guest needs room for these. A device like the example takes 128 GiB of them, as a range of 64 GiB lies at a multiple of its size
and the small one comes behind it. In a machine with UEFI (OVMF):

| Addresses of the guest's processor | Room for the 64-bit ranges | Devices like the example |
| --- | --- | --- |
| 36 bits | Too little | None: it is listed, and its ranges have no address |
| 40 bits, as many of QEMU's processor models have | 128 GiB | 1 |
| 43 bits | 1 TiB | 8 |
| 48 bits | 32 TiB | 8, and no more were tried |

- **Give the guest your computer's width**: `-cpu host`, or `host-phys-bits=on` with another model. Then nothing else is needed.
- **Or ask OVMF for more room** than an eighth of the addresses: `-fw_cfg name=opt/ovmf/X-PciMmio64Mb,string=1048576` is 1 TiB,
  and did for eight devices with 42 bits. Room that does not fit the width stops the firmware: 1 TiB with 40 bits did.
- **A port that is empty at the start** gets no room for such a device, and one that is plugged in later has no addresses. Give
  the port `pref64-reserve=128G,mem-reserve=32M`.
- **SeaBIOS** puts all 64-bit ranges above 4 GiB when one is large, those of an NVMe disk too, and cannot start from that disk
  then. Use OVMF, or start from a SATA disk, which was tried with eight devices.

## Snapshots

A machine is saved with the device where QEMU can do that for vfio-user: [as for the network card](attach.md#what-to-know). The
state has the registers and the faults in force. A server whose device has another name, serial number of either
kind or part number refuses it.
