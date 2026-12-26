#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# One simulated server with a card of cuckoo's, for a CI job: tyto is its BMC, QEMU runs its host, and cuckoo is the card in its
# slot. It powers the server on by Redfish, has the guest run check.sh, and shows what that says.
# An ordinary user can run it, and it loads no kernel module on the runner. README.md says what it needs.
# Usage: TYTO=PROGRAM IMAGE=FILE examples/ci/run.sh WORK
set -euo pipefail
: "${TYTO:?the program tyto}" "${IMAGE:?a cloud image of Debian 13}"
QEMU=$(command -v "${QEMU:-qemu-system-x86_64}")
CODE=${CODE:-/usr/share/OVMF/OVMF_CODE_4M.fd}
VARS=${VARS:-/usr/share/OVMF/OVMF_VARS_4M.fd}
grep -q '"vfio-user-pci"' <<< "$("$QEMU" -device help)" ||
  { echo "$QEMU has no vfio-user-pci, which the card needs: QEMU 11.1 has it" >&2; exit 2; }
grep -qw monitor-qmp <<< "$("$QEMU" -object help)" ||
  { echo "$QEMU has no monitor-qmp, which tyto needs: QEMU 11.1 has it" >&2; exit 2; }
IMAGE=$(realpath "$IMAGE") TYTO=$(realpath "$TYTO") here=$(realpath "$(dirname "$0")")
mkdir -p "$1"
work=$(realpath "$1")
cd "$work"

pids=()
finish() {
  for p in "${pids[@]}"; do kill "$p" 2> /dev/null || true; done
  wait
}
trap finish EXIT

step() { # step NAME: does it, and says how long it took
  local began=$EPOCHREALTIME
  echo "== $1"
  "$1"
  awk -v name="$1" -v from="$began" -v to="$EPOCHREALTIME" 'BEGIN { printf "%-8s %6.1f s\n", name, to - from }' | tee -a times
}
until_so() { # until_so SECONDS COMMAND...
  local end=$((SECONDS + $1))
  shift
  until "$@"; do
    ((SECONDS < end)) || { echo "never: $*" >&2; for log in tyto.log card.log; do tail -n 20 "$log" >&2; done; return 1; }
    sleep 1
  done
}
redfish() { curl -sSfk -u admin:ci-password-1 "https://127.0.0.1:8443/redfish/v1/$1" "${@:2}"; }
# While tyto starts, curl would say each time that nobody is there.
answers() { redfish Systems/1 -o system.json 2> /dev/null; }
power_is() { redfish Systems/1 | grep -q "\"PowerState\": *\"$1\""; }

build() { (cd "$here/../.." && go build -o "$work/cuckoo" ./cmd/cuckoo); }

prepare() {
  rm -rf vms state run seed
  mkdir -p run seed
  (umask 077 && mkdir -p vms/node-1 && echo 'admin:ci-password-1:Administrator' > accounts)
  # tyto takes the disks of its first node from here. The first has the system, and the second what cloud-init is to do, and then
  # what came of it.
  "${QEMU_IMG:-qemu-img}" convert -O raw "$IMAGE" vms/node-1/disk0.raw
  truncate -s 5G vms/node-1/disk0.raw
  printf 'instance-id: ci\nlocal-hostname: ci\n' > seed/meta-data
  cat > seed/user-data <<'END'
#cloud-config
runcmd:
  - mount LABEL=CIDATA /mnt
  - 'sh /mnt/check.sh > /mnt/said 2>&1; echo $? > /mnt/code'
  - umount /mnt
power_state: {mode: poweroff}
END
  cp "$here/check.sh" seed
  truncate -s 16M vms/node-1/disk1.raw
  mformat -i vms/node-1/disk1.raw -v CIDATA ::
  mcopy -i vms/node-1/disk1.raw seed/* ::
  cat > vm.yaml <<END
qemu: $QEMU
directory: vms
memory: 1024
code: $CODE
vars: $VARS
network: {}
slots:
  1: {vfio-user: run/card}
END
}

start() {
  mkfifo run/ready
  ./cuckoo serve --card "$here/../connectx-7-ethernet.yaml" --flash state --socket run/card > run/ready 2> card.log &
  pids+=($!)
  # It says so once QEMU can come, and says nothing if it cannot serve.
  read -r _ < run/ready || { cat card.log >&2; return 1; }
  # Whoever has this token can break the simulated hardware by tyto's operator API. Nothing here does.
  TYTO_ADMIN_TOKEN=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n') "$TYTO" serve --roost "$here/roost" --platform server \
    --accounts accounts --vm vm.yaml --addr 127.0.0.1:8443 --admin-addr "unix:$work/run/admin" > tyto.log 2>&1 &
  pids+=($!)
  until_so 60 answers
}

# The guest turns itself off when it is done.
check() {
  redfish Systems/1/Actions/ComputerSystem.Reset -H 'Content-Type: application/json' -d '{"ResetType": "On"}'
  until_so 30 power_is On
  until_so 900 power_is Off
  mcopy -n -i vms/node-1/disk1.raw ::said ::code .
  cat said
  [[ $(cat code) == 0 ]]
  local serial
  serial=$(sed -n 's/.*"SerialNumber": *"\([^"]*\)".*/\1/p' system.json)
  echo "the BMC says that the server is $serial"
  [[ -n $serial ]] && grep -qx "$serial" said
}

rm -f times said code
for name in build prepare start check; do step "$name"; done
echo "== all"
cat times
