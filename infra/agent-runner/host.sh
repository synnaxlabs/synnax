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

# Under the bug hunt, the jobs of one day use about 170 GiB of the Go build cache, and
# Go deletes only entries unused for 5 days, so the cache fills the disk. This keeps
# the entries used last under a cap, and under a lower cap when less than a fifth of
# the disk is free. Go refreshes the time of an entry it uses at most once an hour, and
# a go command can use an entry until it ends, so entries used since an hour before the
# oldest running go command started stay. A go command that starts during the trim
# refreshes the entries it uses, so the last find checks the time again. It fails on an
# entry that another trim removed first.
go_cache=/home/runner/.cache/go-build
if [ -d "$go_cache" ]; then
    cap_gib=80
    if [ "$(df --output=pcent / | tail -n 1 | tr -dc 0-9)" -gt 80 ]; then
        cap_gib=40
    fi
    keep=$(ps -eo etimes=,comm= | awk '
        $2 ~ /^(go|gopls|golangci-lint|custom-gcl)$/ && $1 > oldest { oldest = $1 }
        END { print oldest + 3660 }')
    old=$(($(date +%s) - keep))
    find "$go_cache" -ignore_readdir_race -type f -printf '%T@ %s %p\n' \
        | sort -rn | awk \
        -v cap=$((cap_gib * 1024 * 1024 * 1024)) -v old="$old" \
        '{ total += $2 } total > cap && $1 < old { print $3 }' \
        | xargs -r sh -c '
            old=$1
            shift
            find "$@" -maxdepth 0 ! -newermt "@$old" -delete' _ "$old" \
        || true
fi

# provision.sh writes the Bazel disk cache cap only on a new seat, so this sets it on
# every seat. Bazel trims the cache to the cap when a server is idle.
bazelrc=/home/runner/.bazelrc
if [ -f "$bazelrc" ]; then
    sed -i 's/^\(common --experimental_disk_cache_gc_max_size=\).*/\140G/' "$bazelrc"
fi

# A go test that a cancel or a time limit kills leaves its scratch in /tmp, up to
# 26 GB, and a busy seat does not boot to clear it. No go command outlives the longest
# agent job, so scratch unchanged for 5 hours is deleted.
find /tmp -ignore_readdir_race -mindepth 1 -maxdepth 2 -type d -name 'go-build*' \
    -mmin +300 -prune -exec rm -rf {} +

# Bazel keeps an output base, about 4 GiB, for each workspace path it builds in, and
# never deletes one. A worktree an agent made and removed leaves its base behind. A
# base whose workspace is gone and that no server used for a day is deleted.
bazel_root=/home/runner/.cache/bazel/_bazel_runner
for base in "$bazel_root"/*; do
    marker=$base/DO_NOT_BUILD_HERE
    if [ ! -f "$marker" ] || [ -d "$(cat "$marker")" ]; then
        continue
    fi
    if [ -z "$(find "$base" -maxdepth 2 -mmin -1440 -print -quit)" ]; then
        rm -rf "$base"
    fi
done

# A runner keeps the logs of each job, about 400 KiB, and never deletes them.
if [ -d /home/runner/runners ]; then
    find /home/runner/runners -ignore_readdir_race -path '*/_work' -prune \
        -o -path '*/_diag/*' -type f -mtime +7 \
        \( -name 'Worker_*.log' -o -path '*/_diag/pages/*' \) -exec rm -f {} +
fi
