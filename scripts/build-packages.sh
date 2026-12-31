#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Builds the package cuckoo-pib, for a guest, into a directory, in the place of what is there: deb and rpm, for amd64 and arm64.
# Usage: scripts/build-packages.sh DIRECTORY
# VERSION is what git says, as the program has it, unless it is set. NFPM is the tool, as the Makefile names it.
set -euo pipefail
: "${NFPM:?}"
cd "$(dirname "$0")/.."
go=${GO:-go}
out=$1
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
version=$(scripts/version.sh)
release=$("$go" tool -n release)
mkdir -p "$out"
rm -f "$out"/cuckoo-pib[_-]*.{deb,rpm}

SOURCE_DATE_EPOCH=$(scripts/version.sh --time)
export SOURCE_DATE_EPOCH
for ARCH in amd64 arm64; do
  export ARCH BUILT=$work/$ARCH
  mkdir "$BUILT"
  # Without cgo, so that one build does for every distribution.
  CGO_ENABLED=0 GOOS=linux GOARCH=$ARCH "$go" build -trimpath -o "$BUILT/cuckoo-pib" \
    -ldflags "-X main.stamped=$version" ./cmd/cuckoo-pib
  "$release" check --modules scripts/release-modules-cuckoo-pib.txt "$BUILT/cuckoo-pib" "$version"
  {
    printf '==== The driver pib: LICENSE\n\n%s\n\n' "$(< third-party/pib/LICENSE)"
    GOOS=linux GOARCH=$ARCH "$release" licenses ./cmd/cuckoo-pib
  } > "$BUILT/cuckoo-pib.licenses"
  if [[ -z ${VERSION:-} ]]; then
    VERSION=$("$go" version -m "$BUILT/cuckoo-pib" | awk '$1 == "mod" { print $3 }')
    # Go knows no version without a repository, but the archive of a release has its tag.
    [[ $VERSION != "(devel)" ]] || VERSION=${version%-*}
    [[ $VERSION == v* ]] || { echo "build-packages.sh: nothing says the version: set VERSION, as v0.1.0" >&2; exit 1; }
  fi
  export VERSION
done

# The driver is source, and one for all. nFPM sets no variable in the names of scripts.
export PIB=$work/pib PIB_VERSION=${VERSION#v}
mkdir -p "$PIB/source"
cp third-party/pib/*.[ch] third-party/pib/{Makefile,LICENSE} "$PIB/source"
for file in dkms.conf postinstall.sh preremove.sh postremove.sh cuckoo-pib.service; do
  sed "s/@VERSION@/$PIB_VERSION/" "packaging/pib/$file" > "$PIB/$file"
done
mv "$PIB/dkms.conf" "$PIB/source"
chmod 0644 "$PIB"/source/* "$PIB/cuckoo-pib.service"
chmod 0755 "$PIB/source"
# Of a tree nFPM keeps the times.
find "$PIB/source" -exec touch --date="@$SOURCE_DATE_EPOCH" {} +
sed "s|PIB_DIR|$PIB|" packaging/cuckoo-pib.yaml > "$PIB/nfpm.yaml"
for ARCH in amd64 arm64; do
  export ARCH BUILT=$work/$ARCH
  for format in deb rpm; do
    "$go" run "$NFPM" package --config "$PIB/nfpm.yaml" --packager $format --target "$out"
  done
done
