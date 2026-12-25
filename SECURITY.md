# Security

## Reporting

Report a vulnerability privately, through GitHub's private vulnerability reporting: "Report a vulnerability" on the
repository's Security tab. Please do not open a public issue for one.

## Supported versions

Only the latest release is supported. A fix goes into the next release.

## Scope

cuckoo simulates cards for virtual machines that are there for tests. It is not meant to keep a hostile guest or network in
check. [The security page](docs/security.md) says what it protects and how.

These are vulnerabilities:

- A guest that makes `cuckoo` read or write files or memory of the computer that runs it, other than its own memory and what the
  options name.
- A driver, a peer or a switch that malfunctions and ends or hangs `cuckoo`, or exhausts that computer's memory.
- Another user of a guest who gets rights by the program or the driver of `cuckoo-pib`, its unit or its package.

These are not:

- What whoever may write to the control socket can do to the card by its operator API. That is what it is for, and only the user
  who runs `cuckoo` may, and root.
- What others on the network can do to the cards of `cuckoo-pib`. They send over UDP. A card listens to the address of its
  switch alone, but nothing proves who sent a packet: keep that network to the lab.

The driver is [pib](https://github.com/nminoru/pib) of 2013, with changes. It runs in the guest's kernel. In December 2026 it
was read for faults of security, by an AI model and not by an independent firm, and tried with random calls and hostile
datagrams on a kernel that checks itself. What was found is mended. [Its page](third_party/pib/README.md#its-audit) says what
was done, what was found and what stays. It is a stand-in for tests all the same: have it in machines that are there for
tests. Reports about it are welcome.
