#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Builds the image of a release and pushes it. It gets its name last, so there is none by that name whose programs are not those
# of the release, or that does not start on this computer's architecture.
# Usage: scripts/publish-image.sh REPOSITORY VERSION PROGRAMS, as ghcr.io/sineferro/cuckoo v0.1.0 local/dist, where
# scripts/build-release.sh has built the programs of the release. It prints REPOSITORY:VERSION@DIGEST.
# It needs docker with buildx, whose builder can push by digest, and a login to the registry. One of your own does too.
set -euo pipefail
shopt -s inherit_errexit
cd "$(dirname "$0")/.."
repository=$1 version=$2 programs=$3
url=https://github.com/sineferro/cuckoo
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

docker buildx build --platform linux/amd64,linux/arm64 --provenance=false \
  --label "org.opencontainers.image.title=cuckoo" \
  --label "org.opencontainers.image.source=$url" \
  --label "org.opencontainers.image.version=$version" \
  --label "org.opencontainers.image.revision=$(git rev-parse HEAD)" \
  --label "org.opencontainers.image.created=$(TZ=UTC git log -1 --date=format-local:%Y-%m-%dT%H:%M:%SZ --format=%cd)" \
  --label "org.opencontainers.image.documentation=$url/blob/$version/docs/guides/container.md" \
  --output "type=image,name=$repository,push-by-digest=true,push=true" --output "type=local,dest=$work/image" \
  --metadata-file "$work/pushed.json" . >&2
digest=$(jq -er '."containerimage.digest"' "$work/pushed.json")
for arch in amd64 arm64; do cmp "$work/image/linux_$arch/usr/bin/cuckoo" "$programs/cuckoo-linux-$arch" >&2; done
said=$(docker run --rm "$repository@$digest" version)
# Not by version.sh: that would say -dirty here too, were the source so.
[[ $said == "$version-$(git rev-parse HEAD | cut -c1-7)" ]] ||
  { echo "publish-image.sh: the image says that it is $said" >&2; exit 1; }
docker buildx imagetools create --tag "$repository:$version" "$repository@$digest" >&2
echo "$repository:$version@$digest"
