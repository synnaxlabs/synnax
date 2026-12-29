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
# `control.sh start` then starts the runners.
#
# Each runner is a systemd service that takes one job, then exits. Before each start,
# root gives it a fresh slot folder, an empty home, and a one-time registration from
# GitHub. The slot mounts the runner install read-only. Each runner runs as its own user
# with no sudo. So nothing a job leaves, a file or a process, reaches another job.

set -euxo pipefail

# A SHA-256 comes from the vendor's release page or checksum file. Change it with its
# version. The two keys sign the APT repositories of GitHub CLI and NodeSource: when a
# vendor replaces its key, compare the fingerprint in its docs, then change the hash.
NODE_MAJOR=26
GH_KEY_SHA256=6084d5d7bd8e288441e0e94fc6275570895da18e6751f70f057485dc2d1a811b
NODE_KEY_SHA256=b42e0321dabdc24e892115da705cf061167eac12a317f23d329862d0aa0a271d
UV_VERSION=0.13.17
UV_SHA256=aed32e5d7f83da8d91dc5cd266791282eb2c4d0393ae825d26786d1cf72ac55c
# AWS publishes no hash. Check the .sig file of the archive against the key in the AWS
# CLI install guide, then hash the archive.
AWS_CLI_VERSION=2.44.10
AWS_CLI_SHA256=63c906355a263ac275dad2bc812e2c22652822575b72ee521c3771a6b7c15765
PNPM_VERSION=12.30.1
export DEBIAN_FRONTEND=noninteractive
DOWNLOADS=$(mktemp -d)

# Downloads URL $1 to file $2, and fails unless its SHA-256 is $3.
fetch() {
    curl -fsSL -o "$2" "$1"
    echo "$3  $2" | sha256sum -c -
}

apt-get update
apt-get install -y git curl unzip jq python3 openssl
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
npm install -g "pnpm@$PNPM_VERSION"
UV_URL=https://github.com/astral-sh/uv/releases/download/$UV_VERSION
fetch "$UV_URL/uv-x86_64-unknown-linux-gnu.tar.gz" "$DOWNLOADS/uv.tgz" "$UV_SHA256"
tar -C /usr/local/bin --strip-components=1 --no-same-owner -xzf "$DOWNLOADS/uv.tgz"
# Root reads the App secret with the AWS CLI, and Check - Runners reads the seats.
fetch "https://awscli.amazonaws.com/awscli-exe-linux-x86_64-$AWS_CLI_VERSION.zip" \
    "$DOWNLOADS/awscli.zip" "$AWS_CLI_SHA256"
unzip -q "$DOWNLOADS/awscli.zip" -d "$DOWNLOADS"
"$DOWNLOADS/aws/install"
rm -rf "$DOWNLOADS"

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

