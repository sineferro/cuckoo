---
name: dev-workflow
description: Use when changing cuckoo's Go code, its tests, its generated references, its image, its packages or the driver pib.
---

# Make a change in cuckoo

`CLAUDE.md` holds the rules and the checks. This is the order to work in, and where a change reaches.

## Work in this order

1. Read the package comment of the package you change, and its place in `docs/architecture.md`.
2. Write the tests and see each fail on an assertion, not on the build.
3. Implement until they pass.
4. Run `make reference` if the change moves what it writes. Read the difference.
5. Run `make test PKG=./internal/NAME` while you work, and `make check` at the end.

## Where a change reaches

- A new package or import: the table in `layers_test.go` first, then `docs/architecture.md`.
- An option: `cmd/cuckoo/main.go` or `cmd/cuckoo-pib/main.go`, then `make reference`.
- A key of the card file: the comment where it is defined, then `make reference`.
- A call of the operator API: the table in `internal/control/calls.go`, `make reference`, `docs/guides/control.md`, whose
  examples a test makes, and `e2e/lab.py`.
- What the card says that it can do: `internal/hca/abilities.go`, `docs/stand-ins.md` for the size, and `docs/next.md` if it was
  missing there. A command or a register: its name in `docs/names.md`.
- A limit: `docs/bounds.md`.
- Whatever is saved for a snapshot: `version` in `internal/hca/state.go`, or `stateVersion` in `internal/device/function.go`.
- What goes to an InfiniBand switch: `third_party/pib/WIRE.md` and `internal/infiniband/testdata/datagrams.txt`, which other
  programs have too. Say in the report what they have to change.
- `internal/program`, `internal/yamlfile`, `internal/reference` and `internal/control/api.go`: their copies in other projects,
  which `docs/design-decisions.md` names.
- A dependency: the list of its program in `scripts`, and the licence in `packaging/cuckoo-pib.yaml` if it is the guest's.
- A parser: a fuzz target, and its line in the `Makefile`, with the name anchored as in the others. A test fails without it.
- The `Dockerfile`, or `scripts/build-release.sh`, which it runs: `make test-image`, with docker or nerdctl.
- `packaging`: `make test-packages`. The lists of files in `packaging/test` are compared with what a package holds.
- `third_party/pib`: `make test-pib`, `make pib-changes` before the commit, and `make test-pib-package`.

## Traps

- `make pib-changes` takes upstream's files from the last commit, so the driver and its patch belong in one commit.
- A step that wants a virtual machine is in `e2e`. Do not say that a driver works with a change before its script has passed.
- Keep `TMPDIR` short: some tests open unix sockets under it.
- A flake is fixed, not rerun. Prove the fix with `go test -count=500 -run '^TestName$'` on its package.
