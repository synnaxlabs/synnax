#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Checks a machine that EC2 Image Builder launched from the new Ubuntu runner image. A
# failure keeps the image from its release (linux.tf). USE_BAZEL_VERSION is the Bazel
# release of the repo. Two braces in a row are not allowed, as in install_linux.sh.

# No -e: every check runs, so one build shows all the failures.
set -uo pipefail

RUNNER=/home/ubuntu/actions-runner
failures=()

# Runs a command and prints its output. Notes a failure when it prints nothing or ends
# with an exit code.
check() {
    local name=$1 output status
    shift
    output=$("$@" 2>&1)
    status=$?
    [[ -z $output ]] || awk '{print "    " $0}' <<< "$output"
    if ((status != 0)); then
        echo "FAILED: $name, exit code $status"
    elif [[ -z $output ]]; then
        echo "FAILED: $name, no result"
    else
        echo "ok: $name"
        return
    fi
    failures+=("$name")
}

# Runs a command as the user of the GitHub runner.
as_runner() {
    sudo -H -u ubuntu env "USE_BAZEL_VERSION=$USE_BAZEL_VERSION" "$@"
}

bazel_release() {
    local version
    version=$(as_runner bazel --version)
    echo "$version"
    [[ $version == *"bazel $USE_BAZEL_VERSION" ]]
}

compile() {
    cat > main.cpp << 'EOF'
#include <format>
#include <iostream>
static_assert(__GNUC__ == 13);
int main() { std::cout << std::format("compiled with GCC {}\n", __VERSION__); }
EOF
    as_runner g++ -std=c++20 -fuse-ld=lld -o main main.cpp && ./main
}

# vcan carries the SocketCAN tests, and zram the swap that an agents deploy sets up.
kernel_modules() {
    modprobe vcan && modprobe zram && lsmod | grep -E '^(vcan|zram) '
}

masked() {
    local unit state status=0
    for unit in ssh.service ssh.socket apt-daily.timer apt-daily-upgrade.timer; do
        state=$(systemctl is-enabled "$unit" 2>&1)
        echo "$unit: $state"
        [[ $state == masked ]] || status=1
    done
    return "$status"
}

closed_ports() {
    local listening open
    listening=$(ss --no-header --tcp --listening --numeric) || return
    open=$(awk '$4 !~ /^(127\.|\[::1\])/' <<< "$listening")
    if [[ -n $open ]]; then
        echo "$open"
        return 1
    fi
    echo closed
}

# The first boot must install the security updates and report to SSM.
security_updates() {
    local log
    # Waits for the run of the boot. When it is over, this run finds nothing due.
    systemctl start --wait runner-updates.service
    log=$(journalctl --boot --unit runner-updates.service --no-pager --output cat)
    echo "$log"
    [[ $log =~ [0-9]\ security\ updates\ left && $log != *"Failed with result"* ]]
}

# Lists what is left of a registration or of a secret under the root folder $1. A
# machine with the identity of another one can remove that runner from GitHub.
no_identity() {
    local found
    found=$({
        find "$1$RUNNER" -maxdepth 1 \
            \( -name '.runner*' -o -name '.credentials*' -o -name .env \)
        find "$1/etc/systemd/system" -name 'actions.runner.*' \
            -o -name github-runner.service -o -name runner-agent.service
        find "$1/etc/github-runner.env" \
            "$1"/opt/runner-telemetry/{runner_name,agent_commit}.txt \
            "$1"/{root,home/ubuntu}/{.aws,.netrc,.git-credentials,.config/gh} \
            "$1"/{root,home/ubuntu}/.docker/config.json -maxdepth 0
        # cloud-init leaves an empty file on a machine with no key pair.
        grep -lE '^[^#[:space:]]' "$1"/{root,home/ubuntu}/.ssh/authorized_keys
        grep -oE '^[^#=]*(PAT|TOKEN|SECRET|PASSWORD)=' "$1/etc/environment"
    } 2> /dev/null)
    if [[ -n $found ]]; then
        echo "$found"
        return 1
    fi
    echo clean
}

# Bazelisk and other tools act on the workspace they start in, so no check may start in
# one.
folder=$(mktemp -d)
chown ubuntu "$folder"
cd "$folder" || exit 1

# First, as an update can restart Docker.
check 'security updates at boot' security_updates
check 'sudo without a password' as_runner sudo -n id
check 'Git' as_runner git --version
check 'Git LFS' as_runner git lfs version
check 'GitHub CLI' as_runner gh --version
check 'Bazel' bazel_release
check 'GCC 13 and lld' compile
check 'Autoconf' as_runner autoconf --version
check 'Automake' as_runner automake --version
check 'Libtool' as_runner libtoolize --version
check 'Docker' as_runner docker info
check 'Docker Buildx' as_runner docker buildx version
check 'Python' as_runner python3 --version
check 'jq' as_runner jq --version
check 'unzip' as_runner unzip -v
check 'zstd' as_runner zstd --version
check 'GitHub runner' as_runner "$RUNNER/bin/Runner.Listener" --version
check 'kernel modules' kernel_modules
check 'SSM agent' systemctl is-active snap.amazon-ssm-agent.amazon-ssm-agent.service
check 'no SSH and no package timers' masked
check 'no open port' closed_ports
check 'no identity and no secret' no_identity ''

if ((${#failures[@]} > 0)); then
    printf -v names '%s, ' "${failures[@]}"
    echo "Failed: ${names%, }"
    exit 1
fi
