#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Turns a depth 1 checkout into a partial clone with every branch, tag, and commit but no
# old blobs. Git fetches an old blob when a command reads it. A checkout with a blob
# filter instead fetches all blobs of the tree in one request that git never retries,
# and GitHub drops that stream at times. A fetch normally takes 15 seconds. One that
# moves under 1 KB/s for 60 s stops, and so does one that takes 2 minutes, because a
# stream can stay slow for the whole job. A failed fetch runs again, up to three
# attempts in total.
# Usage: fetch_history.sh

set -euo pipefail

fetch() {
    # A fetch that stops after its transfer leaves a complete repository, and Git refuses
    # to unshallow one.
    if [ "$(git rev-parse --is-shallow-repository)" = true ]; then
        set -- --unshallow
    fi
    timeout -k 10 120 git -c http.lowSpeedLimit=1000 -c http.lowSpeedTime=60 fetch \
        --quiet --no-tags --no-recurse-submodules --filter=blob:none "$@" origin \
        '+refs/heads/*:refs/remotes/origin/*' '+refs/tags/*:refs/tags/*'
}

attempts=3
attempt=1
until fetch; do
    if [ "$attempt" -eq "$attempts" ]; then
        echo "::error::git fetch of the history failed $attempts times"
        exit 1
    fi
    delay=$((attempt * 15))
    echo "::warning::git fetch of the history failed, retrying in ${delay}s"
    sleep "$delay"
    attempt=$((attempt + 1))
done
