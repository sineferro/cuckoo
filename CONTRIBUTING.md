# Contributing to cuckoo

Thanks for helping. Start with [the concepts](docs/concepts.md) and [how it is put together](docs/architecture.md), and then
read the comment of the package that you want to change. [Implementation notes](docs/implementation-notes.md) has what you are
most likely to trip on. This page says what a change needs to be merged. [What comes next](docs/next.md) has what is missing.

You need Go 1.27, `make`, a C compiler, python3 and Linux, and a clone: some checks ask git for the files. `cuckoo` itself is
built for the BSDs too.

## Keep real data out

Captures of real machines hold names, addresses, serials and secrets. Don't put any into the code, the tests or the docs,
and don't attach it to an issue or a pull request. If you have to speak of a value, say where it is, what kind it is and its
length, and never the value.

## What cuckoo expects of a change

A pull request is complete: it includes the tests for what it changes, and CI passes. How you write them is up to you.
[`CLAUDE.md`](CLAUDE.md) says what we ask of AI coding agents; take what helps. A few things have to be kept:

- **Facts from public sources, and no code from them.** [docs/names.md](docs/names.md) names the sources. No vendor's
  binary, firmware or driver package is fetched, run or shipped.
- **What is not known.** What a real card does and nobody has shown goes into [docs/stand-ins.md](docs/stand-ins.md), or
  [docs/guides/guest.md](docs/guides/guest.md) for the cards in the guest, and is never presented as known. What the card lacks
  it does not claim to the driver.
- **The driver pib** is under the GPL version 2 or the OpenIB.org BSD licence, and so is a change to it. Its files keep
  their headers. After a change run `make pib-changes`.
- **The program beside QEMU and the one for the guest** share libhootl's `program`, which is their command line, and
  its `yamlfile`, which reads their files, and nothing else.
- **Layers.** `layers_test.go` holds what each package may import, and a package that has no place there fails. Give a new
  one its place first.
- **Input.** A driver, a peer or a switch may send nonsense or nothing. No input ends the process or takes its memory, and a
  new parser gets a fuzz target, and its line in the `Makefile`. [docs/bounds.md](docs/bounds.md) has each limit.
- **Time.** Logic never reads the wall clock or uses `math/rand`. Time comes through a clock of libhootl's. Tests wait on
  events, never on time.
- **Form.** Plain ASCII, lines of at most 130 columns, and every file of Go, C, shell and Python but those of `third_party/pib`
  starts with `SPDX-License-Identifier: Apache-2.0` in a comment, behind the `#!` of a script. `docs/reference` is written by
  `make reference`, of the code.

## Checks

```
make check              # build, lint, licence headers, other systems, scripts, tests, race, what of the driver needs no kernel
make test-image         # after a change to the Dockerfile, with docker or nerdctl
make test-packages      # after a change to packaging, the same way
make test-pib-package   # after a change to the driver or its package, the same way
```

CI runs all four on a pull request. [How cuckoo is laid out and tested](docs/development.md) says more. What a driver sees is
checked in virtual machines, by [the scripts of e2e](e2e/README.md), which CI does not run: say in the pull request what you
ran. `make help` lists all targets.

`TestTool` is skipped in all of these: it compares our reading of a boot stream with the open tool that writes them. After a
change to `internal/bootstream` run it with that tool, `mlx-mkbfb` of [bfscripts](https://github.com/Mellanox/bfscripts):
`MKBFB=/path/to/mlx-mkbfb go test -run '^TestTool$' ./internal/bootstream`.

## Commits and pull requests

- Commit messages say what changed and why.
- Keep the repository self-contained: code, comments, docs and commit messages explain themselves rather than pointing at an
  outside document, ticket or planning note.
