#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Bootstraps a seat instance on Ubuntu 24.04. cloud-init runs it once, as root. It is a
# Terraform template: write $VAR, never the brace form, which Terraform interpolates.

set -euxo pipefail

# A SHA-256 comes from the vendor's release page or checksum file. Change it with its
# version. The two keys sign the APT repositories of GitHub CLI and NodeSource: when a
# vendor replaces its key, confirm the new fingerprint, then change the hash.
GO_VERSION=1.27.5
GO_SHA256=174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91
NODE_MAJOR=26
GH_KEY_SHA256=6084d5d7bd8e288441e0e94fc6275570895da18e6751f70f057485dc2d1a811b
NODE_KEY_SHA256=b42e0321dabdc24e892115da705cf061167eac12a317f23d329862d0aa0a271d
RUNNER_VERSION=2.339.1
RUNNER_SHA256=54f810059f43463d2caf9d57fec2fc04fab8f57fd207c6d77be57ff7f07ba11f
BAZELISK_VERSION=1.31.0
BAZELISK_SHA256=37c6c243a5a0d2cb6a16a74012c108c47ae9eb5c0455251881e66e7f393a4ce1
UV_VERSION=0.13.17
UV_SHA256=aed32e5d7f83da8d91dc5cd266791282eb2c4d0393ae825d26786d1cf72ac55c
PNPM_VERSION=12.30.1
GOLANGCI_LINT_VERSION=2.16.0
GOLANGCI_LINT_SHA256=9bb2f6f4a1d527a30f4dbf185efcb6435e86578f3bef62eb0a476467ca15e758
ORG=synnaxlabs
REPO=$ORG/synnax
HOME_DIR=/home/runner
# Terraform fills in the next two values.
# shellcheck disable=SC2154
IDLE_MINUTES=${idle_minutes}
# shellcheck disable=SC2154
POOL=${pool}
export DEBIAN_FRONTEND=noninteractive
DOWNLOADS=$(mktemp -d)

# Downloads URL $1 to file $2, and fails unless its SHA-256 is $3.
fetch() {
    curl -fsSL -o "$2" "$1"
    echo "$3  $2" | sha256sum -c -
}

# Stops the instance once no job has run for the idle period. It goes first, so a
# failed bootstrap still stops. The first hour of bootstrap counts as busy.
cat > /usr/local/bin/agent-idle-stop << EOF
#!/bin/bash
stamp=/run/agent-last-busy
booting() {
    cloud-init status | grep -q running && [ "\$(cut -d. -f1 /proc/uptime)" -lt 3600 ]
}
if pgrep -f Runner.Worker > /dev/null || booting || [ ! -e \$stamp ]; then
    touch \$stamp
elif [ \$((\$(date +%s) - \$(stat -c %Y \$stamp))) -ge $((IDLE_MINUTES * 60)) ]; then
    shutdown -h now
fi
EOF
chmod +x /usr/local/bin/agent-idle-stop
cat > /etc/systemd/system/agent-idle-stop.service << EOF
[Service]
Type=oneshot
ExecStart=/usr/local/bin/agent-idle-stop
EOF
cat > /etc/systemd/system/agent-idle-stop.timer << EOF
[Timer]
OnBootSec=1min
OnUnitActiveSec=1min
[Install]
WantedBy=timers.target
EOF
systemctl daemon-reload
systemctl enable --now agent-idle-stop.timer

apt-get update
apt-get install -y build-essential git curl unzip jq docker.io python3 \
    autoconf automake libtool
fetch https://cli.github.com/packages/githubcli-archive-keyring.gpg \
    /usr/share/keyrings/githubcli-archive-keyring.gpg "$GH_KEY_SHA256"
echo "deb [signed-by=/usr/share/keyrings/githubcli-archive-keyring.gpg]" \
    "https://cli.github.com/packages stable main" > /etc/apt/sources.list.d/gh.list
fetch https://deb.nodesource.com/gpgkey/nodesource-repo.gpg.key \
    /usr/share/keyrings/nodesource.asc "$NODE_KEY_SHA256"
echo "deb [signed-by=/usr/share/keyrings/nodesource.asc]" \
    "https://deb.nodesource.com/node_$NODE_MAJOR.x nodistro main" \
    > /etc/apt/sources.list.d/nodesource.list
apt-get update
apt-get install -y gh nodejs

fetch "https://go.dev/dl/go$GO_VERSION.linux-amd64.tar.gz" "$DOWNLOADS/go.tgz" \
    "$GO_SHA256"