# Only root, which runs the SSM agent and reads the App secret, may reach the metadata
# service. A job then cannot get the instance role's credentials.
cat > /usr/local/bin/control-imds.sh << 'EOF'
#!/bin/sh
set -- OUTPUT -d 169.254.169.254 -m owner ! --uid-owner 0 -j REJECT
iptables -C "$@" 2> /dev/null || iptables -I "$@"
EOF
cat > /etc/systemd/system/control-imds.service << 'EOF'
[Unit]
Description=Block the metadata service for all users except root
[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/usr/local/bin/control-imds.sh
[Install]
WantedBy=multi-user.target
EOF

# Keeps the root-owned runner install at the latest release. Each release gets its own
# folder, and /opt/actions-runner links to the newest. A slot mounts bin and externals
# through the link when it starts, so an idle slot keeps the release it started with:
# the update deletes a release only when no slot mounts it.
cat > /usr/local/bin/control-update.sh << 'EOF'
#!/bin/bash
set -euo pipefail
install=/opt/actions-runner
release=$(curl -fsS https://api.github.com/repos/actions/runner/releases/latest)
latest=$(jq -r .tag_name <<< "$release")
latest=${latest#v}
if [ "$(cat "$install/.control-version" 2> /dev/null)" = "$latest" ]; then
    exit 0
fi
file=actions-runner-linux-x64-$latest.tar.gz
# GitHub refuses an old runner, so no version is pinned. The API gives the hash.
digest=$(jq -er --arg file "$file" \
    '.assets[] | select(.name == $file) | .digest' <<< "$release")
archive=$(mktemp)
trap 'rm -f "$archive"' EXIT
curl -fsSL -o "$archive" \
    "https://github.com/actions/runner/releases/download/v$latest/$file"
echo "${digest#sha256:}  $archive" | sha256sum -c -
new=$(mktemp -d /opt/actions-runner.XXXXXX)
target=$install-$latest
# The slots mount these files, so root must own them, not the uid in the archive.
tar -C "$new" --no-same-owner -xzf "$archive"
"$new/bin/installdependencies.sh" > /dev/null
echo "$latest" > "$new/.control-version"
chmod 755 "$new"
mkdir -p /var/lib/control-runner
exec 9> /var/lib/control-runner/install.lock
flock 9
# A host from before the release folders has a plain folder here.
if [ -d "$install" ] && [ ! -L "$install" ]; then
    old=$install-$(cat "$install/.control-version" 2> /dev/null || echo old)
    rm -rf "$old"
    mv "$install" "$old"
    ln -s "$old" "$install"
fi
previous=$(readlink -f "$install" 2> /dev/null || true)
rm -rf "$target"
mv "$new" "$target"
ln -sfn "$target" "$install.new"
mv -T "$install.new" "$install"
for d in "$install"-*; do
    case $d in "$target" | "$previous") continue ;; esac
    # A started slot mounts its release until it exits, however many updates pass.
    if grep -qsF " $d/" /proc/[0-9]*/mountinfo; then continue; fi
    rm -rf "$d"
done
EOF
cat > /etc/systemd/system/control-update.service << 'EOF'
[Unit]
Description=Update the GitHub runner install
[Service]
Type=oneshot
ExecStart=/usr/local/bin/control-update.sh
EOF
cat > /etc/systemd/system/control-update.timer << 'EOF'
[Timer]
OnCalendar=daily
RandomizedDelaySec=1h
Persistent=true
[Install]
WantedBy=timers.target
EOF

# Gives runner slot $1 a fresh slot folder, an empty home, and a one-time registration
# in the control-runners group. systemd runs it as root before each start. The GitHub
# App in the synnax-control-runner/github-app secret mints the registration.
cat > /usr/local/bin/control-prepare.sh << 'EOF'
#!/bin/bash
set -euo pipefail
slot=$1
case $slot in "" | *[!0-9]*) echo "bad slot $slot" >&2; exit 1 ;; esac
user=control-$slot
dir=/opt/control-runners/$user
state=/var/lib/control-runner
org=synnaxlabs
api=https://api.github.com
mkdir -p "$state"
chmod 700 "$state"

# systemd restarts a failed slot after 5 s, so each failure in a row doubles the wait
# before the next try, to 5 minutes. Success resets it.
fails=$state/$slot.fails
n=$(cat "$fails" 2> /dev/null || echo 0)
if [ "$n" -gt 0 ]; then sleep $((n >= 6 ? 300 : 5 << n)); fi
echo $((n + 1)) > "$fails"

b64() { openssl base64 -A | tr '+/' '-_' | tr -d '='; }

# Prints an installation token, cached until 10 minutes before it expires.
token() {
    local cache=$state/token secret app installation key now jwt resp
    if [ -f "$cache" ] && [ $(($(date +%s) + 600)) -lt "$(sed -n 1p "$cache")" ]; then
        sed -n 2p "$cache"
        return
    fi
    secret=$(aws secretsmanager get-secret-value --region us-east-1 \
        --secret-id synnax-control-runner/github-app --query SecretString \
        --output text)
    app=$(jq -r .app_id <<< "$secret")
    installation=$(jq -r .installation_id <<< "$secret")
    key=$(mktemp)
    jq -r .private_key <<< "$secret" > "$key"
    now=$(date +%s)
    jwt=$(printf '{"alg":"RS256","typ":"JWT"}' | b64).$(printf \
        '{"iat":%d,"exp":%d,"iss":"%s"}' $((now - 60)) $((now + 540)) "$app" | b64)
    jwt=$jwt.$(printf '%s' "$jwt" | openssl dgst -sha256 -sign "$key" -binary | b64)
    rm -f "$key"
    resp=$(curl -fsS -X POST -H "Authorization: Bearer $jwt" \
        -H "Accept: application/vnd.github+json" \
        "$api/app/installations/$installation/access_tokens")
    printf '%s\n%s\n' "$(date -d "$(jq -r .expires_at <<< "$resp")" +%s)" \
        "$(jq -r .token <<< "$resp")" > "$cache.new"
    mv "$cache.new" "$cache"
    jq -r .token <<< "$resp"
}

tok=$(
    exec 9> "$state/token.lock"
    flock 9
    token
)
github() {
    curl -fsS -H "Authorization: Bearer $tok" \
        -H "Accept: application/vnd.github+json" "$@"
}

# The group can be made again with a new ID, so the slot looks it up each time.
group=$(github "$api/orgs/$org/actions/runner-groups?per_page=100" \
    | jq -er '.runner_groups[] | select(.name == "control-runners") | .id')
# GitHub removes a runner after its one job. One that never took a job stays
# registered, so the slot deletes its last runner first. A 404 means it is gone.
if [ -s "$state/$slot.id" ]; then
    code=$(github -o /dev/null -w '%{http_code}' -X DELETE \
        "$api/orgs/$org/actions/runners/$(cat "$state/$slot.id")" || true)
    case $code in 204 | 404) ;; *) echo "deleting the last runner: $code" >&2 ;; esac
