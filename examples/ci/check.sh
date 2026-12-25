#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# Runs in the guest as root, at its first boot. Put your installer, agent or test in its place. What it prints is shown on the
# runner, and the job fails if this does.
set -eux
apt-get -q update
DEBIAN_FRONTEND=noninteractive apt-get -q install -y --no-install-recommends mstflint pciutils
lspci -ks 01:00.0 | tee /run/card
grep -q 'driver in use: mlx5_core' /run/card
mstflint -d 01:00.0 q | tee /run/firmware
grep -q 28.99.1000 /run/firmware # as the card's file has it
grep . /sys/class/dmi/id/product_serial
