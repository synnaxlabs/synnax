#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Tells whether this attempt of a run is its last, so a job that posts the run's report
# posts it one time. Agent - Requeue runs a stopped agent job again, and GitHub then
# runs the jobs that need it again too. Prints true when no job of the run is one that
# Agent - Requeue runs again, when the attempt is MAX_ATTEMPTS, where Agent - Requeue
# stops, or when this job is the only one the attempt runs again. Else prints false.
# Call it from a job that needs every agent job of the run, and hold the report in a
# step named "Hold the report for a later attempt", which Agent - Requeue looks for.
# Environment: GH_TOKEN, GITHUB_REPOSITORY, GITHUB_RUN_ID, and GITHUB_RUN_ATTEMPT.

set -euo pipefail

# Agent - Requeue does not run a job again from this attempt on.
MAX_ATTEMPTS=3

if [ "${GITHUB_RUN_ATTEMPT:?}" -ge "$MAX_ATTEMPTS" ]; then
    echo true
    exit 0
fi
# When Agent - Requeue runs no job again, it runs the job that held the report again,
# alone. No other job of the run then finished in this attempt. GitHub copies each job
# that does not run again into the new attempt, with a new run_attempt and created_at
# but the old started_at, so such a copy started before its creation. A skipped copy
# gets a new started_at too. relay.failure.yaml holds the same check.
ran=$("$(dirname "$0")/gh_api.sh" --paginate \
    "repos/${GITHUB_REPOSITORY:?}/actions/runs/${GITHUB_RUN_ID:?}/jobs?filter=latest" \
    --jq '.jobs[] | select(.status == "completed" and .conclusion != "skipped"
      and .started_at >= .created_at) | .id')
if [ -z "$ran" ]; then
    echo true
    exit 0
fi
# The run is not complete yet, so its conclusion is not known. A failed job makes it
# fail, and requeue_job.sh finds no job in a run with no failed job.
job=$("$(dirname "$0")/requeue_job.sh" "${GITHUB_RUN_ID:?}" failure)
if [ -n "$job" ]; then
    echo false
else
    echo true
fi
