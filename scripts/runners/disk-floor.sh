#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Restores a floor of free space on an Ubuntu runner while no job runs. A job that fills
# the disk kills its own Worker, which then skips the runner's cleanup of the job's temp
# folder. The Worker of the next job then fails on its first log line, before any step
# of that job can clean. runner-disk-floor.service runs this every few seconds.
#
# Usage: disk-floor.sh <floor_gb> <home>

set -euo pipefail

floor_kb=$(($1 * 1024 * 1024))
home=$2
runner=$home/actions-runner

free_kb() {
    df -Pk "$home" | awk 'NR == 2 {print $4}'
}

# A Worker runs only during a job, which can use what this deletes.
worker_running() {
    pgrep -f "$runner/bin[^ ]*/Runner.Worker" > /dev/null
}

before=$(free_kb)
((before < floor_kb)) || exit 0
# A Worker that starts after this point writes files newer than the marker.
marker=$(mktemp)
trap 'rm -f "$marker"' EXIT
worker_running && exit 0
if [[ -d $runner/_work/_temp ]]; then
    find "$runner/_work/_temp" -mindepth 1 -maxdepth 1 ! -newer "$marker" \
        -exec rm -rf {} + 2> /dev/null || true
fi
if (($(free_kb) < floor_kb)) && ! worker_running; then
    rm -rf "$home/.cache/go-build" "$home/.cache/golangci-lint"
fi
echo "free space $((before / 1048576)) GB -> $(($(free_kb) / 1048576)) GB"
