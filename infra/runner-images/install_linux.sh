#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Installs the tools of an Ubuntu CI runner on a stock Ubuntu 24.04 image, and closes
# every way in but SSM. EC2 Image Builder runs it once, as root (linux.tf). It must not
# contain two braces in a row, which Image Builder reads as a variable.
#
# The workflows set up Go, Node.js, pnpm, uv, clang-format, and Java themselves.

set -euo pipefail

# A SHA-256 comes from the vendor's release page or checksum file. Change it with its
# version. A spec keeps the versions that other files also pin equal to theirs.
RUNNER_VERSION=2.339.1
RUNNER_SHA256=54f810059f43463d2caf9d57fec2fc04fab8f57fd207c6d77be57ff7f07ba11f
BAZELISK_VERSION=1.31.0
BAZELISK_SHA256=37c6c243a5a0d2cb6a16a74012c108c47ae9eb5c0455251881e66e7f393a4ce1
GH_VERSION=2.108.0
GH_SHA256=76a64c047e63e296c7dc193ec56918dd852b6da8f1dbeeab5e60eb1faed01b7f

RUNNER=/home/ubuntu/actions-runner
export DEBIAN_FRONTEND=noninteractive

# security_updates.py needs python3-boto3 and the update-notifier-common and
# unattended-upgrades packages. The modules of the linux-aws kernel hold vcan and zram.
# linux-modules-extra-aws stopped at an older kernel, which it would also install.
packages=(
    autoconf automake build-essential docker-buildx docker.io g++-13 git git-lfs jq
    libtool linux-aws lld python3 python3-boto3 unattended-upgrades unzip
    update-notifier-common xz-utils zstd
)
# What Playwright installs for Chromium on Ubuntu 24.04. A job installs a package that a
# newer Playwright adds.
# cspell:disable
packages+=(
    fonts-freefont-ttf fonts-ipafont-gothic fonts-liberation fonts-noto-color-emoji
    fonts-tlwg-loma-otf fonts-unifont fonts-wqy-zenhei libasound2t64
    libatk-bridge2.0-0t64 libatk1.0-0t64 libatspi2.0-0t64 libcairo2 libcups2t64
    libdbus-1-3 libdrm2 libfontconfig1 libfreetype6 libgbm1 libglib2.0-0t64 libnspr4
    libnss3 libpango-1.0-0 libx11-6 libxcb1 libxcomposite1 libxdamage1 libxext6
    libxfixes3 libxkbcommon0 libxrandr2 xfonts-cyrillic xfonts-scalable xvfb
)
# cspell:enable

downloads=$(mktemp -d)
# apt reads a local package as its own user.
chmod 755 "$downloads"
failed=()

# Downloads URL $1 to file $2, and notes a failure unless its SHA-256 is $3. The build
# stops after the last download, so it shows every bad one.
fetch() {
    local hash
    if ! curl -fsSL --retry 3 -o "$2" "$1"; then
        failed+=("The download of $1 failed")
        return
    fi
    hash=$(sha256sum "$2")
    hash=${hash%% *}
    [[ $hash == "$3" ]] || failed+=("The SHA-256 of $1 is $hash")
}

github=https://github.com
url=$github/cli/cli/releases/download/v$GH_VERSION
fetch "$url/gh_${GH_VERSION}_linux_amd64.deb" "$downloads/gh.deb" "$GH_SHA256"
url=$github/bazelbuild/bazelisk/releases/download/v$BAZELISK_VERSION
fetch "$url/bazelisk-linux-amd64" "$downloads/bazel" "$BAZELISK_SHA256"
url=$github/actions/runner/releases/download/v$RUNNER_VERSION
fetch "$url/actions-runner-linux-x64-$RUNNER_VERSION.tar.gz" "$downloads/runner.tgz" \
    "$RUNNER_SHA256"
if ((${#failed[@]} > 0)); then
    printf 'FAILED: %s\n' "${failed[@]}" >&2
    exit 1
fi

# cloud-init writes the apt sources, and an apt run of the first boot holds the lock. A
# warning of cloud-init is also an exit code.
cloud-init status --wait || true
systemctl stop apt-daily.service apt-daily-upgrade.service
apt-get update -qq
apt-get dist-upgrade -qq --yes
apt-get install -qq --yes "${packages[@]}" "$downloads/gh.deb"
install -m 755 "$downloads/bazel" /usr/local/bin/bazel
usermod --append --groups docker ubuntu

# Not registered. An agents deploy installs the start script on each machine, which
# registers the runner under the machine's own instance ID.
mkdir -p "$RUNNER"
tar -xzf "$downloads/runner.tgz" -C "$RUNNER"
"$RUNNER/bin/installdependencies.sh" # cspell:ignore installdependencies
chown -R ubuntu:ubuntu "$RUNNER"

# SSM is the only way in.
apt-get purge -qq --yes ec2-instance-connect
systemctl mask --now ssh.service ssh.socket

apt-get clean
rm -rf "$downloads"
