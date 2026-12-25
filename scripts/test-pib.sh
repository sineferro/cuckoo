#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Installs the package cuckoo-pib in containers of distributions, beside the headers of a kernel of theirs, for which DKMS then
# builds the module, over an older version of it, and removes it again. No module is loaded: that
# needs a machine for it. It needs the network.
# The images are the newest of their names, as each fetches the newest headers too.
# Usage: scripts/test-pib.sh DIRECTORY [IMAGE[+backports]...], after scripts/build-packages.sh DIRECTORY
# and with NFPM as for that.
set -euo pipefail
: "${NFPM:?}"
packages=$(cd "$1" && pwd)
shift
cd "$(dirname "$0")/.."
images=("$@")
# The last has the newest kernel that Debian has for its release.
[[ $# != 0 ]] || images=(debian:12 debian:13 ubuntu:22.04 ubuntu:24.04 almalinux:9 debian:13+backports)
containers=${CONTAINERS:-$(command -v docker || command -v nerdctl)}
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
# The build is into a directory that has a package of an earlier one, and something else.
touch "$work/cuckoo-pib_0.0.0_amd64.deb" "$work/notes.deb"
VERSION=v0.0.0-0 scripts/build-packages.sh "$work"
[[ -e $work/notes.deb && ! -e $work/cuckoo-pib_0.0.0_amd64.deb ]]
chmod -R a+rX "$work"
running=()
for i in "${!images[@]}"; do
  image=${images[i]}
  "$containers" run --rm --name "cuckoo-pib-test-$$-$i" --network host \
    --volume "$packages:/packages:ro" --volume "$work:/old:ro" \
    --volume "$PWD/packaging/test:/test:ro" "${image%+*}" sh /test/pib.sh "${image##*+}" 2>&1 | sed "s/^/$image: /" &
  running+=($!)
done
failed=0
for i in "${!images[@]}"; do
  wait "${running[i]}" || { echo "FAILED: ${images[i]}" >&2; failed=1; }
done
exit $failed
