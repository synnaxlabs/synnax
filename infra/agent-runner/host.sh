#!/bin/sh

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Host settings that every seat must have. An SSM association runs this script as root
# on each seat at each apply that changes it and every 30 minutes, so each step must be
# safe to run again. SSM runs it with sh, so it must be POSIX sh.

set -eu

# Unattended upgrades run needrestart, which restarts each service that uses an upgraded
# library. A restart of a runner, Docker, or containerd cancels the running job. A seat
# stops once idle, so the next boot loads the new libraries.
mkdir -p /etc/needrestart/conf.d
cat > /etc/needrestart/conf.d/runners.conf << 'EOF'
$nrconf{override_rc}{qr(^(?:actions\.runner\.|docker\.|containerd\.))} = 0;
EOF
