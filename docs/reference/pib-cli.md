<!-- Generated from the code by make reference. Do not edit. -->

# Command line

What each command says with `--help`.

## `cuckoo-pib`

```text
Cuckoo-pib tells the kernel's module pib, which is in the same package, which InfiniBand cards to make in this virtual
machine. The unit cuckoo-pib runs it.

Usage:
  cuckoo-pib [flags]
  cuckoo-pib [command]

Available Commands:
  completion  Generate the autocompletion script for bash, zsh or fish
  options     Print the options by which the kernel's module pib makes the cards of a file
  version     Print the version of this build

Flags:
  -h, --help[=true|false]      help for cuckoo-pib
      --version[=true|false]   print the version of this build

Use "cuckoo-pib [command] --help" for more information about a command.
```

## `cuckoo-pib completion`

```text
Generate the autocompletion script for bash, zsh or fish.

Exit codes:
  0   done
  2   usage error: a bad flag or argument
  5   internal error

Usage:
  cuckoo-pib completion [flags]
  cuckoo-pib completion [command]

Available Commands:
  bash        Generate the autocompletion script for bash
  fish        Generate the autocompletion script for fish
  zsh         Generate the autocompletion script for zsh

Flags:
  -h, --help[=true|false]   help for completion

Use "cuckoo-pib completion [command] --help" for more information about a command.
```

## `cuckoo-pib completion bash`

```text
Generate the autocompletion script for bash.

Exit codes:
  0   done
  2   usage error: a bad flag or argument
  5   internal error

Usage:
  cuckoo-pib completion bash [flags]

Flags:
  -h, --help[=true|false]   help for bash
```

## `cuckoo-pib completion fish`

```text
Generate the autocompletion script for fish.

Exit codes:
  0   done
  2   usage error: a bad flag or argument
  5   internal error

Usage:
  cuckoo-pib completion fish [flags]

Flags:
  -h, --help[=true|false]   help for fish
```

## `cuckoo-pib completion zsh`

```text
Generate the autocompletion script for zsh.

Exit codes:
  0   done
  2   usage error: a bad flag or argument
  5   internal error

Usage:
  cuckoo-pib completion zsh [flags]

Flags:
  -h, --help[=true|false]   help for zsh
```

## `cuckoo-pib options`

```text
Print the options by which the kernel's module pib makes the InfiniBand cards of a file, on one line for modprobe.
A file that names no switch is refused, and so is a card by a name that the kernel has a device by, as that may be a
real card.

Exit codes:
  0   done
  2   usage error: a bad flag, or a file that is not there, is broken or names no switch
  4   refused: the kernel has a device by the name of a card
  5   internal error

Usage:
  cuckoo-pib options [flags]

Flags:
      --cards file          the file that has the cards (required)
  -h, --help[=true|false]   help for options
```

## `cuckoo-pib version`

```text
Print the version of this build.

Exit codes:
  0   done
  2   usage error: a bad flag or argument
  5   internal error

Usage:
  cuckoo-pib version [flags]

Flags:
  -h, --help[=true|false]   help for version
```
