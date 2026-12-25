#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Fails if the package cuckoo-pib has a file that others than its owner may write, built with a umask and of a
# checkout that let the group write. NFPM is the tool, as the Makefile names it.
set -euo pipefail
: "${NFPM:?}"
cd "$(dirname "$0")/.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
umask 002
mkdir -p "$work/internal/guest" "$work/pib/source" "$work/third_party"
cp -r packaging "$work"
cp -r internal/guest/testdata "$work/internal/guest"
cp -r third_party/pib "$work/third_party"
cp packaging/pib/* "$work/pib"
cp third_party/pib/*.[ch] "$work/pib/source"
echo program > "$work/cuckoo-pib"
echo licences > "$work/cuckoo-pib.licenses"
sed -i 's|PIB_DIR|pib|' "$work/packaging/cuckoo-pib.yaml"
chmod -R g+w "$work"
chmod a+x "$work/cuckoo-pib"
GOBIN=$work/bin "${GO:-go}" install "$NFPM"
export ARCH=amd64 VERSION=v0.0.0 BUILT=. PIB=pib PIB_VERSION=0.0.0
(cd "$work" && bin/nfpm package --config packaging/cuckoo-pib.yaml --packager deb --target package.deb)
files=$(ar p "$work/package.deb" data.tar.gz | tar -tvz)
for file in /usr/bin/cuckoo-pib /pib_main.c; do grep -q "$file\$" <<< "$files"; done
if grep -E '^[^l]....w|^[^l].......w' <<< "$files"; then
  echo "others than their owner may write these" >&2
  exit 1
fi
