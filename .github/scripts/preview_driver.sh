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
# Driver sources match GITHUB_HEAD_SHA, else the newest merge queue run. It writes to
# GITHUB_OUTPUT found=true or found=false, and a note that says which run it took. When
# no run has a live Driver, it puts none and exits 0, so the preview deploys without
# devices.

set -euo pipefail

: "${GITHUB_HEAD_SHA:?}" "${GITHUB_REPOSITORY:?}"

ARTIFACT=synnax-driver-linux
MAX_PAGES=10
out=$(mktemp)
trap 'rm -f "$out"' EXIT

GITHUB_OUTPUT=$out "$(dirname "$0")/check_artifact_cache.sh" linux
# A full reuse names its run in REF_RUN_ID and leaves the per-product maps out.
if grep -qx "SKIP_BUILD=true" "$out"; then
    run=$(sed -n 's/^REF_RUN_ID=//p' "$out")
else
    run=$(sed -n 's/^DRIVER_REF_RUN_ID=//p' "$out" | jq -r '.linux // empty')
fi

if [[ -n $run ]]; then
    note="The Driver comes from integration run $run, built from the Driver sources"
    note+=" of this pull request."
else
    # Pull request runs can fill the newest pages, so it reads on until a match.
    for ((page = 1; page <= MAX_PAGES; page++)); do
        query="name=$ARTIFACT&per_page=100&page=$page"
        rows=$("$(dirname "$0")/gh_api.sh" \
            "repos/$GITHUB_REPOSITORY/actions/artifacts?$query" --jq '.artifacts[]
                | "\(.expired) \(.workflow_run.head_branch) \(.workflow_run.id)"' \
            || true)
        if [[ -z $rows ]]; then break; fi
        run=$(awk '$1 == "false" && $2 ~ /^gh-readonly-queue\/main\// {
            print $3; exit }' <<< "$rows")
        if [[ -n $run ]]; then break; fi
    done
    if [[ -z $run ]]; then
        echo "no integration run has a live $ARTIFACT artifact" >&2
        {
            echo "found=false"
            echo "note=No integration run has a live Driver, so this preview has none."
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
