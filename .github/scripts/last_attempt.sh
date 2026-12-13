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
# Agent - Requeue runs again, or when the attempt is MAX_ATTEMPTS, where Agent - Requeue
# stops. Else prints false. Call it from a job that needs every agent job of the run.
# Environment: GH_TOKEN, GITHUB_REPOSITORY, GITHUB_RUN_ID, and GITHUB_RUN_ATTEMPT.

set -euo pipefail

# Agent - Requeue does not run a job again from this attempt on.
MAX_ATTEMPTS=3

if [ "${GITHUB_RUN_ATTEMPT:?}" -ge "$MAX_ATTEMPTS" ]; then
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
