<!-- Generated from the code by make reference. Do not edit. -->

# Command line

What each command says with `--help`.

## `cuckoo`

```text
Cuckoo gives a virtual machine of QEMU's a simulated PCI Express card.
It is a network card of the ConnectX family, or a device that the machine lists and that does nothing, such as a GPU.

Usage:
  cuckoo [flags]
  cuckoo [command]

Available Commands:
  completion  Generate the autocompletion script for bash, zsh or fish
  serve       Serve a card to QEMU, until a signal
  version     Print the version of this build

Flags:
  -h, --help[=true|false]      help for cuckoo
      --version[=true|false]   print the version of this build

Use "cuckoo [command] --help" for more information about a command.
```

## `cuckoo completion`

```text
Generate the autocompletion script for bash, zsh or fish.

Exit codes:
  0   done
  2   usage error: a bad flag or argument
  5   internal error

Usage:
  cuckoo completion [flags]
  cuckoo completion [command]

Available Commands:
  bash        Generate the autocompletion script for bash
  fish        Generate the autocompletion script for fish
  zsh         Generate the autocompletion script for zsh

Flags:
  -h, --help[=true|false]   help for completion

Use "cuckoo completion [command] --help" for more information about a command.
```

## `cuckoo completion bash`

```text
Generate the autocompletion script for bash.

Exit codes:
  0   done
  2   usage error: a bad flag or argument
  5   internal error

Usage:
  cuckoo completion bash [flags]

Flags:
  -h, --help[=true|false]   help for bash
```

## `cuckoo completion fish`

```text
Generate the autocompletion script for fish.

Exit codes:
  0   done
  2   usage error: a bad flag or argument
  5   internal error

Usage:
  cuckoo completion fish [flags]

Flags:
  -h, --help[=true|false]   help for fish
```

## `cuckoo completion zsh`

```text
Generate the autocompletion script for zsh.

Exit codes:
  0   done
  2   usage error: a bad flag or argument
  5   internal error

Usage:
  cuckoo completion zsh [flags]

Flags:
  -h, --help[=true|false]   help for zsh
```

## `cuckoo serve`

```text
Serve the card that a file describes to QEMU, over vfio-user, until SIGINT, SIGTERM or SIGHUP.

Once all sockets are there it prints one line of JSON: functions has the paths of the functions' sockets, that of the
physical one first, computer those of the functions for the card's own computer if it has one, the one at the port first and then
the one at the server, rshim the paths of what the server reaches that computer by if the card's file asks for it, api the
operator API's address, as unix:/path, and wire the path of the cable's own end. Those that there are none of are left out.

In rshim function is the socket of the function for the server, console a stream socket at which cuckoo listens for the
computer's end of its console, and net and netPeer the two ends of the computer's network with the server, datagram sockets
as those of the cable, of which cuckoo has the first. log is a stream socket too: each line that comes there is a message of the
computer's in the log that the server's driver shows.

An Ethernet port has --wire and --peer, and an InfiniBand one --switch. The card's file says what the port is, unless a
setting that was made in the card and is kept in --flash says otherwise. A port without either has no cable in it.

A file of the kind ListedDevice describes a device that the machine lists and that does nothing. It has no flash and no port,
so it takes none of the options for them, --flash included.

Exit codes:
  0   stopped by a signal
  2   usage error: a bad flag, or a file, a directory, a socket or an address that cannot be used or is in use
  5   internal error: a socket failed while it was served

Usage:
  cuckoo serve [flags]

Flags:
      --card file                the card's file, or that of a listed device (required)
      --flash directory          the directory of a network card's flash, which is made if it is not there (required for such a card)
      --guid guid                the port's GUID, as 02:00:00:03:00:00:71:01, in the place of the file's
  -h, --help[=true|false]        help for serve
      --listen address           the operator API's address: unix:/path. Without it there is none
      --mac address              the port's address, as 02:00:00:00:71:01, in the place of the file's
      --pci-serial-number guid   a listed device's serial number of PCI Express, as 02:00:00:03:00:00:91:01, in the place of the file's
      --peer path                the path of the other end, which goes with --wire; the link is up while a program has it
      --serial-number string     the board's serial number, in the place of the file's
      --socket path              the path of the function's socket; a virtual one's has .vf1 and so on behind it, and those of the card's own computer have .port and .server, and those of its rshim .rshim, .console, .net, .net-peer and .log (required)
      --switch address           the address of the switch of an InfiniBand port, such as 192.0.2.1:8432
      --verbose[=true|false]     log refused requests
      --wire path                the path of an Ethernet port's own end of its cable, a Unix datagram socket
```

## `cuckoo version`

```text
Print the version of this build.

Exit codes:
  0   done
  2   usage error: a bad flag or argument
  5   internal error

Usage:
  cuckoo version [flags]

Flags:
  -h, --help[=true|false]   help for version
```
