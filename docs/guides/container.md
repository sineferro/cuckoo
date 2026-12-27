# The card in a container

Each release has an image with `cuckoo` and nothing else. It is for Linux on amd64 and arm64, runs as the user 1000, and needs no
extra rights and no device:

```sh
docker run --rm --name card --volume cards:/cards ghcr.io/sineferro/cuckoo:v0.2.0 serve \
    --card /usr/share/cuckoo/connectx-7-ethernet.yaml --flash /cards/state --socket /cards/card --listen unix:/cards/control
```

`v0.2.0` is the release. To try the newest, `ghcr.io/sineferro/cuckoo:latest` is the image of the latest one. That name moves, so
in a file write a release, or better its digest, which always gives the same image: `ghcr.io/sineferro/cuckoo@sha256:...`. This
prints it:

```sh
docker buildx imagetools inspect ghcr.io/sineferro/cuckoo:v0.2.0
```

To see which workflow made an image, and of which commit, ask GitHub for its attestation, with its own `gh`. The programs and the
packages of a release have one too:

```sh
gh attestation verify oci://ghcr.io/sineferro/cuckoo:v0.2.0 --repo sineferro/cuckoo
gh attestation verify cuckoo-linux-amd64 --repo sineferro/cuckoo
```

To build it yourself: `docker build --tag cuckoo .`, or nerdctl, in a clone or in the unpacked source archive of a release. The
program says the commit that it was built from, and the build stops where neither git nor the archive tells it.

- **QEMU** runs in another container of the same computer that has the volume too, here with `/cards/card` for the card's
  [device](attach.md#qemu). It needs the right to write to the socket, which the user 1000 has. The guest's memory goes over that
  socket, so the two containers share nothing else.
- **Files**: `/cards` is there for a volume, and belongs to the user 1000. If `--flash` is not in a volume, the card's flash is
  gone with the container. The examples of [the card file](card-file.md) and of [a listed device](listed-device.md) are in
  `/usr/share/cuckoo`; map a file of your own.
- **The cable** is a file as well: `--wire` and `--peer` have to be in a volume that the other end has. Start the containers of
  **both** ends with `--sysctl net.unix.max_dgram_qlen=512`. A new container has 10 there, whatever its computer has: so few
  frames wait for a socket that is made in it, and a burst loses the rest, though nobody asked for that. TCP then has a small
  part of its speed, and `ethtool -S` counts `tx_discards_phy` at the end that sends. The card warns at its start if its own
  value is under 128. That of the other end it cannot see.
- **An InfiniBand port** reaches its switch over the network, which `--network none` would cut.
- **The operator API** is a socket in the volume, and whoever may write to it can break the card.
- **There is no shell in the image.** `docker logs` has what the card says, and the exit code is that of `cuckoo`.
- **Test**: `make test-image` builds the image and has it serve each example.
