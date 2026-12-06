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
# Driver sources match GITHUB_HEAD_SHA, else the newest merge queue run, and writes to
# GITHUB_OUTPUT a note that says which.

set -euo pipefail

: "${GITHUB_HEAD_SHA:?}" "${GITHUB_REPOSITORY:?}"

ARTIFACT=synnax-driver-linux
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
    run=$("$(dirname "$0")/gh_api.sh" \
        "repos/$GITHUB_REPOSITORY/actions/artifacts?name=$ARTIFACT&per_page=100" \
        --jq '[.artifacts[] | select(.expired | not)
            | select(.workflow_run.head_branch | startswith("gh-readonly-queue/main/"))
            ][0].workflow_run.id // empty')
    if [[ -z $run ]]; then
        echo "no integration run has a live $ARTIFACT artifact" >&2
        exit 1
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
echo "note=$note" >> "${GITHUB_OUTPUT:-/dev/null}"
