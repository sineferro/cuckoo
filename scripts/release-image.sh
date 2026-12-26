#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Builds the image of a release and checks it: its programs are those of the release, byte by byte, and it starts. Only then, and
# only if it is given REPOSITORY, it pushes it as REPOSITORY:VERSION, and prints the digest.
# Usage: scripts/release-image.sh VERSION PROGRAMS [REPOSITORY], as v0.1.0 local/dist ghcr.io/sineferro/cuckoo, where PROGRAMS
# has the programs of the release.
# It needs docker with a buildx builder that can build for two architectures at once, and to push a login to the registry.
set -euo pipefail
shopt -s inherit_errexit
version=$1 programs=$(realpath "$2") repository=${3:-}
cd "$(dirname "$0")/.."
url=https://github.com/sineferro/cuckoo
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

build() { # build ARGUMENTS...: each time the same image, from the builder's cache after the first
  docker buildx build --provenance=false \
    --label "org.opencontainers.image.title=cuckoo" \
    --label "org.opencontainers.image.source=$url" \
    --label "org.opencontainers.image.version=$version" \
    --label "org.opencontainers.image.revision=$(git rev-parse HEAD)" \
    --label "org.opencontainers.image.created=$(TZ=UTC git log -1 --date=format-local:%Y-%m-%dT%H:%M:%SZ --format=%cd)" \
    --label "org.opencontainers.image.documentation=$url/blob/$version/docs/guides/container.md" \
    "$@" . >&2
}
both=(--platform "linux/amd64,linux/arm64")

build "${both[@]}" --output "type=local,dest=$work/image"
for arch in amd64 arm64; do cmp "$work/image/linux_$arch/usr/bin/cuckoo" "$programs/cuckoo-linux-$arch" >&2; done
build --load --tag "cuckoo:$version"
said=$(docker run --rm "cuckoo:$version" version)
# Not by version.sh: that would say -dirty here too, were the source so.
[[ $said == "$version-$(git rev-parse HEAD | cut -c1-7)" ]] ||
  { echo "release-image.sh: the image says that it is $said" >&2; exit 1; }
if [[ -n $repository ]]; then
  build "${both[@]}" --tag "$repository:$version" --push --metadata-file "$work/pushed.json"
  jq -er '."containerimage.digest"' "$work/pushed.json"
fi
