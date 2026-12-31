#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Installs agent_boot.py at a commit on an Ubuntu runner and restarts the agent. Also
# installs start-runner.sh, the job-started.sh hook and the go-cache-floor.sh it calls,
# github-runner.service for the runner name prefix and labels of the runner's pool,
# swap compressed in RAM, runner-disk-floor.service, which keeps 5 GB free on the disk
# between jobs, and runner-updates.service, which installs security updates at boot,
# before the GitHub runner starts. It sets the labels of the registered runner at once.
# A running GitHub runner keeps running until its next start. With --no-runner <name>,
# it installs the agent alone.

set -euo pipefail

commit=$1
host=$2
ca=$3
if [[ $4 == --no-runner ]]; then
    name=$5
else
    name=
    prefix=$4
    labels=$5
fi

dir=/opt/runner-telemetry
runner=/home/ubuntu/actions-runner
uv=https://github.com/astral-sh/uv/releases/download/0.12.5
# From the uv release. Change it with the version, here and in agent_install.ps1.
uv_sha256=68a509da24b06b4223a1c0175fb5eb5bc79342b76cbeff0cfe51ac3f5b17b6b2
source=https://raw.githubusercontent.com/synnaxlabs/synnax/$commit/scripts/runners

files=(agent_boot.py launch.py pyproject.toml uv.lock)
flags="--host $host --secure"
if [[ -n $name ]]; then
    flags+=" --runner-name $name --no-runner"
else
    files+=(start-runner.sh go-cache-floor.sh job-started.sh disk-floor.sh
        security_updates.py)
    [[ -x $runner/config.sh ]] || {
        echo "no GitHub runner in $runner" >&2
        exit 1
    }
    grep -q '^GITHUB_PAT=.' /etc/github-runner.env || {
        echo "/etc/github-runner.env has no GITHUB_PAT" >&2
        exit 1
    }
fi
mkdir -p "$dir"
if [[ ! -x $dir/uv ]]; then
    curl -fsSL -o /tmp/uv.tgz "$uv/uv-x86_64-unknown-linux-gnu.tar.gz"
    echo "$uv_sha256  /tmp/uv.tgz" | sha256sum -c -
    tar -xzf /tmp/uv.tgz -C "$dir" --strip-components=1
    rm -f /tmp/uv.tgz
fi
# Every download ends before the first write, so a failure keeps the old install.
staging=$(mktemp -d)
trap 'rm -rf "$staging"' EXIT
for file in "${files[@]}"; do
    curl -fsSL -o "$staging/$file" "$source/$file"
done
if [[ -z $name ]]; then
    # A rename gives a new inode, so a running runner keeps reading the old script. The
    # hook calls go-cache-floor.sh, so that script goes first.
    for script in start-runner.sh go-cache-floor.sh job-started.sh; do
        install -m 755 "$staging/$script" "$runner/$script.new"
        mv "$runner/$script.new" "$runner/$script"
        rm "$staging/$script"
    done
    install -m 755 "$staging/disk-floor.sh" /usr/local/sbin/runner-disk-floor
    rm "$staging/disk-floor.sh"
    cat > /etc/systemd/system/github-runner.service << EOF
[Unit]
Description=GitHub Actions Runner
After=network-online.target ec2-reset.service docker.service runner-updates.service
Wants=network-online.target
Wants=ec2-reset.service
Wants=docker.service

[Service]
# One OOM-killed child must not take the Worker down with it: systemd would then
# tear down the whole cgroup and the job would skip its Stop containers step.
OOMPolicy=continue
Type=simple
User=ubuntu
WorkingDirectory=$runner
EnvironmentFile=/etc/github-runner.env
Environment="RUNNER_PREFIX=$prefix" "RUNNER_LABELS=$labels"
Environment="ACTIONS_RUNNER_HOOK_JOB_STARTED=$runner/job-started.sh"
ExecStart=$runner/start-runner.sh
Restart=always
RestartSec=10

[Install]
WantedBy=multi-user.target
EOF
    # The agent starts the GitHub runner, so the runner must not start at boot.
    if systemctl is-enabled --quiet github-runner.service 2> /dev/null; then
        systemctl disable github-runner.service
    fi
    # Without swap, a job near the memory limit makes the kernel drop the page cache
    # of every process, and the runner goes silent until GitHub fails the job. Swap
    # compressed in RAM keeps the runner responsive.
    cat > /usr/local/sbin/zram-swap << 'EOF'
