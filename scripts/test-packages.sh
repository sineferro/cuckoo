#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Looks into the packages, in a container of a distribution with each format, and then tries the unit in one with systemd.
# Usage: scripts/test-packages.sh DIRECTORY, after scripts/build-packages.sh DIRECTORY
set -euo pipefail
packages=$(cd "$1" && pwd)
cd "$(dirname "$0")/.."
containers=${CONTAINERS:-$(command -v docker || command -v nerdctl)}

name=cuckoo-test-$$
with=(--network none --volume "$packages:/packages:ro" --volume "$PWD/packaging/test:/test:ro")
for image in debian:13 rockylinux/rockylinux:9; do
  echo "== $image"
  "$containers" run --rm --name "$name" "${with[@]}" "$image" sh /test/run.sh
done

echo "== systemd"
trap '"$containers" rm --force "$name" > /dev/null || true; "$containers" rmi "$name" > /dev/null || true' EXIT
"$containers" build --tag "$name" packaging/test
"$containers" run --detach --cap-add SYS_ADMIN --security-opt apparmor=unconfined --cgroupns private \
  --tmpfs /run --tmpfs /tmp --name "$name" "${with[@]}" "$name"
"$containers" exec "$name" sh /test/units.sh
