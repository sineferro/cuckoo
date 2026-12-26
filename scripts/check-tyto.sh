#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Has the tyto at DIR put a card of this cuckoo into a slot of its virtual machine: the server is powered on and off by its BMC,
# and the card says each time whether a machine has it. The machine gets as far as its firmware, with no system on its disks:
# what a driver sees of the card is not for tyto to say, and e2e has it.
# Usage: scripts/check-tyto.sh DIR. It needs curl, jq and a QEMU that the tyto takes, which QEMU names if it is not in the PATH.
set -euo pipefail
[[ $# == 1 ]] || { echo "usage: check-tyto.sh DIR" >&2; exit 2; }
cuckoo=$(cd "$(dirname "$0")/.." && pwd -P)
tyto=$(cd "$1" && pwd -P)
[[ $(cd "$tyto" && GOWORK=off go list -m) == github.com/sineferro/tyto ]] || { echo "check-tyto.sh: $1 is no tyto" >&2; exit 2; }
QEMU=$(command -v "${QEMU:-qemu-system-x86_64}") || { echo "check-tyto.sh: there is no QEMU" >&2; exit 2; }

work=$(mktemp -d)
pids=()
finish() {
  if [[ ${#pids[@]} != 0 ]]; then kill "${pids[@]}" 2> /dev/null || true; fi
  wait
  rm -rf "$work"
}
trap finish EXIT
(cd "$cuckoo" && go build -o "$work/cuckoo" ./cmd/cuckoo)
(cd "$tyto" && go build -o "$work/tyto" .)
cd "$work"
mkdir vms run
(umask 077 && echo 'admin:check-password-1:Administrator' > accounts)
cat > vm.yaml <<END
qemu: $QEMU
directory: vms
memory: 512
network: {}
slots:
  1: {vfio-user: run/card}
END
mkfifo ready
./cuckoo serve --card "$cuckoo/examples/connectx-7-ethernet.yaml" --flash flash --socket run/card \
  --listen "unix:$work/run/control" > ready &
pids+=($!)
read -r -t 60 _ < ready
TYTO_ADMIN_TOKEN=not-a-secret-token-1 ./tyto serve --roost "$cuckoo/examples/ci/roost" --platform server --accounts accounts \
  --vm vm.yaml --addr 127.0.0.1:0 --admin-addr "unix:$work/run/admin" > tyto.log 2>&1 &
pids+=($!)

within() { # within SECONDS COMMAND...
  local end=$((SECONDS + $1))
  shift
  until "$@"; do
    ((SECONDS < end)) || { echo "check-tyto.sh: never: $*" >&2; cat tyto.log >&2; return 1; }
    kill -0 "${pids[1]}" 2> /dev/null || { echo "check-tyto.sh: tyto ended" >&2; cat tyto.log >&2; return 1; }
    sleep 0.2
  done
}
served() { address=$(sed -n 's/^redfish //p' tyto.log) && [[ -n $address ]]; }
redfish() { curl -sSfk -u admin:check-password-1 "https://$address/redfish/v1/$1" "${@:2}"; }
reset() { redfish Systems/1/Actions/ComputerSystem.Reset -H 'Content-Type: application/json' -d "{\"ResetType\": \"$1\"}"; }
attached_is() { [[ $(curl -sSf --unix-socket run/control http://cuckoo/v0/status | jq .attached) == "$1" ]]; }
power_is() { [[ $(redfish Systems/1 | jq -r .PowerState) == "$1" ]]; }

within 60 served
attached_is false
reset On
within 60 attached_is true
within 60 power_is On
echo "the machine has the card once its server is on"
reset ForceOff
within 60 attached_is false
within 60 power_is Off
echo "and has it no more once that is off"
