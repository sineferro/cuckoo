<!-- Generated from the code by make reference. Do not edit. -->

# Exit codes

A command's exit code says how its run ended. Codes 0 to 5 mean the same for every command: 0 success, 1 findings in what
the run examined, 2 a usage error, a wrong file or address among them, 3 what the command asks unreachable, 4 a refusal on a
safety rule, 5 an internal error. 130 is a command that a signal ended. Codes from 10 are each command's own. A command's
`--help` lists the same codes.

## `cuckoo-pib completion`

| Code | Meaning |
| ---- | ------- |
| 0 | done |
| 2 | usage error: a bad flag or argument |
| 5 | internal error |

## `cuckoo-pib completion bash`

| Code | Meaning |
| ---- | ------- |
| 0 | done |
| 2 | usage error: a bad flag or argument |
| 5 | internal error |

## `cuckoo-pib completion fish`

| Code | Meaning |
| ---- | ------- |
| 0 | done |
| 2 | usage error: a bad flag or argument |
| 5 | internal error |

## `cuckoo-pib completion zsh`

| Code | Meaning |
| ---- | ------- |
| 0 | done |
| 2 | usage error: a bad flag or argument |
| 5 | internal error |

## `cuckoo-pib options`

| Code | Meaning |
| ---- | ------- |
| 0 | done |
| 2 | usage error: a bad flag, or a file that is not there, is broken or names no switch |
| 4 | refused: the kernel has a device by the name of a card |
| 5 | internal error |

## `cuckoo-pib version`

| Code | Meaning |
| ---- | ------- |
| 0 | done |
| 2 | usage error: a bad flag or argument |
| 5 | internal error |
