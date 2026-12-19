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
# between the listing and the cancel needs no cancel. GitHub cannot cancel a run or a
# rerun that it has not queued yet, so the cancel tries such a run again until GitHub
# takes the cancel or the time runs out. A failed cancel does not stop the cancel of the
# other runs, but the script fails at the end.
# Environment: GH_REPO, GH_TOKEN, and HEAD_SHA. CANCEL_RETRY_DELAY sets the seconds
# between the tries of a run that is not queued, and CANCEL_WAIT_SECONDS the time after
# which the script stops trying.

set -uo pipefail

# GitHub gives one of these two 409 responses for a run that finished.
FINISHED='Cannot cancel a workflow run that is (completed|not in progress)\. '
FINISHED+='\(HTTP 409\)'
NOT_QUEUED='Cannot cancel a workflow (re-run that has not yet queued|run that has '
NOT_QUEUED+='not been queued yet)\. \(HTTP 409\)'

api="$(dirname "$0")/gh_api.sh"
delay=${CANCEL_RETRY_DELAY:-10}
deadline=$((SECONDS + ${CANCEL_WAIT_SECONDS:-120}))

runs=$("$api" "repos/${GH_REPO:?}/actions/workflows/ci.yaml/runs?head_sha=${HEAD_SHA:?}" \
    --jq '.workflow_runs[] | select(.status != "completed") | .id') || exit
failed=false
pending=$runs
while [ -n "$pending" ]; do
    waiting=""
    for run in $pending; do
        if err=$("$api" -X POST "repos/$GH_REPO/actions/runs/$run/cancel" 2>&1 \
            > /dev/null); then
            echo "Cancelled run $run."
        elif grep -qE "$FINISHED" <<< "$err"; then
            echo "Run $run finished before the cancel."
        elif grep -qE "$NOT_QUEUED" <<< "$err"; then
            waiting+=" $run"
        else
            echo "$err" >&2
            failed=true
        fi
    done
    pending=${waiting# }
    if [ -z "$pending" ]; then
        break
    fi
    if ((SECONDS >= deadline)); then
        echo "Runs $pending did not queue in time, so they were not cancelled." >&2
        failed=true
        break
    fi
    echo "Runs $pending are not queued yet, so the cancel tries again in ${delay}s."
    sleep "$delay"
done
[ "$failed" = false ]
