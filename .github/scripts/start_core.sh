#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Starts the newest Linux Core that main built, in memory and insecure, on the given
# CPUs, so that a benchmark on the other CPUs does not share them with the Core. The
# Core comes from the core-cross artifact of the newest Go warm run on main that still
# has one. Prints the PID of the Core once it accepts connections on the port, and
# fails if it does not within 60 seconds. Needs GH_TOKEN with actions: read. Passes
# SYNNAX_LICENSE_KEY on to the Core when set.
# Usage: start_core.sh <cpus> <port> <log>

set -euo pipefail

if [ "$#" -ne 3 ]; then
    echo "usage: start_core.sh <cpus> <port> <log>" >&2
    exit 2
fi
cpus=$1
port=$2
log=$3
repo=${GITHUB_REPOSITORY:-synnaxlabs/synnax}
scripts=$(dirname "$0")
dir=${RUNNER_TEMP:-$(mktemp -d)}/core

runs=$(gh run list -R "$repo" -w warm.go.yaml -b main -e push -L 10 \
    --json databaseId --jq '.[].databaseId')
artifact=
for run in $runs; do
    artifact=$(gh api "repos/$repo/actions/runs/$run/artifacts" --jq \
        '[.artifacts[] | select(.expired | not)
          | select(.name | test("^core-cross-[0-9]+-linux$"))][0].name // empty')
    if [ -n "$artifact" ]; then break; fi
done
if [ -z "$artifact" ]; then
    echo "No run of main in the last 10 has a Linux Core artifact" >&2
    exit 1
fi
echo "Core: $artifact from run $run" >&2
"$scripts/download_run_artifacts.sh" "$run" "$artifact" "$dir" >&2
chmod +x "$dir/$artifact/synnax"

taskset -c "$cpus" "$dir/$artifact/synnax" start -mi -l "localhost:$port" \
    --no-driver > "$log" 2>&1 &
pid=$!
for _ in $(seq 60); do
    if (exec 3<> "/dev/tcp/localhost/$port") 2> /dev/null; then
        echo "$pid"
        exit 0
    fi
    if ! kill -0 "$pid" 2> /dev/null; then break; fi
    sleep 1
done
echo "The Core did not accept connections on port $port. Its log:" >&2
cat "$log" >&2
exit 1
