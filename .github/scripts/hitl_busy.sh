#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Prints busy=true when a run of Test - HITL waits or runs, else busy=false. For a busy
# station it also prints since=<time>, the start of the oldest such run. Fails when it
# cannot tell.
# Usage: hitl_busy.sh, with GH_TOKEN and GH_REPO set.

set -euo pipefail

runs="repos/$GH_REPO/actions/workflows/test.hitl.yaml/runs"
starts=""
for status in in_progress queued waiting pending requested; do
    found=$(gh api "$runs?status=$status&per_page=100" \
        --jq '.workflow_runs[].run_started_at')
    starts+="$found"$'\n'
done
since=$(sed '/^$/d' <<< "$starts" | sort | head -n 1)
if [ -z "$since" ]; then
    echo busy=false
else
    printf 'busy=true\nsince=%s\n' "$since"
fi