#!/usr/bin/env bash
set -euo pipefail
swapon --show=NAME --noheadings | grep -q '^/dev/zram' && exit 0
# udev can hold a new zram0 open, which fails the reset that zramctl does first, so
# sysfs sets the device up. A failed earlier start can leave it set up already.
modprobe zram
if [[ $(< /sys/block/zram0/disksize) == 0 ]]; then
    echo zstd > /sys/block/zram0/comp_algorithm
    free -b | awk '/^Mem/ {print $2}' > /sys/block/zram0/disksize
fi
mkswap /dev/zram0 > /dev/null
swapon --priority 100 /dev/zram0
EOF
    chmod 755 /usr/local/sbin/zram-swap
    echo "vm.swappiness = 180" > /etc/sysctl.d/90-zram-swap.conf
    sysctl -q -p /etc/sysctl.d/90-zram-swap.conf
    cat > /etc/systemd/system/zram-swap.service << EOF
[Unit]
Description=Swap compressed in RAM

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/usr/local/sbin/zram-swap

[Install]
WantedBy=multi-user.target
EOF
    cat > /etc/systemd/system/runner-disk-floor.service << EOF
[Unit]
Description=Free space on the disk between runner jobs

[Service]
Type=simple
ExecStart=/bin/bash -c 'while sleep 2; do runner-disk-floor 5 /home/ubuntu || :; done'
Restart=always

[Install]
WantedBy=multi-user.target
EOF
    # Ubuntu's own timers fire minutes after the boot of a stopped runner, during a job.
    systemctl mask --now apt-daily.timer apt-daily-upgrade.timer > /dev/null 2>&1
    # An apt-get in a job runs needrestart too, and a restart of the runner or Docker
    # cancels the job. The next boot loads the new libraries. The apt hook of Ubuntu
    # restarts every service, whatever restart says, unless a UI is set.
    mkdir -p /etc/needrestart/conf.d
    cat > /etc/needrestart/conf.d/runners.conf << 'EOF'
$nrconf{restart} = 'l';
$nrconf{ui} = 'NeedRestart::UI::stdio';
EOF
    # Runs at boot only, so an install during a job never starts it. The GitHub runner
    # waits until the script reports ready, or until the start times out, such as when
    # uv hangs. A stop signals uv alone, which passes it to the script, so the package in
    # progress can finish.
    cat > /etc/systemd/system/runner-updates.service << EOF
[Unit]
Description=Security updates before the GitHub runner starts
After=network-online.target
Wants=network-online.target

[Service]
Type=notify
NotifyAccess=all
Environment=UV_CACHE_DIR=$dir/uv-cache DEBIAN_FRONTEND=noninteractive
ExecStart=$dir/uv run --no-project --isolated $dir/launch.py $dir/security_updates.py
TimeoutStartSec=170
TimeoutStopSec=90
KillMode=mixed

[Install]
WantedBy=multi-user.target
EOF
    systemctl daemon-reload
    systemctl enable runner-updates.service > /dev/null 2>&1
    # A runner that is up keeps its old labels until its next start, and a busy one is
    # never drained, so the labels change now.
    RUNNER_PREFIX=$prefix RUNNER_LABELS=$labels \
        GITHUB_PAT=$(sed -n 's/^GITHUB_PAT=//p' /etc/github-runner.env) \
        "$runner/start-runner.sh" --labels
    if ! systemctl enable --now zram-swap.service; then
        journalctl --unit zram-swap.service --boot --no-pager --lines 20
        exit 1
    fi
    systemctl enable runner-disk-floor.service > /dev/null 2>&1
    systemctl restart runner-disk-floor.service
fi
mv "$staging"/* "$dir/"
# agent_boot.py then downloads every agent file at the deployed commit.
rm -f "$dir/agent_commit.txt"
base64 -d <<< "$ca" > "$dir/ca.crt"
log=$dir/agent.out.log
if [[ -f $log ]] && (($(stat -c%s "$log") > 5242880)); then
    : > "$log"
fi
cat > /etc/systemd/system/runner-agent.service << EOF
[Unit]
Description=Synnax runner telemetry
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
WorkingDirectory=$dir
Environment=UV_CACHE_DIR=$dir/uv-cache
ExecStart=$dir/uv run --no-project --isolated $dir/launch.py $dir/agent_boot.py \\
    $flags
Restart=always
RestartSec=15
Nice=19
IOSchedulingClass=idle
StandardOutput=append:$log
StandardError=append:$log

[Install]
WantedBy=multi-user.target
EOF
systemctl daemon-reload
systemctl enable runner-agent.service > /dev/null 2>&1
systemctl restart runner-agent.service
sleep 5
if ! systemctl is-active --quiet runner-agent.service; then
    echo "runner-agent.service did not stay up" >&2
    exit 1
fi
echo "Installed agent_boot.py at $commit"
