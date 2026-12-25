# SPDX-License-Identifier: Apache-2.0
#
# What run.sh needs to know of an rpm.
format=rpm
amd64=x86_64
arm64=aarch64
contents() { # contents ARCHITECTURE
  for p in /packages/*"$1.rpm"; do
    rpm -qp --qf '%{NAME} %{ARCH} %{LICENSE}\n' "$p"
    rpm -qp --qf '[%{FILEMODES:perms} %{FILEUSERNAME}/%{FILEGROUPNAME} %{FILENAMES} %{FILELINKTOS}\n]' "$p" |
      sed 's/ *$//'
    rpm -qp --requires "$p" | grep -v '^rpmlib' | sed 's/^/requires /'
    rpm -qp --provides "$p" | sed 's/^/provides /; s/ = .*//'
    rpm -qp --scripts "$p" | grep -oE '^(pre|post)[a-z]+ scriptlet'
    echo
  done
}
