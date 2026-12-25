# Development

How cuckoo is laid out and tested, for someone who wants to change it. [Architecture](architecture.md) says what each package is
for, and [CONTRIBUTING.md](../CONTRIBUTING.md) what a change has to meet. [CLAUDE.md](../CLAUDE.md) has the full list of rules.

## Where things are

| Directory | What |
| --- | --- |
| `cmd/cuckoo`, `cmd/cuckoo-pib` | The two programs of a release |
| `internal` | Their packages. No other module imports any, so none is public |
| `docs` | These pages. `docs/reference` is generated, but for the glossary |
| `e2e` | Checks in virtual machines, and `e2e/mkimage`, which writes firmware images for them |
| `examples` | Card files, user-data for a guest, and a CI job |
| `packaging` | The package for the guest, with its unit and scripts, and in `packaging/test` the tests |
| `scripts` | What make and the workflows run |
| `third_party/pib` | The kernel module, under a licence of its own |

`go list -f '{{.ImportPath}}: {{.Doc}}' ./...` prints every package with its purpose. The root has only the tests of the whole
tree: `layers_test.go`, `docs_test.go`, `make_test.go`, `release_test.go`, and `pib_test.go` for the driver's patch and kernels.

## Make targets

`make help` lists them. The ones to know:

- `make check` runs all that needs no container and no virtual machine: `make build lint cross spdx syntax test race test-pib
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
| [pib-cli.md](reference/pib-cli.md), [pib-exit-codes.md](reference/pib-exit-codes.md) | `cmd/cuckoo-pib` |
| [guest-cards-file.md](reference/guest-cards-file.md) | `internal/guest` |

`make pib-changes` writes the driver's `changes.patch`.

## CI and releases

Every push gets `check.yml`: `make lint spdx syntax`. Every pull request and every push to `main` gets that and these, and on a
pull request the job `full suite` passes only when all do:

- `unit.yml`: `make build test test-pib test-modes`
- `race.yml`: `make race`
- `build.yml`: `make cross` for each system, `make dist` and `make test-image`
- `packages.yml`: `make test-packages test-pib-package`

A release starts with a pushed tag, `vX.Y.Z`. `release.yml` runs no test again, but refuses a commit that is not on `main` or
has not passed all five there. It builds the programs, the packages and the container image, and puts them on a draft release,
with an SBOM for each build of `cuckoo`, the licences and the checksums. The draft is published by hand. A run that failed can be
run again: it replaces the draft that it left. A tag such as `vX.Y.Z-rc.1` rehearses all of it.

Do not move a tag. If it is moved while `release.yml` runs, that run pushes no image and makes no draft. If it is moved later, the
image and the draft have the files of the commit that the tag was at.

**The image** is not in the draft but at `ghcr.io/sineferro/cuckoo`, and `IMAGES.txt` in the draft has its digest. It has the
version for its name before the draft is published, and whoever may pull can have it then. `scripts/publish-image.sh` gives it
that name only if its programs are those of the release, byte by byte. No image is named `latest`: a user names a release, or
better its digest.

**After a release is published**, see by hand that anybody can pull its image. No workflow does it, and the settings of the
package at GitHub can stop it:

```sh
docker logout ghcr.io && docker pull ghcr.io/sineferro/cuckoo:v0.1.0
```

**Attestations** say which workflow made a file, of which commit. The programs, packages, SBOMs, checksums and the image have
them, once the repository is public:

```sh
gh attestation verify cuckoo-linux-amd64 --repo sineferro/cuckoo
gh attestation verify oci://ghcr.io/sineferro/cuckoo:v0.1.0 --repo sineferro/cuckoo
```

**Each program has its list of modules**, `scripts/release-modules-cuckoo.txt` and `scripts/release-modules-cuckoo-pib.txt`.
`scripts/check-release-binary.sh` refuses a program that links another, and `TestReleaseModules` a list that has more than is
linked. A new dependency goes into the list of its program.

**What dependabot does not see**: the versions of golangci-lint and nFPM in the `Makefile`, that of BuildKit in `release.yml`, and
the `toolchain` of `go.mod`. When it raises Go in the `Dockerfile`, `TestImageHasTheToolchain` fails until `go.mod` has the same.

### Before the first release

The workflows and [SECURITY.md](../SECURITY.md) count on settings of the repository at GitHub, which no file here makes:

- **A rule for `main`**: a pull request is needed, with the status check `full suite` and a review from code owners. Without the
  last, `CODEOWNERS` does nothing.
- **A rule for tags** `v*`: only maintainers may make, move or delete one. Whoever may push such a tag starts a release.
- **Private vulnerability reporting** is on. SECURITY.md sends people there.
- **The image is public.** GitHub makes a new one private, whatever the repository is, and `docker run` then says `denied`. Push a
  rehearsal such as `v0.1.0-rc.1` first, make the package `cuckoo` public in its settings, which cannot be undone, and pull it
  without a login: `docker logout ghcr.io && docker pull ghcr.io/sineferro/cuckoo:v0.1.0-rc.1`.
