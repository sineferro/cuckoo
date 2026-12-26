# A server with this card in a CI job

[run.sh](run.sh) starts one simulated server, has it look at its card with the tools that you would use, and stops it. Take it
as a start for your own job: put your installer, agent or test in the place of [check.sh](check.sh), which runs in the server.

- [tyto](https://github.com/sineferro/tyto) is the server's management controller (BMC). It answers by Redfish, and switches the
  server on and off. [roost](roost) says what the server is: one computer with two disks and a network card, invented for this.
- QEMU runs the server's own system, a virtual machine with Debian 13: the guest. tyto calls it the host.
- Cuckoo is the ConnectX-7 in the guest's slot 1.

## What you need

| | Where it is from |
| --- | --- |
| `tyto`, v0.9.0 or newer | Its [release](https://github.com/sineferro/tyto/releases) has the program. No older one was tried |
| A cloud image of Debian 13, amd64, `genericcloud` | `cloud.debian.org`, with its checksum beside it |
| QEMU 11.1, with `vfio-user-pci`, and its firmware for UEFI | Those of Debian 13 itself and of Ubuntu 26.04 are too old for tyto; Debian's backports have 11.1. The script says so if yours will not do |
| Go 1.27, `mtools`, `curl`, `qemu-img` | The distribution, or Go's own site |

```sh
TYTO=./tyto IMAGE=debian-13-genericcloud-amd64.qcow2 examples/ci/run.sh /tmp/ci
```

`QEMU`, `QEMU_IMG`, `CODE` and `VARS` name QEMU, `qemu-img` and the two files of the firmware, if they are not where Debian has
them. It uses the port 8443 of the runner, and the logs stay in the directory that you name.

## How it goes

1. The script writes the server's two disks. The first has the image, and the second `check.sh` and what cloud-init is to do.
2. It starts cuckoo, which says when it is ready, and tyto, whose settings for the guest have the card's socket under `slots`.
3. It powers the server on by Redfish. cloud-init runs `check.sh`, writes what that says onto the second disk, and turns the
   server off.
4. Once Redfish says that the server is off, the script shows what `check.sh` said, and fails if that failed.

## What runs where

**On the runner**: tyto, cuckoo and QEMU, all as an ordinary user. No kernel module is loaded there, and no container is used.
Root is needed for two things at most, before the script: to install the packages, and to let the user open `/dev/kvm`.

**In the guest**: Debian's own kernel with its own `mlx5_core`, and what you install. Nothing of cuckoo's is in it.

**Without KVM** the guest runs in software, which is slower.

## How long it takes

Measured with this script on a workstation, one run with KVM, with tyto v0.9.0 and QEMU 11.1.4, in seconds. It says what to
expect, and no more.

| Step | |
| --- | --- |
| `build` | 0.2 |
| `prepare` | 0.7 |
| `start` | 1.0 |
| `check` | 50.5 |

`build` was with Go's cache full. `check` is mostly the download of packages by the guest, so it is up to your network. The guest
has 1 GiB of memory. It has not run at a CI service.
