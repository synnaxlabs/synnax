#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Installs runner-updates.service on an Ubuntu runner. It installs security updates at
# boot, before the GitHub runner starts, and replaces the package timers of Ubuntu.
# agent_install.sh and the runner image (infra/runner-images) run it, as root.
#
# Usage: updates_install.sh COMMAND, where COMMAND runs security_updates.py.

set -euo pipefail

command=$1

# Ubuntu's own timers fire minutes after the boot of a stopped runner, during a job.
systemctl mask --now apt-daily.timer apt-daily-upgrade.timer > /dev/null 2>&1
# An apt-get in a job runs needrestart too, and a restart of the runner or Docker cancels
# the job. The next boot loads the new libraries. The apt hook of Ubuntu restarts every
# service, whatever restart says, unless a UI is set.
mkdir -p /etc/needrestart/conf.d
cat > /etc/needrestart/conf.d/runners.conf << 'EOF'
$nrconf{restart} = 'l';
$nrconf{ui} = 'NeedRestart::UI::stdio';
EOF
# Runs at boot only, so an install during a job never starts it. The GitHub runner waits
# until the script reports ready, or until the start times out, such as when uv hangs. A
# stop signals the command alone, and uv passes it to the script, so the package in
# progress can finish.
cat > /etc/systemd/system/runner-updates.service << EOF
[Unit]
Description=Security updates before the GitHub runner starts
After=network-online.target
Wants=network-online.target

[Service]
Type=notify
NotifyAccess=all
Environment=DEBIAN_FRONTEND=noninteractive
ExecStart=$command
TimeoutStartSec=170
TimeoutStopSec=90
KillMode=mixed

[Install]
WantedBy=multi-user.target
EOF
systemctl daemon-reload
systemctl enable runner-updates.service > /dev/null 2>&1
