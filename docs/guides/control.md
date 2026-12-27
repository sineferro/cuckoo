# The control socket

With `--listen unix:PATH` the program listens on a Unix socket that only its user and root can open. Its operator API goes over
that by HTTP, below `/v0/`. A person or a program looks at the card there and breaks it. Give yourself a short word for the calls:

```console
$ card() { curl -sS --unix-socket /tmp/cuckoo.control "http://cuckoo/v0/$1" "${@:2}"; }
```

That is with the card started as in [its guide](attach.md), a machine that has it, and somebody at the other end of its cable. The
host in the address can be any, and no token is asked for: who can open the socket may do all. Scripts should know
[what v0 promises](attach.md#what-v0-promises).

This page is about the network card. [A listed device](listed-device.md#break-it) has the calls that are of the bus, in the same
form.

## Look at it

```console
$ card status | jq -c .unit
{"serialNumber":"SIM0000001","mac":"02:00:00:00:71:01","guid":"02:00:00:03:00:00:71:01"}
$ card status | jq -c .firmware
{"version":"28.99.1000","changedSettingsCount":0}
$ card status | jq -c .pci.link
{"speed":"32GT/s","width":16}
$ card status | jq -c .port
{"type":"ethernet","up":true,"connected":true,"failedOffloads":0}
```

`status` has `name`, `attached` and `sriov` too, and `faults`, which the next section is about. What the card file says of a card
has the same form here.

## Break it

An act is a `POST`, which curl makes of a call with `-d`. It has no answer but that it is done, status 204:

```console
$ card card/link -d '{"speed": "8GT/s", "width": 8}'
$ card status | jq -c .pci.link
{"speed":"8GT/s","width":8}
$ card port/lose-frames -d '{"count": 2, "skip": 10}'
$ card port/down -d ''
$ card status | jq -c .faults
{"cardLink":{"speed":"8GT/s","width":8},"portDown":true,"portLoseFrames":{"count":2,"skip":10}}
```

`faults` has each act that is in force by its name, with what is left of it, and is `{}` when nothing is broken. Mend it again:

```console
$ card card/link -d '{}'
$ card port/up -d ''
$ card status | jq -c .faults
{"portLoseFrames":{"count":2,"skip":10}}
```

The two frames are lost when they come, and then that is gone too.

**Each fault can be ended by the act that made it**: by `{}`, or where a member has to be there by 0 or `0s`. `port/up` and
`flash/restore` do it for those two as well. Until it is ended or used up a fault stays, over a power cycle of the card, over
another machine that is attached, and over a new start of the driver. Two are otherwise, `card/fall-off` and `firmware/hang`: a
power cycle ends them.

| Act | Body | What happens |
| --- | --- | --- |
| `card/power-cycle` | | The card loses power and gets it back |
| `card/fall-off` | | The card leaves the bus: all reads give ones, until a power cycle |
| `card/link` | `speed`, `width` | The link runs slower or narrower, and at the best of what is left out. `{}` ends it |
| `card/error` | `error` | An error of PCI Express is recorded in the physical function |
| `flash/fail` | `bytes` | Writing the flash fails after that many more bytes, at once with 0. `{}` ends it |
| `flash/restore` | | Writing the flash works again |
| `port/down` | | The port's link goes down whatever is at its other end |
| `port/up` | | The port's link may come up again |
| `port/errors` | `count` | The port has seen that many more frames with errors |
| `port/lose-frames` | `count`, `skip` | So many frames that leave are lost, after so many that are not. A `count` of 0 ends it |
| `port/delay-frames` | `delay` | Frames that leave arrive later, by up to `1s`. `0s` ends it |
| `port/fail-sends` | `count` | The next requests to send end in an error. A `count` of 0 ends it |
| `firmware/lose-commands` | `count` | The next commands to the firmware are lost, and never end. A `count` of 0 ends it |
| `firmware/hang` | | The firmware stops, until the driver starts it again |

The program's log has a line for each act that was done, with its body, so that a log that is kept shows what was broken on
purpose.

[The document of the API](../reference/operator-api.json) has every member and its values, and what the driver makes of each
fault. The program gives it too, at `openapi.json`.

## What is refused

A call that is wrong changes nothing, and says why in a fixed word:

```console
$ card card/link -d '{"speed": "64GT/s"}'
{"reason":"unsupported","detail":"no such fault: the link has 32GT/s and 16 lanes at most"}
$ card card/link -d '{"lanes": 8}'
{"reason":"bad-body","detail":"there is a member that this call does not have"}
$ card card/unplug -d ''
{"reason":"no-route"}
```

A program goes by `reason`. `detail` is for you to read: it is not always there, and its text may change.

| Reason | Status | Why |
| --- | --- | --- |
| `bad-body` | 400 | A member is missing, unknown, of another type or out of its range, or the body is no JSON |
| `unsupported` | 422 | The body is right, but this card cannot do it: no link is faster or wider than its own |
| `no-route` | 404 | The API has no such path |
| `no-method` | 405 | The path does not take this method |
| `too-late` | 408 | The body did not come within 5 seconds |
| `too-large` | 413 | The body has more than 4096 bytes |

In a script, curl's `--fail-with-body` makes a refusal an exit code. A client that sends nothing for some seconds is cut off, and
[so many](../bounds.md#the-control-socket) may be there at a time.

## Errors of PCI Express

They stay over resets until the guest clears them or the card loses power. An error is seen in the card's registers, with
`lspci -vvv` or by reading them, and not in the status. No message goes up to the root port, as vfio-user has none for that, so
the guest's kernel does not log it or act on it.
