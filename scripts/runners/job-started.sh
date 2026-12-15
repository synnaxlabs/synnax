#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# The job-started hook of the GitHub runner on an Ubuntu instance. It gives the job its
# own Docker config and Go build scratch in the runner temp folder, which the runner
# empties at the start and end of each job. A registry login then ends with its job, and
# no later job sends its expired token. The scratch of a go test that a cancel or a full
# disk kills holds every test binary of the module, up to 26 GB, and stays in /tmp until
# the next boot.
#
# A cold Core build takes about 25 GB of scratch and new cache entries, and not every
# job cleans before it builds. The hook removes the oldest Go build cache entries until
# the disk has JOB_FREE_FLOOR_GB free, 30 GB by default.

set -euo pipefail

: "${RUNNER_TEMP:?}" "${GITHUB_ENV:?}"
mkdir -p "$RUNNER_TEMP/gotmp"
{
    echo "DOCKER_CONFIG=$RUNNER_TEMP/docker"
    echo "GOTMPDIR=$RUNNER_TEMP/gotmp"
} >> "$GITHUB_ENV"

free_mb() {
    df -Pm "$1" | awk 'NR == 2 {print $4}'
}

trim_go_cache() {
    local cache=${XDG_CACHE_HOME:-${HOME:-/nonexistent}/.cache}/go-build
    [ -d "$cache" ] || return 0
    local before need entries total
    before=$(free_mb "$cache") && [[ $before =~ ^[0-9]+$ ]] || return 1
    need=$(((${JOB_FREE_FLOOR_GB:-30} * 1024 - before) * 1024 * 1024))
    ((need > 0)) || return 0
    # Go marks a used entry by its modification time.
    entries=$(find "$cache" -type f -printf '%T@ %s %p\n' | sort -n) || return 1
    total=$(awk '{sum += $2} END {print sum + 0}' <<< "$entries")
    # Removing the whole cache would only make each job a cold build.
    if ((total < need)); then
        echo "::warning::The Go build cache cannot restore the floor: $before MB free"
        return 0
    fi
    awk -v need="$need" 'sum < need {print $3; sum += $2}' <<< "$entries" \
        | xargs -r -d '\n' rm -f -- || return 1
    echo "Trimmed the Go build cache: $before MB free, now $(free_mb "$cache") MB"
}

# A failed trim leaves the job to its own cleanup.
trim_go_cache || echo "::warning::The Go build cache trim failed"
