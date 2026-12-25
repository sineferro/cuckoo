#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Checks a program, for any system, before it ships: it was built with no build tag and without cgo, it links only the modules
# that its own list allows, scripts/release-modules-NAME.txt, and it holds the version that it is to report. One for another
# system cannot run here, and -trimpath leaves -ldflags out of the build information, so the version is looked for in its
# bytes; one for this computer is run too, and has to print exactly that.
# Usage: scripts/check-release-binary.sh PROGRAM VERSION
set -euo pipefail
if [[ $# != 2 ]]; then
  echo "usage: check-release-binary.sh PROGRAM VERSION" >&2
  exit 2
fi
bin=$(realpath "$1") want=$2 go=${GO:-go}
cd "$(dirname "$0")/.."
bad() { echo "check-release-binary.sh: $bin $*" >&2; exit 1; }

info=$("$go" version -m "$bin")
setting() { awk -v k="$1=" '$1 == "build" && index($2, k) == 1 { print substr($2, length(k) + 1) }' <<< "$info"; }
[[ -n $(setting GOOS) ]] || bad "has no build settings, so nothing of it can be checked"
[[ -z $(setting -tags) ]] || bad "was built with the tags $(setting -tags)"
[[ $(setting CGO_ENABLED) == 0 ]] || bad "was built with cgo, so it needs the libraries of the computer that built it"

name=$(awk '$1 == "path" { sub(".*/", "", $2); print $2 }' <<< "$info")
case $name in
  cuckoo | cuckoo-pib) ;;
  *) bad "is $name, which no release has" ;;
esac
linked=$(awk '$1 == "=>" { print "replaced:", $2 } $1 == "dep" { print $2 }' <<< "$info")
[[ -n $linked ]] || bad "names no modules"
allowed=$(grep -v '^#' "scripts/release-modules-$name.txt" || true)
off=$(grep -vxF -f <(echo "$allowed") <<< "$linked" || true)
[[ -z $off ]] || bad "links what scripts/release-modules-$name.txt does not have:" $off

grep -aqF -- "$want" "$bin" || bad "does not hold the version $want"
! grep -aqF -- "$want-dirty" "$bin" || bad "holds the version $want-dirty"
if [[ $(setting GOOS)/$(setting GOARCH) == $("$go" env GOHOSTOS)/$("$go" env GOHOSTARCH) ]]; then
  got=$("$bin" version)
  [[ $got == "$want" ]] || bad "says the version $got, and not $want"
fi