fi
resp=$(jq -n --arg name "$user-$(date +%s)" --argjson group "$group" \
    '{name: $name, runner_group_id: $group, labels: ["self-hosted", "control"],
      work_folder: "_work"}' \
    | github -X POST "$api/orgs/$org/actions/runners/generate-jitconfig" --data @-)
jq -r .runner.id <<< "$resp" > "$state/$slot.id"

id -u "$user" > /dev/null 2>&1 \
    || useradd --no-create-home --home-dir "/home/$user" --shell /bin/bash "$user"
# systemd mounts both folders into the namespace of the service, so a folder can be
# emptied but not removed.
mkdir -p "$dir" "/home/$user"
# The service mounts bin and externals (680 MB in 9,000 files) read-only from the
# root-owned install, so a slot, which rebuilds after each job, does not copy them.
for d in bin externals; do
    mountpoint -q "$dir/$d" || rm -rf "${dir:?}/$d"
done
find "$dir" -mindepth 1 -maxdepth 1 ! -name bin ! -name externals -exec rm -rf {} +
find "/home/${user:?}" -mindepth 1 -delete
install -d -o "$user" -g "$user" -m 700 "/home/$user"
mkdir -p "$dir/bin" "$dir/externals"
(
    flock 9
    find /opt/actions-runner/ -mindepth 1 -maxdepth 1 ! -name bin ! -name externals \
        -exec cp -a -t "$dir/" {} +
) 9> "$state/install.lock"
echo PATH=/usr/local/bin:/usr/bin:/bin > "$dir/.env"
chown "$user:$user" "$dir"
find "$dir" -mindepth 1 -maxdepth 1 ! -name bin ! -name externals \
    -exec chown -R "$user:$user" {} +
chmod 700 "$dir"
install -o "$user" -g "$user" -m 600 /dev/null "$dir/.jitconfig"
jq -r .encoded_jit_config <<< "$resp" > "$dir/.jitconfig"
rm -f "$fails"
EOF

# Runs the runner with its one-time registration, which it reads from a file and
# deletes.
cat > /usr/local/bin/control-run.sh << 'EOF'
#!/bin/bash
set -euo pipefail
config=$(cat .jitconfig)
rm -f .jitconfig
exec ./run.sh --jitconfig "$config"
EOF
chmod 755 /usr/local/bin/control-*.sh

# One service per runner slot. A stop kills every process of the job, and each start
# gets a new /tmp. Other users' processes are hidden, so no job reads another's
# command line. The rest of the disk is read-only to the runner.
cat > /etc/systemd/system/control-runner@.service << 'EOF'
[Unit]
Description=GitHub runner %i
After=network-online.target control-imds.service
Wants=network-online.target
Requires=control-imds.service
StartLimitIntervalSec=0
[Service]
# The prepare step waits up to 5 minutes after failures in a row.
TimeoutStartSec=10min
User=control-%i
WorkingDirectory=/opt/control-runners/control-%i
ExecStartPre=+/usr/local/bin/control-prepare.sh %i
ExecStart=/usr/local/bin/control-run.sh
KillMode=control-group
TimeoutStopSec=5min
Restart=always
RestartSec=5
PrivateTmp=yes
ProtectProc=invisible
NoNewPrivileges=yes
ProtectSystem=strict
ReadWritePaths=/opt/control-runners/control-%i /home/control-%i
BindReadOnlyPaths=/opt/actions-runner/bin:/opt/control-runners/control-%i/bin
BindReadOnlyPaths=/opt/actions-runner/externals:/opt/control-runners/control-%i/externals
UMask=0077
[Install]
WantedBy=multi-user.target
EOF
systemctl daemon-reload
systemctl enable --now control-imds.service
/usr/local/bin/control-update.sh
systemctl enable --now control-update.timer
mkdir -p /opt/control-runners
