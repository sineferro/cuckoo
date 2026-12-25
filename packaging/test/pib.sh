# SPDX-License-Identifier: Apache-2.0
#
# Runs in a container of a distribution, as root, on /packages, and on older ones in /old, with the word "backports" for
# Debian's kernel from there. See scripts/test-pib.sh.
set -eu
export LC_ALL=C DEBIAN_FRONTEND=noninteractive
fail() { echo "FAILED: $*" >&2; exit 1; }
quiet() { "$@" > /tmp/said 2>&1 < /dev/null || { tail -n 60 /tmp/said; fail "$*"; }; }

if command -v dpkg > /dev/null; then
  . /etc/os-release
  quiet apt-get update
  case $ID-${1:-} in
    debian-backports)
      echo "deb http://deb.debian.org/debian $VERSION_CODENAME-backports main" > /etc/apt/sources.list.d/backports.list
      quiet apt-get update
      quiet apt-get install -y -t "$VERSION_CODENAME-backports" linux-headers-amd64
      ;;
    debian-*) quiet apt-get install -y linux-headers-amd64 ;;
    *) quiet apt-get install -y linux-headers-generic ;;
  esac
  package=$(echo /packages/cuckoo-pib_*_amd64.deb) old=$(echo /old/cuckoo-pib_*_amd64.deb)
  version() { dpkg-query -f '${Version}' -W cuckoo-pib; }
  install() { apt-get install -y --no-install-recommends "$@"; }
  again() { apt-get install -y --reinstall "$@"; }
  remove() { apt-get remove -y "$@"; }
else
  quiet dnf install -y epel-release
  quiet dnf install -y kernel-devel
  # A machine has this by the kernel itself, which there is no use for here.
  for headers in /usr/src/kernels/*; do
    mkdir -p "/lib/modules/${headers##*/}"
    ln -s "$headers" "/lib/modules/${headers##*/}/build"
  done
  package=$(echo /packages/cuckoo-pib-*.x86_64.rpm) old=$(echo /old/cuckoo-pib-*.x86_64.rpm)
  version() { rpm -q --qf '%{VERSION}' cuckoo-pib; }
  install() { dnf install -y "$@"; }
  again() { dnf reinstall -y "$@"; }
  remove() { rpm -e "$@"; }
fi

# The module is there for each kernel that has headers, and is of the source that is there, and no other.
built() {
  source=$(ls -d /usr/src/cuckoo-pib-*)
  [ -d "$source" ] || fail "the sources are: $source"
  kernels=0
  for kernel in /lib/modules/*; do
    kernel=${kernel##*/}
    [ -e "/lib/modules/$kernel/build/Makefile" ] || continue
    module=$(find "/lib/modules/$kernel" -name 'pib.ko*')
    [ -n "$module" ] || fail "no module for $kernel"
    [ "$(modinfo -F vermagic "$module" | cut -d' ' -f1)" = "$kernel" ] || fail "$module is for another kernel"
    modinfo -F parm "$module" | grep -q '^guid:' || fail "$module has not the driver's options"
    dkms status -m cuckoo-pib -v "${source#/usr/src/cuckoo-pib-}" -k "$kernel" | grep -q installed ||
      fail "$module is not of $source: $(dkms status -m cuckoo-pib)"
    echo "built for $kernel"
    kernels=$((kernels + 1))
  done
  [ $kernels != 0 ] || fail "there are no headers"
}

quiet install "$old"
was=$(version)
echo mine > /etc/cuckoo-pib/cards.yaml
quiet install "$package"
[ "$(version)" != "$was" ] || fail "the version is still $was"
[ "$(cat /etc/cuckoo-pib/cards.yaml)" = mine ] || fail "an upgrade changed the user's file"
rm /etc/cuckoo-pib/cards.yaml
# The program says the tag and the commit, and the package the tag, or else what Go makes of the commit.
said=$(cuckoo-pib version | sed 's/-dirty$//')
case "v$(version | tr '~_' -)" in
  "${said%-*}" | "${said%-*}+dirty" | *-"$said"*) ;;
  *) fail "$said is in the package $(version)" ;;
esac
built
cat /tmp/said | grep -E '^cuckoo-pib:|[Dd]eprecat' || true
quiet again "$package"
built
quiet remove cuckoo-pib
[ -z "$(find /lib/modules -name 'pib.ko*')" ] && [ ! -e /var/lib/dkms/cuckoo-pib ] && [ ! -e /usr/bin/cuckoo-pib ] &&
  [ ! -e /etc/cuckoo-pib ] &&
  [ -z "$(ls -d /usr/src/cuckoo-pib* 2> /dev/null)" ] ||
  fail "something is left: $(find /lib/modules /var/lib/dkms /usr/src -name '*pib*')"
