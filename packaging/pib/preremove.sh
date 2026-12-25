#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# A deb calls it with a word, and an rpm with the number of versions that stay, after the new one's postinstall.
name=cuckoo-pib version=@VERSION@
case "$1" in
  remove | 0)
    if [ -d /run/systemd/system ]; then
      systemctl stop cuckoo-pib.service || exit 1
    fi
    # The unit's stop does nothing after one that failed
    if [ -d /sys/module/pib ] && ! modprobe -r pib; then
      echo "$name: the module pib was not unloaded, so it stays until the next boot" >&2
    fi
    ;;
  1)
    # rpm: of the same version again, what is there is the new one's
    [ "$(rpm -q $name 2> /dev/null | sort -u | wc -l)" != 1 ] || exit 0
    ;;
esac
dkms remove -m $name -v "$version" --all > /dev/null || true