tar -C /usr/local -xzf "$DOWNLOADS/go.tgz"
BAZELISK_URL=https://github.com/bazelbuild/bazelisk/releases/download
fetch "$BAZELISK_URL/v$BAZELISK_VERSION/bazelisk-linux-amd64" "$DOWNLOADS/bazel" \
    "$BAZELISK_SHA256"
install -m 755 "$DOWNLOADS/bazel" /usr/local/bin/bazel
UV_URL=https://github.com/astral-sh/uv/releases/download/$UV_VERSION
fetch "$UV_URL/uv-x86_64-unknown-linux-gnu.tar.gz" "$DOWNLOADS/uv.tgz" "$UV_SHA256"
tar -C /usr/local/bin --strip-components=1 --no-same-owner -xzf "$DOWNLOADS/uv.tgz"

# The pre-commit hook formats Go and C++, so the formatters CI pins are installed.
LINT_URL=https://github.com/golangci/golangci-lint/releases/download
LINT=golangci-lint-$GOLANGCI_LINT_VERSION-linux-amd64
fetch "$LINT_URL/v$GOLANGCI_LINT_VERSION/$LINT.tar.gz" "$DOWNLOADS/lint.tgz" \
    "$GOLANGCI_LINT_SHA256"
tar -C /usr/local/bin --strip-components=1 --no-same-owner -xzf "$DOWNLOADS/lint.tgz" \
    "$LINT/golangci-lint"
RAW_URL=https://raw.githubusercontent.com/$REPO/main
curl -fsSL "$RAW_URL/scripts/install_clang_format.sh" \
    | env UV_TOOL_DIR=/opt/uv-tools UV_TOOL_BIN_DIR=/usr/local/bin bash
# The global agent CLIs sign the seat in, at the versions that infra/agent-cli pins.
# Each agent job installs those versions again for itself.
CLIS=$(curl -fsSL "$RAW_URL/infra/agent-cli/package.json" \
    | jq -r '.dependencies | to_entries[] | .key + "@" + .value')
# shellcheck disable=SC2086
npm install -g "pnpm@$PNPM_VERSION" $CLIS

# The agent builds, installs packages, and runs Docker, so the user is an admin of
# this single-purpose machine.
useradd --create-home --shell /bin/bash --groups docker runner
echo "runner ALL=(ALL) NOPASSWD:ALL" > /etc/sudoers.d/runner
# Of the 387 GB of an agent seat's disk, the system, the runners, and the Bazel
# repository cache and output bases take about 75 GB, and the Go build cache up to 80
# GB (host.sh). A Bazel disk cache of 40 GB leaves about 190 GB, or 38 GB for each of
# five jobs at once. A cold Core build takes about 25 GB. host.sh applies a new cap to
# every seat.
cat > "$HOME_DIR/.bazelrc" << EOF
common --disk_cache=$HOME_DIR/.cache/bazel-disk
common --repository_cache=$HOME_DIR/.cache/bazel-repo
common --experimental_disk_cache_gc_max_size=40G
EOF

# Each runner copies this install, then updates itself. `seat.sh register` adds them.
RUNNER_DIR=/opt/actions-runner
mkdir -p "$RUNNER_DIR"
RUNNER_URL=https://github.com/actions/runner/releases/download/v$RUNNER_VERSION
fetch "$RUNNER_URL/actions-runner-linux-x64-$RUNNER_VERSION.tar.gz" \
    "$DOWNLOADS/runner.tgz" "$RUNNER_SHA256"
tar -C "$RUNNER_DIR" -xzf "$DOWNLOADS/runner.tgz"
rm -rf "$DOWNLOADS"
"$RUNNER_DIR/bin/installdependencies.sh"
echo "PATH=/usr/local/go/bin:$HOME_DIR/go/bin:/usr/local/bin:/usr/bin:/bin" \
    > "$RUNNER_DIR/.env"
chown -R runner:runner "$HOME_DIR"

# Warms the Go build cache and the pnpm store before an agent seat's first job. Review
# seats build nothing. A failed warm only makes the first job slower, so it must not
# stop the idle timer from being installed.
if [ $POOL != review ] && ! timeout 30m sudo -H -u runner bash -euxc "
    cd $HOME_DIR
    git clone --depth 1 https://github.com/$REPO warm
    cd warm/core && /usr/local/go/bin/go build ./...
    cd .. && pnpm install --frozen-lockfile
"; then
    echo "Warming the caches failed" >&2
fi
rm -rf "$HOME_DIR/warm"
