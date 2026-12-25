# SPDX-License-Identifier: Apache-2.0
#
# Runs in a container of a distribution, as root, on /packages. See scripts/test-packages.sh.
set -eu
export LC_ALL=C
fail() { echo "FAILED: $*" >&2; exit 1; }
same() { # same WANT GOT: a small image has no diff
  [ "$(cat "$1")" != "$(cat "$2")" ] || return 0
  grep -vxFf "$2" "$1" | sed 's/^/only wanted: /'
  grep -vxFf "$1" "$2" | sed 's/^/only there: /'
  return 1
}

if command -v dpkg > /dev/null; then
  . /test/deb.sh
else
  . /test/rpm.sh
fi

for arch in "$amd64" "$arm64"; do
  contents "$arch" | sed "s/$arch/ARCH/; s/x86[_-]64/ARCH/; s/aarch-*64/ARCH/" |
    sed "s|/usr/src/cuckoo-pib-[^/]*|/usr/src/cuckoo-pib-VERSION|" > /tmp/contents
  same "/test/$format.txt" /tmp/contents || fail "the package for $arch does not have what it should"
done
