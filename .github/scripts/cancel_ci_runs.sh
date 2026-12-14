#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Cancels each CI run of the commit HEAD_SHA that is not complete. A run that finishes
# between the listing and the cancel needs no cancel. A rerun that GitHub has not
# queued yet cannot be cancelled, so the cancel tries it again for about a minute.
# Every other error fails at once.
# Environment: GH_REPO, GH_TOKEN, and HEAD_SHA. CANCEL_RETRY_DELAY sets the seconds
# between the tries of a rerun that is not queued.

set -uo pipefail

ATTEMPTS=6
# GitHub gives one of these two 409 responses for a run that finished.
FINISHED='Cannot cancel a workflow run that is (completed|not in progress)\. '
FINISHED+='\(HTTP 409\)'
NOT_QUEUED='Cannot cancel a workflow re-run that has not yet queued\. \(HTTP 409\)'

api="$(dirname "$0")/gh_api.sh"
delay=${CANCEL_RETRY_DELAY:-10}

runs=$("$api" "repos/${GH_REPO:?}/actions/workflows/ci.yaml/runs?head_sha=${HEAD_SHA:?}" \
    --jq '.workflow_runs[] | select(.status != "completed") | .id') || exit
for run in $runs; do
    for ((attempt = 1; ; attempt++)); do
        if err=$("$api" -X POST "repos/$GH_REPO/actions/runs/$run/cancel" 2>&1 \
            > /dev/null); then
            echo "Cancelled run $run."
            break
        fi
        if grep -qE "$FINISHED" <<< "$err"; then
            echo "Run $run finished before the cancel."
            break
        fi
        if ((attempt < ATTEMPTS)) && grep -qE "$NOT_QUEUED" <<< "$err"; then
            echo "Run $run is not queued yet, so the cancel tries again in ${delay}s."
            sleep "$delay"
            continue
        fi
        echo "$err" >&2
        exit 1
    done
done
