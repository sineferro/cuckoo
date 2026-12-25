#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Writes third_party/pib/changes.patch anew after a change to the driver pib. Upstream's files are those of the last commit
# without its patch.
set -euo pipefail
cd "$(dirname "$0")/.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
here=third_party/pib
mkdir "$work/a" "$work/b"
git archive "HEAD:$here" | tar -x -C "$work/a"
patch -R -p1 -s -d "$work/a" < "$work/a/changes.patch"
# What upstream does not have is there whole, and is in no patch.
for new in README.md WIRE.md Makefile changes.patch pib_compat.h pib_wire.h test/wire_test.c test/verbs_test.c; do
  rm -f "$work/a/$new"
done
(cd "$work/a" && find . -type f) | while read -r file; do
  mkdir -p "$work/b/${file%/*}"
  cp "$here/$file" "$work/b/$file"
done
status=0
(cd "$work" && git diff --no-index --no-prefix --full-index a b) > "$here/changes.patch" || status=$?
[[ $status == 1 ]] # there are differences
