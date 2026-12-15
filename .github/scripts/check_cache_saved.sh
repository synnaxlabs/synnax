#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Fails when main has no cache under the key, so a failed save does not leave main with
# no cache of its kind. The cache list can lag a save by some seconds, so it looks
# CACHE_CHECK_TRIES times with CACHE_CHECK_WAIT seconds between. When the store of the
# repository is full, GitHub can evict the cache at once, so it then only warns.
# Usage: check_cache_saved.sh <key>
# Environment: GH_TOKEN and GH_REPO.

set -euo pipefail

KEY=${1:?usage: check_cache_saved.sh <key>}
TRIES=${CACHE_CHECK_TRIES:-5}
WAIT=${CACHE_CHECK_WAIT:-6}
# The percent of the store limit from which GitHub can evict the newest cache.
FULL_PERCENT=95

api=(bash "$(dirname "$0")/gh_api.sh")
repo="repos/${GH_REPO:?}/actions"

for ((try = 1; try <= TRIES; try++)); do
    found=$("${api[@]}" "$repo/caches?ref=refs/heads/main&key=$KEY" \
        --jq "[.actions_caches[] | select(.key == \"$KEY\")] | length")
    if ((found > 0)); then
        exit 0
    fi
    if ((try < TRIES)); then
        echo "No cache under $KEY yet, try $try of $TRIES. Next try in ${WAIT}s."
        sleep "$WAIT"
    fi
done

used=$("${api[@]}" "$repo/cache/usage" --jq .active_caches_size_in_bytes)
limit_gb=$("${api[@]}" "$repo/cache/storage-limit" --jq .max_cache_size_gb)
limit=$((limit_gb * 1000000000))
used_gb=$((used / 1000000000))
if ((used * 100 >= limit * FULL_PERCENT)); then
    echo "::warning::No cache under $KEY. The cache store holds ${used_gb} of" \
        "${limit_gb} GB, so GitHub can have evicted it. Make the store smaller."
    exit 0
fi
echo "::error::No cache saved under $KEY, so main has none of its kind."
exit 1
