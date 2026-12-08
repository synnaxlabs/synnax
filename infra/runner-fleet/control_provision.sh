#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Bootstraps the control host on Ubuntu 24.04. cloud-init runs it once, as root.
# `control.sh register` then adds the runners. Each runner runs as its own user with no
# sudo, so two jobs at once cannot read each other's tokens.

set -euxo pipefail

NODE_MAJOR=26
RUNNER_VERSION=2.338.2
UV_VERSION=0.13.0
PNPM_VERSION=12.21.0
export DEBIAN_FRONTEND=noninteractive

apt-get update
apt-get install -y git curl unzip jq python3
curl -fsSL https://cli.github.com/packages/githubcli-archive-keyring.gpg \
    -o /usr/share/keyrings/githubcli-archive-keyring.gpg
echo "deb [signed-by=/usr/share/keyrings/githubcli-archive-keyring.gpg]" \
    "https://cli.github.com/packages stable main" > /etc/apt/sources.list.d/gh.list
curl -fsSL "https://deb.nodesource.com/setup_$NODE_MAJOR.x" | bash -
apt-get install -y gh nodejs
npm install -g "pnpm@$PNPM_VERSION"
curl -LsSf "https://astral.sh/uv/$UV_VERSION/install.sh" \
    | env UV_INSTALL_DIR=/usr/local/bin sh
# Check - Runners reads the seats and logins with the AWS CLI.
curl -fsSL -o /tmp/awscli.zip https://awscli.amazonaws.com/awscli-exe-linux-x86_64.zip
unzip -q /tmp/awscli.zip -d /tmp
/tmp/aws/install
rm -rf /tmp/awscli.zip /tmp/aws

# Many runners start a job at once, so swap absorbs a burst of memory use.
if [ ! -e /swapfile ]; then
    fallocate -l 4G /swapfile
    chmod 600 /swapfile
    mkswap /swapfile
    echo "/swapfile none swap sw 0 0" >> /etc/fstab
    swapon /swapfile
fi

# An upgraded library makes needrestart restart the services that use it, and a restart
# of a runner cancels its job.
mkdir -p /etc/needrestart/conf.d
cat > /etc/needrestart/conf.d/runners.conf << 'EOF'
$nrconf{override_rc}{qr(^control-runner@)} = 0;
EOF

# Only root, which runs the SSM agent, may reach the metadata service. A job then cannot
# get the instance role's credentials.
cat > /usr/local/bin/control-imds << 'EOF'
#!/bin/sh
set -- OUTPUT -d 169.254.169.254 -m owner ! --uid-owner 0 -j REJECT
iptables -C "$@" 2> /dev/null || iptables -I "$@"
EOF
chmod 755 /usr/local/bin/control-imds
cat > /etc/systemd/system/control-imds.service << 'EOF'
[Unit]
Description=Block the metadata service for all users except root
[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/usr/local/bin/control-imds
[Install]
WantedBy=multi-user.target
EOF

# Deletes what a job left in its runner's work folder and its user's home, such as a
# checkout or a downloaded action, so nothing reaches the next job. The runner runs it
# after each job, and systemd before each start, which covers a job cut short. The
# runner empties _temp itself.
cat > /usr/local/bin/control-clean << 'EOF'
#!/bin/bash
set -euo pipefail
user=$(id -un)
case $user in control-[0-9]*) ;; *) echo "not a control runner user" >&2; exit 1 ;; esac
work=/opt/control-runners/$user/_work
if [ -d "$work" ]; then
    find "$work" -mindepth 1 -maxdepth 1 ! -name _temp -exec rm -rf {} +
fi
find "/home/$user" -ignore_readdir_race -mindepth 1 -delete
EOF
chmod 755 /usr/local/bin/control-clean

# One service per runner user. The runner's install is its own, so it can update
# itself, and the rest of the disk is read-only to it.
cat > /etc/systemd/system/control-runner@.service << 'EOF'
[Unit]
Description=GitHub runner %i
After=network-online.target control-imds.service
Wants=network-online.target
Requires=control-imds.service
[Service]
User=%i
WorkingDirectory=/opt/control-runners/%i
ExecStartPre=/usr/local/bin/control-clean
ExecStart=/opt/control-runners/%i/runsvc.sh
KillMode=process
KillSignal=SIGTERM
TimeoutStopSec=5min
Restart=always
RestartSec=10
PrivateTmp=yes
UMask=0077
NoNewPrivileges=yes
ProtectSystem=strict
ReadWritePaths=/opt/control-runners/%i /home/%i
[Install]
WantedBy=multi-user.target
EOF
systemctl daemon-reload
systemctl enable --now control-imds.service

# Each runner copies this install. `control.sh register` adds them.
RUNNER_DIR=/opt/actions-runner
mkdir -p "$RUNNER_DIR" /opt/control-runners
RUNNER_URL=https://github.com/actions/runner/releases/download/v$RUNNER_VERSION
curl -fsSL "$RUNNER_URL/actions-runner-linux-x64-$RUNNER_VERSION.tar.gz" \
    | tar -C "$RUNNER_DIR" -xz
"$RUNNER_DIR/bin/installdependencies.sh"
