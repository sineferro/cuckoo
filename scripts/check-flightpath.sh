#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Has cards of this cuckoo at the other end of cables of the flightpath at DIR. A card has a link, has none while its cable is
# out, and has it again: an Ethernet card by the Unix sockets that both have, and an InfiniBand card at a fabric, by UDP, where
# its port is active only once the subnet manager has brought it up. It needs no virtual machine, and no driver looks at the cards.
# Usage: scripts/check-flightpath.sh DIR. It needs curl and jq. The fabric needs the programs that FLIGHTPATH_IBSIM,
# FLIGHTPATH_UMAD2SIM and FLIGHTPATH_OPENSM name: flightpath's scripts/build-ibsim.sh builds the first two. Where none of them is
# named, the InfiniBand card is NOT RUN, and the script says so and ends well.
set -euo pipefail
[[ $# == 1 ]] || { echo "usage: check-flightpath.sh DIR" >&2; exit 2; }
cuckoo=$(cd "$(dirname "$0")/.." && pwd -P)
flightpath=$(cd "$1" && pwd -P)
[[ $(cd "$flightpath" && GOWORK=off go list -m) == github.com/sineferro/flightpath ]] ||
  { echo "check-flightpath.sh: $1 is no flightpath" >&2; exit 2; }
fabric=("${FLIGHTPATH_IBSIM:-}" "${FLIGHTPATH_UMAD2SIM:-}" "${FLIGHTPATH_OPENSM:-}")
if [[ -n ${fabric[0]}${fabric[1]}${fabric[2]} ]]; then
  for program in "${fabric[@]}"; do
    [[ $program == /* && -x $program ]] ||
      { echo "check-flightpath.sh: FLIGHTPATH_IBSIM, _UMAD2SIM and _OPENSM have to be whole paths of programs" >&2; exit 2; }
  done
else
  fabric=()
fi

[[ -z ${JSONDIR:-} ]] || { mkdir -p "$JSONDIR" && JSONDIR=$(cd "$JSONDIR" && pwd); }
# Where JSONDIR is set, the events of the tests go there too, as go test -json, for their times.
tests() {
  if [[ -z ${JSONDIR:-} ]]; then "${GO:-go}" test "$@"; return; fi
  "${GO:-go}" test -json "$@" | tee "$JSONDIR/card-at-a-cable.json" |
    jq -j '.Output // empty | select(test("^ *(=== |--- PASS)|^PASS\n") | not)'
}
work=$(mktemp -d)
pids=()
finish() {
  if [[ ${#pids[@]} != 0 ]]; then kill "${pids[@]}" 2> /dev/null || true; fi
  wait
  rm -rf "$work"
}
trap finish EXIT
(cd "$flightpath" && go build -o "$work/flightpath" .)
(cd "$cuckoo" && go build -o "$work/cuckoo" ./cmd/cuckoo)
cd "$work"
mkfifo ready
# Pulls the cable of host-2, or puts it back, as the operator does.
cat > operator <<END
#!/bin/sh
case \$1 in out) out=true ;; in) out=false ;; esac
curl -sSf -o /dev/null --unix-socket "$work/api" -H "Authorization: Bearer \$(cat "$work/run/token")" \\
  http://flightpath/v0/facts/path -d "{\"path\": \"host-2/\$(cat "$work/port")\", \"out\": \$out}"
END
chmod +x operator

./flightpath make net --hosts 2 --technology "Ethernet 25" > net.yaml
echo eth0 > port
./flightpath ethernet net.yaml --dir run --listen "unix:$work/api" --sockets "host-2/eth0=$work/cable" > ready &
switch=$!
pids+=("$switch")
read -r -t 60 _ < ready
./cuckoo serve --card "$cuckoo/examples/connectx-7-ethernet.yaml" --flash flash --socket card --listen "unix:$work/control" \
  --wire cable.vm --peer cable.sw > ready &
pids+=($!)
read -r -t 60 _ < ready
link_is() { # link_is CONNECTED
  local status
  for _ in {1..100}; do
    status=$(curl -sSf --unix-socket control http://cuckoo/v0/status)
    if [[ $(jq .port.connected <<< "$status") == "$1" ]]; then return; fi
    sleep 0.1
  done
  echo "check-flightpath.sh: the card never says that its cable has its other end: $1. It says $(jq -c .port <<< "$status")" >&2
  return 1
}
link_is true
./operator out
link_is false
./operator in
link_is true
echo "an Ethernet card has a link while its cable is in, and none while it is out"

if [[ ${#fabric[@]} == 0 ]]; then
  echo "NOT RUN: an InfiniBand card at a fabric, as FLIGHTPATH_IBSIM, FLIGHTPATH_UMAD2SIM and FLIGHTPATH_OPENSM name no programs"
  exit
fi
kill "$switch"
wait "$switch" || true
rm -rf run api
./flightpath make compute --hosts 2 --radix 4 > fabric.yaml
echo hca0 > port
at=127.$((RANDOM % 254 + 1)).$((RANDOM % 254 + 1)).1:8432 # an address of its own, so that no other run has the port
# The GUID is that of the card's file. OpenSM is at host-1.
./flightpath infiniband fabric.yaml --dir run --listen "unix:$work/api" --manager host-1/hca0 \
  --ibsim "${fabric[0]}" --umad2sim "${fabric[1]}" --opensm "${fabric[2]}" \
  --data-port host-2/hca0=02:00:00:03:00:00:81:01 --data-listen "$at" > ready &
pids+=($!)
read -r -t 120 _ < ready
(cd "$cuckoo" && CUCKOO_SWITCH=$at CUCKOO_CABLE=$work/operator tests -count=1 -run '^TestCardAtAFabric$' ./cmd/cuckoo)
echo "an InfiniBand card has an active port while its cable is in, and none while it is out"
