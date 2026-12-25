#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# Of the deb and the rpm. Else systemd goes on with a unit that is gone.
[ ! -d /run/systemd/system ] || systemctl daemon-reload
