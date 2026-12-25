# SPDX-License-Identifier: Apache-2.0
#
# What run.sh needs to know of a deb.
format=deb
amd64=amd64
arm64=arm64
contents() { # contents ARCHITECTURE
  for p in /packages/*"$1.deb"; do
    dpkg-deb -f "$p" Package Architecture Depends Conflicts Provides
    dpkg-deb --ctrl-tarfile "$p" | tar -t | grep -vE '^\./(control|md5sums)$' | tr '\n' ' '
    echo
    dpkg-deb -c "$p" | awk '{ print $1, $2, $6, $7, $8 }' | sed 's/ *$//'
    echo
  done
}
