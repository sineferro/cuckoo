# Development

How cuckoo is laid out and tested, for someone who wants to change it. [Architecture](architecture.md) says what each package is
for, and [CONTRIBUTING.md](../CONTRIBUTING.md) what a change has to meet. [CLAUDE.md](../CLAUDE.md) has the full list of rules.

## Where things are

| Directory | What |
| --- | --- |
| `cmd/cuckoo`, `cmd/cuckoo-pib` | The two programs of a release |
| `internal` | Their packages. No other module imports any, so none is public |
| `docs` | These pages. `docs/reference` is generated, but for the glossary |
| `e2e` | Checks in virtual machines, and `e2e/mkimage`, which writes firmware images for them, and for users |
| `examples` | Card files, user-data for a guest, and a CI job |
| `packaging` | The package for the guest, with its unit and scripts, and in `packaging/test` the tests |
| `scripts` | What make and the workflows run |
| `third_party/pib` | The kernel module, under a licence of its own |

`go list -f '{{.ImportPath}}: {{.Doc}}' ./...` prints every package with its purpose. The root has only the tests of the whole
tree: `layers_test.go`, `docs_test.go`, `make_test.go`, `release_test.go`, and `pib_test.go` for the driver's patch and kernels.

## Make targets

`make help` lists them. The ones to know:

- `make check` runs all that needs no container and no virtual machine: `make build lint cross syntax test race test-pib
  test-modes dist`. It needs a C compiler, and python3 for `make syntax`, which reads the scripts and runs none.
- `make test` and `make race` keep Go's cached results. `COUNT=1` runs all again, and `PKG=./internal/hca` one package.
- `make test-pib` tests what of the driver needs no kernel, and needs a C compiler. `make test-modes` holds the modes of the files
  in the package.
- `make bin` builds the programs that `e2e` needs, into `bin`.
- `make dist` builds the program for each system that a release has, and `make packages` the package for the guest, both into
  `local`.
- `make test-image` builds the container image and has it serve each example. Run it after a change to the `Dockerfile`.
- `make test-packages` and `make test-pib-package` try the packages in containers, with docker or nerdctl. They load no module.

## Tests

- The tests of `x.go` are in `x_test.go`, or `x_<aspect>_test.go`.
- **The adapter** is tested by a small driver in Go, in `hca_driver_test.go`, on a machine whose memory is a slice. It asks by the
  same commands and queues as Linux's.
- **A connection** is tested by two sides that do requests of all kinds while packets are lost and delayed, in
  `connection_random_test.go`. Its numbers are the same in each run.
- **Tests wait on events, never on time.** The card's code is given a clock.
- **What goes to a switch** is in `internal/infiniband/testdata/datagrams.txt`. The driver pib is tested with the same file, and
  the switch's side has it too.
- **What a driver sees** is checked in virtual machines: [e2e](../e2e/README.md). CI does not run that.

`make fuzz` fuzzes the parsers, the command interface and the queues, each target for 40 seconds, or for what `FUZZTIME` says.
`make test` runs their seeds only. A new target needs its line in the `Makefile`: without it a test fails.

## Generated files

`make reference` writes the pages of `docs/reference` but the glossary, of the comments and tables in the code. `TestReference`
fails where a page is not what the code gives.

| Page | From |
| --- | --- |
| [cli.md](reference/cli.md), [exit-codes.md](reference/exit-codes.md) | `cmd/cuckoo` |
| [card-file.md](reference/card-file.md) | `internal/cardfile` |
| [operator-api.json](reference/operator-api.json) | `internal/control` |
| [listed-device-file.md](reference/listed-device-file.md) | `internal/listedfile` |
| [listed-device-api.json](reference/listed-device-api.json) | `internal/control` |
| [pib-cli.md](reference/pib-cli.md), [pib-exit-codes.md](reference/pib-exit-codes.md) | `cmd/cuckoo-pib` |
| [guest-cards-file.md](reference/guest-cards-file.md) | `internal/guest` |
| [driver-commands.md](reference/driver-commands.md) | `internal/hca` |
| [firmware-registers.md](reference/firmware-registers.md) | `internal/registers` |

`make pib-changes` writes the driver's `changes.patch`.

## CI and releases

Every push gets `check.yml`: `make lint syntax`, and `scripts/test-image-names.sh`. Every pull request and every push to
`main` gets that and these, and on a pull request the job `full suite` passes only when all do:

