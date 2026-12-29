# cuckoo

Cuckoo simulates PCI Express cards for virtual machines: network cards of the ConnectX family, a BlueField-3 whose own computer
is a second machine, which the server resets and starts by the function rshim, and devices that are only listed.
`cmd/cuckoo` is such a card for QEMU, over vfio-user, and runs beside it. The kernel module `third_party/pib` runs in a guest,
and gives it InfiniBand cards that no PCI device is behind; `cmd/cuckoo-pib` tells it which. Module
`github.com/sineferro/cuckoo`, Go 1.27. The card is for Linux and the BSDs, and was run on Linux only; what is for the guest is
for Linux. Windows is not supported.

Read `docs/concepts.md` first, then `docs/architecture.md` and the package comment of the package you are changing.
`CONTRIBUTING.md` is the human version of the rules below.

## Rules

- The program beside QEMU and the guest's share `internal/program`, which is their command line, and `internal/yamlfile`, which
  reads their files, and nothing else.
- The judge of the card is Linux's own driver, unmodified, and of the function rshim its open driver. What the card
  lacks it does not claim to the driver.
- Facts can be found in public sources: the headers of Linux and its `rdma_rxe`, rdma-core, mstflint, pib, the driver rshim,
  bfscripts, the specifications of PCI Express and vfio-user (`docs/names.md` names the files). No code is copied from them.
  `third_party/pib` is a driver of others under a licence of its own: its headers, licence and notes of origin stay. Its README
  says what was changed, and `changes.patch` has it line by line: `make pib-changes` after each change. No vendor's binary,
  firmware or driver package is fetched, run or shipped.
- What a real card does and nobody has shown is listed in `docs/stand-ins.md`, and for the cards in the guest in
  `docs/guides/guest.md`, never presented as known.
- The card names no program that starts it and none that is its switch, but in the docs. What goes over a cable is all that they
  share.
- Data of real units never enters this repository, its issues or its tests.
- Agents push or change a remote only when the user asks.

## Verify by exit code

Judge every check by its exit code, and never search its output for "PASS" or "ok".

- `make check` is all that needs no container and no virtual machine. It needs a C compiler, python3 and a clone, as it asks git
  for the files. `make test PKG=./internal/hca` is one package.
- For what a driver sees: the scripts of `e2e`, in virtual machines.
- After a change to `internal/bootstream`: `TestTool` with `MKBFB`, which `CONTRIBUTING.md` explains. Else it is skipped.
- After a change to the `Dockerfile`: `make test-image`.
- After a change to `packaging/`: `make test-packages` for what is in the package and its units, and `make test-pib-package`,
  which installs, upgrades and removes it. The second also after a change to the driver.
- Fuzz the targets whose code changed: `go test -run '^$' -fuzz '^FuzzX$' ./internal/NAME`.
- A flaky test is a bug. Fix it, and prove the fix with `-count=500` on that test alone.
- Report exit codes, and what was not run.

## Code

- `layers_test.go` holds what each package may import. A new package gets its place there first. It is a test and not depguard,
  as its table is closed: a package that has no place fails. `docs/architecture.md` says what is where.
- The standard library first, then the de facto library for the job. No speculative API. A dependency goes into its program's
  list, `scripts/release-modules-cuckoo.txt` or `scripts/release-modules-cuckoo-pib.txt`.
- No wall clock and no `math/rand` in logic: time comes through `internal/clock`, so that tests drive it, and the linter holds
  the code to that. One place has a `nolint` and the machine's own clock: `internal/program`, for the second in which another
  signal does not yet cut the clean-up short. No logic waits for it, and a package that other projects have too imports nothing
  of this one.
- A driver, a peer or a switch may send nonsense or nothing: no input ends the process or takes its memory. A new parser gets
  a fuzz target, with its line in the `Makefile` whose pattern is anchored, as `'^FuzzX$$'`: `TestMakeFuzzesEveryTarget` holds
  the two together. A new limit gets its line in `docs/bounds.md`.
- Whatever is saved for a snapshot changes the number of the state's version: `TestSavedForm` fails, and says what to do.
- Exit codes are those of tyto: 0 to 5 mean the same in every command, and a command's own begin at 10. Each is in the help.
- `internal/program`, `internal/yamlfile`, `internal/reference` and the file `internal/control/api.go` are copies. A mend goes to
  all of them: `docs/design-decisions.md` names the projects.
- Comments are rare and say why, never how. Plain ASCII, lines of at most 130 columns, an SPDX line first in every file of Go, C,
  shell and Python but those of `third_party/pib`, or second behind a script's `#!`: `make spdx` holds them to it.

## Docs

- `docs/reference` is generated, but for `glossary.md`: a call, a key or an option says what it is where it is defined, and
  `make reference` writes it.
- `docs_test.go` follows the links of every page, and looks for the files, tests, commands and constants that they name.
- `docs/guides` is for what a user does. What is not done yet is in `docs/next.md`.

## Tests

- Every behaviour has a test that fails when it breaks. Tests wait on events, never on time.
- The tests of `x.go` are in `x_test.go`, or `x_<aspect>_test.go`.

## Commits

- One change per commit, its message saying what changed and why.
- The repository is self-contained: code, comments, docs and commit messages say the reason themselves, and point at no outside
  document, ticket or planning note.
- Stage explicit paths. Never `git add -A`.
- Stop only the processes you started, by PID. Never `pkill` or `killall`.
