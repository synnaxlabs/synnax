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
# stream can stay slow for the whole job. With a ref and a folder, the script also reads
# the diff of the folder against the merge base with the ref, because Git never retries
# the fetch of old blobs that a command starts. A failed fetch or read runs again, up to
# three attempts in total. Each request carries the token in GH_TOKEN, because GitHub can
# refuse one without a token with a 403.
# Usage: fetch_history.sh [ref folder]

set -euo pipefail

: "${GH_TOKEN:?}"

# Git asks a credential helper only after a 401, which a public repository never returns,
# so the token goes in a header. Other processes can read arguments, so the environment
# holds it.
basic=$(printf 'x-access-token:%s' "$GH_TOKEN" | base64 | tr -d '\n')
export GIT_CONFIG_COUNT=1
export GIT_CONFIG_KEY_0=http.https://github.com/.extraHeader
export GIT_CONFIG_VALUE_0="AUTHORIZATION: basic $basic"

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

read_diff() {
    timeout -k 10 120 git -C "$2" diff --relative "$(git merge-base "$1" HEAD)" \
        > /dev/null
}

retry() {
    local name=$1 attempts=3 attempt=1 delay
    shift
    until "$@"; do
        if [ "$attempt" -eq "$attempts" ]; then
            echo "::error::$name failed $attempts times"
            exit 1
        fi
        delay=$((attempt * 15))
        echo "::warning::$name failed, retrying in ${delay}s"
        sleep "$delay"
        attempt=$((attempt + 1))
    done
}

retry "git fetch of the history" fetch
if [ "$#" -gt 0 ]; then
    retry "git diff of $2 against $1" read_diff "$1" "$2"
fi
