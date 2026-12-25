# units.sh runs in it.
FROM debian:13@sha256:db311a288aef4e4e0a3c2c1de9a948150774c7a16ac449fc117c899faff8902c
RUN apt-get update && apt-get install -y --no-install-recommends kmod systemd udev
# Not privileged, so that it leaves the devices and the settings of your computer alone. Of its own control groups it is the owner.
CMD ["sh", "-c", "mount -t cgroup2 none /sys/fs/cgroup && exec /usr/lib/systemd/systemd --unit=basic.target"]
