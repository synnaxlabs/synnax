#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Removes the oldest Go build cache entries until the disk has floor_gb free. It keeps
# the entries used in the last keep_minutes, 0 by default: a go command of another job
# on the same machine can still read them. With "live" it keeps the entries that a
# running go command can have used. It warns and removes nothing when the entries it may
# remove cannot restore the floor, since removing them would only make the next build
# cold.
#
# Usage: go-cache-floor.sh <floor_gb> [keep_minutes|live]

set -euo pipefail

floor_gb=$1
keep_minutes=${2:-0}
cache=${XDG_CACHE_HOME:-${HOME:-/nonexistent}/.cache}/go-build
[ -d "$cache" ] || exit 0

free_mb() {
    df -Pm "$cache" | awk 'NR == 2 {print $4}'
}

# Go refreshes the time of an entry it uses at most once an hour, so a command can read
# an entry marked up to an hour before the command started.
if [ "$keep_minutes" = live ]; then
    keep_minutes=$(ps -eo etimes=,comm= | awk '
        $2 ~ /^(go|gopls|golangci-lint|custom-gcl)$/ && $1 > oldest {oldest = $1}
        END {print int(oldest / 60) + 61}')
fi

before=$(free_mb) && [[ $before =~ ^[0-9]+$ ]] || exit 1
need=$(((floor_gb * 1024 - before) * 1024 * 1024))
((need > 0)) || exit 0
# Go marks a used entry by its modification time.
age=()
((keep_minutes == 0)) || age=(-mmin "+$keep_minutes")
entries=$(find "$cache" -ignore_readdir_race -type f "${age[@]}" \
    -printf '%T@ %s %p\n' | sort -n)
total=$(awk '{sum += $2} END {print sum + 0}' <<< "$entries")
if ((total < need)); then
    echo "::warning::The Go build cache cannot restore the floor: $before MB free"
    exit 0
fi
# A go command that starts during the trim refreshes the entries it uses, so find checks
# the age again. It fails on an entry that another trim removed first.
awk -v need="$need" 'sum < need {print $3; sum += $2}' <<< "$entries" \
    | xargs -r -d '\n' bash -c 'find "${@:2}" -maxdepth 0 $1 -delete' _ "${age[*]}" \
    || true
echo "Trimmed the Go build cache: $before MB free, now $(free_mb) MB"
