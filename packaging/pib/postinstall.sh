#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# Of the deb and the rpm. It has DKMS build the module for each kernel here whose headers are here too. An installation does not
# fail by a kernel for which that cannot be done, but says so.
name=cuckoo-pib version=@VERSION@
dkms add -m $name -v "$version" > /dev/null 2>&1 # may be there, after an installation that was cut short
built=
for kernel in /lib/modules/*; do
  kernel=${kernel##*/}
  if [ ! -e "/lib/modules/$kernel/build/Makefile" ]; then
    [ ! -e "/lib/modules/$kernel/modules.builtin" ] || echo "$name: no headers for the kernel $kernel, so no module for it" >&2
  # Two versions of the package have one of the module, which DKMS would take for no newer
  elif dkms install -m $name -v "$version" -k "$kernel" --force; then
    built=1
  else
    echo "$name: the module was not built for the kernel $kernel" >&2
  fi
done
[ -n "$built" ] || echo "$name: there is no module. Install the headers of a kernel, and then: dkms autoinstall" >&2
[ -d /run/systemd/system ] || exit 0
systemctl daemon-reload
# While the unit is active this does nothing, and the cards stay as they are
systemctl start cuckoo-pib.service || echo "$name: the unit did not start, see: systemctl status cuckoo-pib" >&2
exit 0
