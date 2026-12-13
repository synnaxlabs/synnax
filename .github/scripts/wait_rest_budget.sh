#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Waits until the REST budget of GH_TOKEN has requests left, so the caller can try a
# failed request one more time. Exits 0 when the caller should try again, and 1 when
# the budget resets after more than max-wait-seconds. A failed read of the budget exits
# 0 at once, so the second try still runs. The rate limit endpoint does not spend the
# budget. The caller's gh_cmd overrides the gh executable.
# Usage: wait_rest_budget.sh <max-wait-seconds>

set -uo pipefail

if [ "$#" -ne 1 ]; then
    echo "usage: wait_rest_budget.sh <max-wait-seconds>" >&2
    exit 2
fi
max_wait=$1
gh_cmd=${gh_cmd:-gh}

core=$("$gh_cmd" api rate_limit --jq '.resources.core | "\(.remaining) \(.reset)"')
read -r remaining reset <<< "$core"
if ! [[ ${remaining:-} =~ ^[0-9]+$ && ${reset:-} =~ ^[0-9]+$ ]]; then
    echo "::warning::Could not read the REST budget. Trying again now."
    exit 0
fi
if [ "$remaining" -gt 0 ]; then
    echo "::warning::The REST budget has requests left. Trying again now."
    exit 0
fi
wait=$((reset - $(date +%s) + 10))
if [ "$wait" -lt 1 ]; then
    wait=1
fi
if [ "$wait" -gt "$max_wait" ]; then
    echo "::error::The REST budget resets in ${wait} s, past the ${max_wait} s limit."
    exit 1
fi
echo "::warning::The REST budget is spent. Trying again in ${wait} s."
sleep "$wait"
