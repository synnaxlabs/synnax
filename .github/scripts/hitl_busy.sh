#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Prints busy=true when a run of Test - HITL waits or runs, else busy=false. Fails when it
# cannot tell.
# Usage: hitl_busy.sh, with GH_TOKEN and GH_REPO set.

set -euo pipefail

runs="repos/$GH_REPO/actions/workflows/test.hitl.yaml/runs"
for status in in_progress queued waiting pending requested; do
    count=$(gh api "$runs?status=$status&per_page=1" --jq .total_count)
    if [ "$count" != 0 ]; then
        echo busy=true
        exit 0
    fi
done
echo busy=false
