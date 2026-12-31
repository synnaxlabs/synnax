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
tmp=${TMPDIR:-/tmp}
# On the same disk as everything it takes, so a move is one fast rename.
trash=$home/.disk-floor-trash

free_kb() {
    df -Pk "$home" | awk 'NR == 2 {print $4}'
}

# A Worker runs only during a job, which can use what this deletes. pgrep exits with 1
# when it finds none, and with more when it cannot look, so a job can still run.
worker_running() {
    local code=0
    pgrep -f "$runner/bin[^ ]*/Runner.Worker" > /dev/null || code=$?
    if ((code > 1)); then
        echo "pgrep failed with exit code $code, so nothing more is removed"
    fi
    ((code != 1))
}

before=$(free_kb)
((before < floor_kb)) || exit 0
# A Worker that starts after this point writes files newer than the marker.
marker=$(mktemp)
trap 'rm -f "$marker"' EXIT
worker_running && exit 0
mkdir -p "$trash"
rm -rf "${trash:?}"/*
# Each entry moves out by rename before the slow delete, so a Worker that starts during
# the delete cannot lose a file it just made under the same name.
taken=0
take() {
    taken=$((taken + 1))
    mv "$1" "$trash/$taken" 2> /dev/null || true
}
while IFS= read -r -d '' entry; do
    take "$entry"
done < <(
    {
        [[ -d $runner/_work/_temp ]] && find "$runner/_work/_temp" -mindepth 1 \
            -maxdepth 1 ! -newer "$marker" -print0
        # The scratch of a go test killed before GOTMPDIR moved it to the temp folder.
        find "$tmp" -mindepth 1 -maxdepth 1 -name 'go-build*' ! -newer "$marker" \
            -print0
    } 2> /dev/null
)
rm -rf "${trash:?}"/*
if (($(free_kb) < floor_kb)) && ! worker_running; then
    for cache in "$home/.cache/go-build" "$home/.cache/golangci-lint"; do
        [[ -e $cache ]] && take "$cache"
    done
    rm -rf "${trash:?}"/*
fi
after=$(free_kb)
((after > before)) || exit 0
echo "free space $((before / 1048576)) GB -> $((after / 1048576)) GB"
