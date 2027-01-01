#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Puts a Linux Driver at core/pkg/driver/assets/driver for the preview Core to embed,
# from an integration run, so the preview never builds one. It takes the run whose
# Driver sources match GITHUB_HEAD_SHA, else the newest merge queue run. It takes only a
# Driver whose .proto files match the checkout, which the Core is built from: the Core
# refuses a message with a field it does not know, which stops the Driver and then the
# Core. It writes to GITHUB_OUTPUT found=true or found=false, and a note that says which
# run it took. When no run fits, it puts no Driver and exits 0, so the preview deploys
# without devices.

set -euo pipefail

: "${GITHUB_HEAD_SHA:?}" "${GITHUB_REPOSITORY:?}"

ARTIFACT=synnax-driver-linux
MAX_PAGES=10
# The most merge queue runs compared. Each can cost a fetch of its commit.
MAX_RUNS=200
out=$(mktemp)
trap 'rm -f "$out"' EXIT

# True when the .proto files of commit $1 are those of the checkout.
same_protocol() {
    git cat-file -e "$1^{commit}" 2> /dev/null \
        || git fetch --quiet --no-tags --depth=1 origin "$1" 2> /dev/null \
        || return 1
    git diff --quiet "$1" HEAD -- '*.proto'
}

# Prints the first run of the "<run> <commit>" lines on stdin with the same protocol.
first_same_protocol() {
    local id sha
    while read -r id sha; do
        if same_protocol "$sha" < /dev/null; then
            echo "$id"
            return
        fi
    done
}

GITHUB_OUTPUT=$out "$(dirname "$0")/check_artifact_cache.sh" linux
# A full reuse names its run in REF_RUN_ID and leaves the per-product maps out.
if grep -qx "SKIP_BUILD=true" "$out"; then
    run=$(sed -n 's/^REF_RUN_ID=//p' "$out")
else
    run=$(sed -n 's/^DRIVER_REF_RUN_ID=//p' "$out" | jq -r '.linux // empty')
fi

# CI builds a Driver only for a merge group or a dispatch, never for a pull_request
# event, so the head of a run is the commit it built.
if [[ -n $run ]]; then
    sha=$("$(dirname "$0")/gh_api.sh" "repos/$GITHUB_REPOSITORY/actions/runs/$run" \
        --jq .head_sha || true)
    if [[ -z $sha ]] || ! same_protocol "$sha"; then
        echo "the Driver of run $run does not fit this Core" >&2
        run=
    fi
fi

if [[ -n $run ]]; then
    note="The Driver comes from integration run $run, built from the Driver sources"
    note+=" of this pull request."
else
    left=$MAX_RUNS
    # Pull request runs can fill the newest pages, so it reads on until a match.
    for ((page = 1; page <= MAX_PAGES && left > 0; page++)); do
        query="name=$ARTIFACT&per_page=100&page=$page"
        rows=$("$(dirname "$0")/gh_api.sh" \
            "repos/$GITHUB_REPOSITORY/actions/artifacts?$query" --jq '.artifacts[]
                | "\(.expired) \(.workflow_run.head_branch) \(.workflow_run.id) "
                    + .workflow_run.head_sha' \
            || true)
        if [[ -z $rows ]]; then break; fi
        queue=$(awk -v n="$left" '$1 == "false" && $2 ~ /^gh-readonly-queue\/main\// {
            if (++i <= n) print $3, $4 }' <<< "$rows")
        if [[ -z $queue ]]; then continue; fi
        run=$(first_same_protocol <<< "$queue")
        if [[ -n $run ]]; then break; fi
        left=$((left - $(wc -l <<< "$queue")))
    done
    if [[ -z $run ]]; then
        echo "no integration run has a live $ARTIFACT that fits this Core" >&2
        {
            echo "found=false"
            echo "note=No integration run has a live Driver that fits this Core."
        } >> "${GITHUB_OUTPUT:-/dev/null}"
        exit 0
    fi
    note="The Driver comes from merge queue run $run, so it lacks the Driver changes"
    note+=" of this pull request."
fi

dir=$(mktemp -d)
gh run download "$run" --repo "$GITHUB_REPOSITORY" --name "$ARTIFACT" --dir "$dir"
mkdir -p core/pkg/driver/assets
find "$dir" -type f -name 'synnax-driver-*' -exec mv {} core/pkg/driver/assets/driver \;
# The Core extracts the Driver into each preview container, so symbols only cost space.
strip core/pkg/driver/assets/driver
chmod +x core/pkg/driver/assets/driver
{
    echo "found=true"
    echo "note=$note"
} >> "${GITHUB_OUTPUT:-/dev/null}"
