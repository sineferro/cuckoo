#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Builds the image, and has it serve each of its example cards. Usage: scripts/test-image.sh [NAME], cuckoo:test if there is none.
# It needs BuildKit, by docker or nerdctl.
set -euo pipefail
cd "$(dirname "$0")/.."
containers=${CONTAINERS:-$(command -v docker || command -v nerdctl)}
image=${1:-cuckoo:test}
version=$(scripts/version.sh)
"$containers" build --tag "$image" .
said=$("$containers" run --rm --network none "$image" version)
[[ $said == "$version" ]] || { echo "the image says that it is $said" >&2; exit 1; }
user=$("$containers" image inspect --format '{{.Config.User}}' "$image")
[[ $user == 1000:1000 ]] || { echo "the image runs as '$user'" >&2; exit 1; }
name=cuckoo-image-test-$$ work=$(mktemp -d)
trap '"$containers" rm --force "$name" > /dev/null 2>&1 || true; rm -rf "$work"' EXIT
for card in examples/*.yaml; do
  flash=(--flash /cards/state)
  ! grep -q '^kind: ListedDevice$' "$card" || flash=()
  "$containers" run --detach --name "$name" --network none "$image" serve --card "/usr/share/cuckoo/${card##*/}" \
    "${flash[@]}" --socket /cards/card --listen unix:/cards/control > /dev/null
  ready=
  for _ in {1..50}; do
    ready=$("$containers" logs "$name" 2> /dev/null)
    [[ -z $ready ]] || break
    sleep 0.2
  done
  [[ $ready == *'"/cards/card"'* ]] || { "$containers" logs "$name" >&2; echo "$card is not served" >&2; exit 1; }
  "$containers" cp "$name:/usr/share/doc/cuckoo/copyright" "$work/copyright"
  grep -q '^==== Go: LICENSE$' "$work/copyright" || { echo "the image has no licences" >&2; exit 1; }
  "$containers" stop "$name" > /dev/null
  code=$("$containers" inspect --format '{{.State.ExitCode}}' "$name")
  [[ $code == 0 ]] || { echo "$card ended with $code" >&2; exit 1; }
  "$containers" rm "$name" > /dev/null
done
