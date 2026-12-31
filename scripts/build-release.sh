#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Builds what a release has beside the packages into a directory, in the place of what an earlier run left there: the program
# beside QEMU for each system, and the licences of what is in it. Two runs of one Go at one commit give the same bytes.
# Usage: scripts/build-release.sh DIRECTORY [SYSTEM/ARCHITECTURE...], all that a release has if none is given
set -euo pipefail
cd "$(dirname "$0")/.."
go=${GO:-go} out=$1
shift
systems=("$@")
[[ $# != 0 ]] || systems=(linux/amd64 linux/arm64 freebsd/amd64 openbsd/amd64 netbsd/amd64)
version=$(scripts/version.sh)
# Found before the environment of the build is set, which is not that of this tool.
release=$("$go" tool -n release)
mkdir -p "$out"
rm -f "$out"/cuckoo-{linux,freebsd,openbsd,netbsd}-* "$out/LICENSES.txt"
# What the environment of whoever builds would change else.
export CGO_ENABLED=0 GOFLAGS='' GOWORK=off GOAMD64=v1 GOARM64=v8.0
for system in "${systems[@]}"; do
  file=$out/cuckoo-${system/\//-}
  GOOS=${system%/*} GOARCH=${system#*/} "$go" build -trimpath \
    -ldflags "-X main.stamped=$version" -o "$file" ./cmd/cuckoo
  "$release" check --modules scripts/release-modules-cuckoo.txt "$file" "$version"
done
# They are the same for each system.
"$release" licenses ./cmd/cuckoo > "$out/LICENSES.txt"
