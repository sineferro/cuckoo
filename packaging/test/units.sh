# SPDX-License-Identifier: Apache-2.0
#
# Runs in a container whose PID 1 is systemd, as root, on /packages. There is no udev that runs.
# See scripts/test-packages.sh.
set -eu
export LC_ALL=C DEBIAN_FRONTEND=noninteractive
fail() { echo "FAILED: $*" >&2; journalctl -o cat --no-pager -n 40 >&2; exit 1; }
is() { # is UNIT PROPERTY VALUE
  got=$(systemctl show --property "$2" --value "$1")
  [ "$got" = "$3" ] || fail "$1: $2 is '$got' and not '$3'"
}
until_so() { timeout 20 sh -c "until $1; do sleep 0.1; done" || fail "never: $1"; }

until_so 'systemctl is-system-running | grep -qE "running|degraded"' # a container cannot have all that a machine has

# The driver's unit, without its package, which wants DKMS. A stand-in for modprobe has the one word that the module was given last.
dpkg-deb --fsys-tarfile /packages/cuckoo-pib_*_amd64.deb |
  tar -xC / ./etc/cuckoo-pib ./usr/bin/cuckoo-pib ./usr/lib/systemd/system ./usr/share/cuckoo-pib
rm /usr/sbin/modprobe
cat > /usr/sbin/modprobe << 'end'
#!/bin/sh
case "$1 $2" in
  "-r pib")
    [ ! -e /run/in-use ] || { echo "Module pib is in use." >&2; exit 1; }
    rm -f /run/loaded
    ;;
  "pib "*) [ -e /run/loaded ] || echo "$2" > /run/loaded ;;
esac
end
chmod +x /usr/sbin/modprobe
# The computer's own devices are seen in here, and a real card may have the example's names, which the unit refuses.
switch() { sed "s/192\.0\.2\.1/$1/; s/mlx5_/none_/" /usr/share/cuckoo-pib/cards.example.yaml > /etc/cuckoo-pib/cards.yaml; }
unit() { systemctl "$1" cuckoo-pib || fail "the unit did not $1"; }
loaded() { [ "$(cat /run/loaded)" = "addr=$1" ] || fail "the module has $(cat /run/loaded) and not $1"; }
systemctl daemon-reload
unit start
is cuckoo-pib ActiveState inactive
switch 192.0.2.1
unit start
loaded 192.0.2.1
switch 192.0.2.2
touch /run/in-use
! systemctl restart cuckoo-pib || fail "a restart that changed nothing succeeds"
loaded 192.0.2.1
is cuckoo-pib ActiveState failed
rm /run/in-use
unit restart
loaded 192.0.2.2
touch /run/in-use
systemctl stop cuckoo-pib
is cuckoo-pib ActiveState failed
rm /run/in-use
unit start
systemctl stop cuckoo-pib
is cuckoo-pib ActiveState inactive
[ ! -e /run/loaded ] || fail "a stop left the module"

# A file without a switch is refused, and the unit says so.
sed '/^switch:/,/^cards:/{/^cards:/!d}' /usr/share/cuckoo-pib/cards.example.yaml > /etc/cuckoo-pib/cards.yaml
! systemctl start cuckoo-pib || fail "it starts without a switch"
[ ! -e /run/loaded ] || fail "the module is loaded without a switch"
journalctl -o cat -u cuckoo-pib | grep -q 'names no switch' || fail "the journal does not say why"