- `unit.yml`: `make build test test-pib test-modes`
- `race.yml`: `make race`
- `build.yml`: `make cross` for each system, `make dist`, and `make test-image` on amd64 and on arm64
- `packages.yml`: `make test-packages test-pib-package`

A release starts with a pushed tag, `vX.Y.Z`. `release.yml` runs no test again, but refuses a commit that is not on `main` or
has not passed all five there. It builds the programs and the packages, and puts them on a draft release, with an SBOM for each
build of `cuckoo`, the licences and the checksums. It builds the container image too and pushes none, so that what can fail in it
fails before there is a draft. The draft is published by hand. A run that failed can be run again: it replaces the draft that it
left. A tag such as `vX.Y.Z-rc.1` rehearses it. Publish that draft too, as the pre-release that it is marked as, to rehearse the
image.

Do not move a tag. If it is moved while `release.yml` runs, that run makes no draft. If it is moved later, the draft has the files
of the commit that the tag was at, and no image is pushed, as its programs would be others.

**The image** is pushed when the release is published, by `container.yml`, to `ghcr.io/sineferro/cuckoo` under the release's tag.
`scripts/release-image.sh` builds it from that tag, and pushes it only if its programs are those of the release, byte by byte.
Then the workflow attests it, and puts `latest` on the same digest if GitHub calls that release the latest: so not for a
pre-release, nor for a repair of an older line, which is published with "Set as the latest release" cleared. A release's image is
pushed once. Run the workflow by hand, on `main`, for a release that has none, or whose run failed: an image that is there is left
as it is, and only what is missing is done. `scripts/image-names.sh` decides that.

Nothing else pushes an image, and the registry holds the releases' tags and `latest` alone, with an entry without a tag for each
of a release's two architectures. Nothing of ours relies on `latest`: files that a program or a lab reads name a release.

**After a release is published**, see by hand that anybody can pull its image. No workflow does it, and the settings of the
package at GitHub can stop it:

```sh
docker logout ghcr.io && docker pull ghcr.io/sineferro/cuckoo:v0.2.0
```

**Attestations** say which workflow made a file, of which commit. The programs, packages, SBOMs, checksums and the image have
them, once the repository is public. GitHub keeps them, and nothing of them is in the registry:

```sh
gh attestation verify cuckoo-linux-amd64 --repo sineferro/cuckoo
gh attestation verify oci://ghcr.io/sineferro/cuckoo:v0.2.0 --repo sineferro/cuckoo
```

**Each program has its list of modules**, `scripts/release-modules-cuckoo.txt` and `scripts/release-modules-cuckoo-pib.txt`.
`scripts/check-release-binary.sh` refuses a program that links another, and `TestReleaseModules` a list that has more than is
linked. A new dependency goes into the list of its program.

**What dependabot does not see**: the versions of golangci-lint and nFPM in the `Makefile`, that of BuildKit in `release.yml` and
`container.yml`, and the `toolchain` of `go.mod`. When it raises Go in the `Dockerfile`, `TestImageHasTheToolchain` fails until
`go.mod` has the same.

### The projects around it

Two workflows try this card with a project that it plugs into: on every pull request, on every push to `main` and by hand. A
change may need others there on purpose, so they are no part of `full suite` and no release waits for them. Red says what that
project must change. Each runs a script, to which you can give any source of the project, as a clone beside this one:

| Workflow | Script | What it does |
| --- | --- | --- |
| `tyto.yml` | `scripts/check-tyto.sh ../tyto` | The latest release of tyto has the card in a slot of its machine, and powers that on and off. It needs a QEMU that tyto takes |
| `flightpath.yml` | `scripts/check-flightpath.sh ../flightpath` | The latest release of flightpath has the card at a cable, which is pulled and put back. The datagrams of InfiniBand have to be the same on both sides |

### Before the first release

The workflows and [SECURITY.md](../SECURITY.md) count on settings of the repository at GitHub, which no file here makes:

- **A rule for `main`**: a pull request is needed, with the status check `full suite` and a review from code owners. Without the
  last, `CODEOWNERS` does nothing.
- **A rule for tags** `v*`: only maintainers may make, move or delete one. Whoever may push such a tag starts a release.
- **Private vulnerability reporting** is on. SECURITY.md sends people there.
- **The image is public.** GitHub makes a new one private, whatever the repository is, and `docker run` then says `denied`. Push a
  rehearsal such as `v0.1.0-rc.1` and publish it first, make the package `cuckoo` public in its settings, which cannot be
  undone, and pull it without a login: `docker logout ghcr.io && docker pull ghcr.io/sineferro/cuckoo:v0.1.0-rc.1`.
